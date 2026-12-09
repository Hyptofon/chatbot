package queries_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"

	"university-chatbot/backend/internal/application/features/chat/queries"
	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/cache"
)

type spyMemory struct {
	mu       sync.Mutex
	messages map[string][]domain.Message
}

func (m *spyMemory) AddMessage(_ context.Context, sessionID string, msg domain.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.messages == nil {
		m.messages = make(map[string][]domain.Message)
	}
	m.messages[sessionID] = append(m.messages[sessionID], msg)
	return nil
}

func (m *spyMemory) GetHistory(_ context.Context, sessionID string, limit int) ([]domain.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	msgs := m.messages[sessionID]
	if limit > 0 && len(msgs) > limit {
		return msgs[len(msgs)-limit:], nil
	}
	cp := make([]domain.Message, len(msgs))
	copy(cp, msgs)
	return cp, nil
}

func (m *spyMemory) Clear(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.messages, sessionID)
	return nil
}

type cleanStreamMockLLM struct {
	streamCalls  int
	jsonCalls    int
	lastQuery    string
	tokens       []string
	finishReason string
	streamErr    error
	rewriteResp  string
}

func (m *cleanStreamMockLLM) Embed(context.Context, string) ([]float32, error) { return nil, nil }
func (m *cleanStreamMockLLM) StreamAnswer(_ context.Context, _, _, _ string, _ domain.Language, _ io.Writer) error {
	return nil
}
func (m *cleanStreamMockLLM) StreamCleanAnswer(_ context.Context, _, userQuery, _ string, _ domain.Language, onDelta func(string) error) (domain.StreamResult, error) {
	m.streamCalls++
	m.lastQuery = userQuery
	var full strings.Builder
	for _, tok := range m.tokens {
		full.WriteString(tok)
		if onDelta != nil {
			_ = onDelta(tok)
		}
	}
	return domain.StreamResult{
		Text:         full.String(),
		Model:        "test/model",
		FinishReason: m.finishReason,
	}, m.streamErr
}
func (m *cleanStreamMockLLM) GenerateJSON(_ context.Context, prompt string, result any) error {
	m.jsonCalls++
	if strings.Contains(prompt, "Rewrite") && m.rewriteResp != "" {
		if out, ok := result.(*struct {
			Rewritten string `json:"rewritten"`
		}); ok {
			out.Rewritten = m.rewriteResp
		}
	}
	return nil
}

type recordingSearchStore struct {
	queries []string
	results []domain.SearchResult
}

func (s *recordingSearchStore) EnsureCollection(context.Context) error                    { return nil }
func (s *recordingSearchStore) UpsertChunks(context.Context, []domain.Chunk) error        { return nil }
func (s *recordingSearchStore) DeleteByDocumentID(context.Context, string) error          { return nil }
func (s *recordingSearchStore) Ping(context.Context) error                                { return nil }
func (s *recordingSearchStore) RenameDocumentPayload(context.Context, string, string) error { return nil }
func (s *recordingSearchStore) HybridSearch(_ context.Context, q string, _ int) ([]domain.SearchResult, error) {
	s.queries = append(s.queries, q)
	return s.results, nil
}

func TestAssembleContext_NonHaltingBinPackingAndSameFilenameProvenance(t *testing.T) {
	// Chunk 1 is oversized (larger than minDocBudgetTokens = 4000 tokens -> ~15000 chars),
	// whereas Chunk 2 & Chunk 3 are small and from distinct DocumentIDs with the same Filename!
	huge := strings.Repeat("Великий нерелевантний додаток тексту для перевірки ліміту. ", 400)
	candidates := []domain.SearchResult{
		{Chunk: domain.Chunk{ID: "c1", DocumentID: "doc-1", DocumentName: "huge.txt", Text: huge}, Score: 0.90},
		{Chunk: domain.Chunk{ID: "c2", DocumentID: "doc-2", DocumentName: "shared.pdf", PageStart: 2, Text: "Identical policy row."}, Score: 0.85},
		{Chunk: domain.Chunk{ID: "c3", DocumentID: "doc-3", DocumentName: "shared.pdf", PageStart: 2, Text: "Identical policy row."}, Score: 0.80},
	}

	// Small 10k model -> docBudget clamped to 4000 tokens -> huge (~8800 tokens) skips, c2+c3 included!
	assembled := queries.AssembleContext(candidates, nil, 10000, "sys", "question", queries.QueryPlan{NeedMultiDocBalance: true})
	if assembled.IncludedChunks < 2 {
		t.Fatalf("expected non-halting packer to include c2 and c3 despite oversized c1, got %d included", assembled.IncludedChunks)
	}
	if len(assembled.Sources) != 2 {
		t.Fatalf("expected both distinct documents sharing filename 'shared.pdf' in Sources, got %d", len(assembled.Sources))
	}
	if assembled.Sources[0].DocumentID == assembled.Sources[1].DocumentID {
		t.Errorf("expected distinct DocumentIDs preserved in Sources")
	}
}

func TestAskBot_CleanCacheMemoryRewriteAndEpochInvalidation(t *testing.T) {
	store := &recordingSearchStore{
		results: []domain.SearchResult{
			{Chunk: domain.Chunk{ID: "c1", DocumentID: "doc-a", DocumentVersion: 1, DocumentName: "guide.pdf", PageStart: 1, Text: "Topic Alpha details: item A, item B."}, Score: 0.88},
		},
	}
	mem := &spyMemory{}
	memCache := cache.NewMemoryCache(context.Background(), 100)
	llm := &cleanStreamMockLLM{
		tokens:       []string{"Перший рядок.\n", "Другий рядок."},
		finishReason: "stop",
		rewriteResp:  "Які деталі щодо другої теми Alpha?",
	}

	h := queries.NewAskBotHandler(store, llm, nil).
		WithCache(memCache).
		WithMemory(mem)

	req := &domain.ChatRequest{SessionID: "sess-1", Message: "Які деталі доступні про Alpha?", Language: domain.LangUk}

	// Turn 1: Cache Miss -> streams clean SSE without storing SSE frames in cache or memory!
	var buf1 bytes.Buffer
	res1, err := h.Handle(context.Background(), queries.AskBotQuery{Request: req}, &buf1)
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if res1.FinishReason != "stop" || llm.streamCalls != 1 {
		t.Fatalf("expected 1 LLM call with finish_reason=stop, got calls=%d finish=%s", llm.streamCalls, res1.FinishReason)
	}
	if strings.Contains(buf1.String(), "data: data:") {
		t.Fatalf("double SSE framing detected on miss: %q", buf1.String())
	}

	hist, _ := mem.GetHistory(context.Background(), "sess-1", 10)
	if len(hist) != 2 {
		t.Fatalf("expected 2 messages recorded synchronously in memory, got %d", len(hist))
	}
	if strings.Contains(hist[1].Content, "data: ") {
		t.Fatalf("memory polluted with SSE framing: %q", hist[1].Content)
	}
	if hist[1].Content != "Перший рядок.\nДругий рядок." {
		t.Errorf("unexpected clean memory content: %q", hist[1].Content)
	}

	// Turn 2 (identical query/history after bump? Wait - adding turn 1 changed historyHash,
	// so verify clean follow-up rewrite uses memory BEFORE search!).
	followReq := &domain.ChatRequest{SessionID: "sess-1", Message: "А детальніше про друге?", Language: domain.LangUk}
	var buf2 bytes.Buffer
	_, err = h.Handle(context.Background(), queries.AskBotQuery{Request: followReq}, &buf2)
	if err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	// Verify rewritten query was sent to VectorStore!
	foundRewrite := false
	for _, qSent := range store.queries {
		if qSent == "Які деталі щодо другої теми Alpha?" {
			foundRewrite = true
		}
	}
	if !foundRewrite {
		t.Errorf("expected follow-up rewrite sent to vector store BEFORE search, got queries: %#v", store.queries)
	}

	// Turn 3: Same standalone query across clean sessions hits cache without calling LLM stream!
	freshReq1 := &domain.ChatRequest{SessionID: "sess-fresh-1", Message: "Повторюваний запит Alpha", Language: domain.LangUk}
	freshReq2 := &domain.ChatRequest{SessionID: "sess-fresh-2", Message: "Повторюваний запит Alpha", Language: domain.LangUk}
	freshReq3 := &domain.ChatRequest{SessionID: "sess-fresh-3", Message: "Повторюваний запит Alpha", Language: domain.LangUk}
	var c1Buf, c2Buf bytes.Buffer
	_, _ = h.Handle(context.Background(), queries.AskBotQuery{Request: freshReq1}, &c1Buf)
	callsAfterMiss := llm.streamCalls

	resHit, _ := h.Handle(context.Background(), queries.AskBotQuery{Request: freshReq2}, &c2Buf)
	if llm.streamCalls != callsAfterMiss {
		t.Errorf("expected cache hit on clean session repeat without calling LLM again")
	}
	if resHit.FinishReason != "cache_hit" {
		t.Errorf("expected FinishReason=cache_hit, got %s", resHit.FinishReason)
	}
	if strings.Contains(c2Buf.String(), "data: data:") {
		t.Fatalf("double SSE framing leaked on cache hit: %q", c2Buf.String())
	}

	// Cache hit must ALSO populate session memory identically to a cache miss (FIX-08/09)!
	hitHist, _ := mem.GetHistory(context.Background(), "sess-fresh-2", 5)
	if len(hitHist) != 2 || strings.Contains(hitHist[1].Content, "data: ") {
		t.Errorf("expected cache hit to populate clean memory synchronously, got %#v", hitHist)
	}

	// BumpEpoch invalidates cache cleanly.
	memCache.BumpEpoch()
	var afterBumpBuf bytes.Buffer
	_, _ = h.Handle(context.Background(), queries.AskBotQuery{Request: freshReq3}, &afterBumpBuf)
	if llm.streamCalls == callsAfterMiss {
		t.Errorf("expected cache miss after BumpEpoch invalidation")
	}
}

func TestAskBot_TruncatedResponseNotCached(t *testing.T) {
	store := &recordingSearchStore{
		results: []domain.SearchResult{
			{Chunk: domain.Chunk{ID: "c1", DocumentID: "doc-a", Text: "Relevant content."}, Score: 0.90},
		},
	}
	mem := &spyMemory{}
	memCache := cache.NewMemoryCache(context.Background(), 50)
	llm := &cleanStreamMockLLM{
		tokens:       []string{"Partial truncated output"},
		finishReason: "length",
		streamErr:    domain.ErrResponseTruncated,
	}

	h := queries.NewAskBotHandler(store, llm, nil).WithCache(memCache).WithMemory(mem)
	req := &domain.ChatRequest{SessionID: "sess-trunc", Message: "Tell me everything", Language: domain.LangEn}
	var buf bytes.Buffer
	res, err := h.Handle(context.Background(), queries.AskBotQuery{Request: req}, &buf)
	if err != nil {
		t.Fatalf("expected truncated partial response handled cleanly with notice, got err: %v", err)
	}
	if res.FinishReason != "length" {
		t.Errorf("expected FinishReason=length, got %s", res.FinishReason)
	}
	if !strings.Contains(buf.String(), "truncated") {
		t.Errorf("expected truncation notice in SSE output, got %q", buf.String())
	}
	hist, _ := mem.GetHistory(context.Background(), "sess-trunc", 10)
	if len(hist) != 0 {
		t.Errorf("truncated response must not be persisted as complete answer in memory")
	}
}
