// Package queries implements the read-side use cases (CQRS queries) for the chat feature.
// AskBotHandler orchestrates the full RAG pipeline:
// history lookup & follow-up rewrite -> cross-lingual hybrid RRF retrieval ->
// structural expansion & table reconstruction -> token-aware context assembly ->
// clean structured cache check -> clean LLM streaming -> clean memory persistence.
package queries

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/metrics"
)

// AskBotQuery wraps a ChatRequest for dispatch through the use-case handler.
type AskBotQuery struct {
	Request *domain.ChatRequest
}

// AskBotResult is returned after a successful chat interaction, carrying
// metadata needed by the presentation layer (sources for SSE, query hash, diagnostics).
type AskBotResult struct {
	Sources        []domain.Source      // Documents that contributed to the answer.
	QueryHash      string               // SHA-256 prefix used to link feedback to this query.
	StartedAt      time.Time            // Timestamp when processing began (for latency tracking).
	VariantID      int64                // ID of the prompt variant used (0 = default).
	EffectiveModel string               // Actual model identifier used to generate the answer.
	FinishReason   string               // Upstream completion reason ("stop", "length", "cache_hit").
	Diagnostics    RetrievalDiagnostics // Retrieval pipeline telemetry.
}

type cleanStreamingLLM interface {
	StreamCleanAnswer(
		ctx context.Context,
		systemPrompt, userQuery, docContext string,
		lang domain.Language,
		onDelta func(delta string) error,
	) (domain.StreamResult, error)
}

type contextLengthProvider interface {
	GetModelContextLength(ctx context.Context, modelID string) int
}

type epochCacheProvider interface {
	Epoch() int64
}

type cachedChatPayload struct {
	Text         string          `json:"text"`
	Sources      []domain.Source `json:"sources"`
	Model        string          `json:"model,omitempty"`
	FinishReason string          `json:"finish_reason,omitempty"`
}

// AskBotHandler is the core RAG pipeline orchestrator.
type AskBotHandler struct {
	vectorStore    domain.VectorStore
	llm            domain.LLMClient
	analytics      domain.AnalyticsRepo
	cache          domain.CacheStore
	memory         domain.ConversationMemory
	promptSelector *PromptSelector
	reranker       *Reranker
	botProfile     string
	botContact     string
}

// NewAskBotHandler creates a new handler with the minimum required dependencies.
func NewAskBotHandler(vs domain.VectorStore, llm domain.LLMClient, ar domain.AnalyticsRepo) *AskBotHandler {
	return &AskBotHandler{vectorStore: vs, llm: llm, analytics: ar}
}

// WithCache attaches an optional response cache to the handler.
func (h *AskBotHandler) WithCache(cache domain.CacheStore) *AskBotHandler {
	h.cache = cache
	return h
}

// WithMemory attaches conversation history storage.
func (h *AskBotHandler) WithMemory(memory domain.ConversationMemory) *AskBotHandler {
	h.memory = memory
	return h
}

// WithPromptSelector attaches the A/B prompt selector.
func (h *AskBotHandler) WithPromptSelector(ps *PromptSelector) *AskBotHandler {
	h.promptSelector = ps
	return h
}

// WithReranker attaches the LLM-based reranker.
func (h *AskBotHandler) WithReranker(rr *Reranker) *AskBotHandler {
	h.reranker = rr
	return h
}

// WithBotProfile configures an optional persona/domain policy and official contact string.
func (h *AskBotHandler) WithBotProfile(profile, contact string) *AskBotHandler {
	h.botProfile = strings.TrimSpace(profile)
	h.botContact = strings.TrimSpace(contact)
	return h
}

// Handle executes the full RAG pipeline for a single chat request and emits SSE events to w.
func (h *AskBotHandler) Handle(ctx context.Context, q AskBotQuery, w io.Writer) (*AskBotResult, error) {
	start := time.Now()
	req := q.Request

	if strings.TrimSpace(req.Model) != "" {
		ctx = domain.WithModelOverride(ctx, req.Model)
	}

	hash := sha256.Sum256([]byte(strings.TrimSpace(req.Message)))
	queryHash := fmt.Sprintf("%x", hash[:8])

	// 1. Fetch conversation history BEFORE retrieval so elliptical follow-ups rewrite cleanly (FIX-05).
	var history []domain.Message
	if h.memory != nil && strings.TrimSpace(req.SessionID) != "" {
		if hist, err := h.memory.GetHistory(ctx, req.SessionID, 6); err == nil && len(hist) > 0 {
			history = hist
		}
	}
	historyText := formatHistoryForPrompt(history)
	historyHash := sha12Hex(historyText)

	// 2. Rewrite context-dependent follow-up queries into standalone retrieval queries when history exists.
	retrievalBaseQuery := strings.TrimSpace(req.Message)
	if len(history) > 0 && IsContextDependentQuery(retrievalBaseQuery) {
		if rewritten := h.rewriteFollowUpQuery(ctx, retrievalBaseQuery, historyText); rewritten != "" {
			slog.Info("Rewrote follow-up query for retrieval", "original", retrievalBaseQuery, "rewritten", rewritten)
			retrievalBaseQuery = rewritten
		}
	}

	// 3. Cross-lingual query translation (EN -> UK) merged symmetrically via RRF alongside original query.
	searchQuery := retrievalBaseQuery
	translatedQuery := ""
	if req.Language == domain.LangEn && h.llm != nil {
		if tr := h.translateQueryToUkrainian(ctx, retrievalBaseQuery); tr != "" {
			translatedQuery = tr
			searchQuery = tr
			slog.Info("Query translated for cross-lingual retrieval", "original", retrievalBaseQuery, "translated", searchQuery)
		}
	}

	// 4. Adaptive structural retrieval (Hybrid RRF + Table Reconstruction + Parent-Child + Neighbors + Rerank).
	results, diag, err := RetrieveStructuralCandidates(ctx, h.vectorStore, h.reranker, searchQuery)
	if err != nil {
		return nil, fmt.Errorf("vector search: %w", err)
	}

	if translatedQuery != "" && retrievalBaseQuery != "" && translatedQuery != retrievalBaseQuery {
		if origResults, origDiag, origErr := RetrieveStructuralCandidates(ctx, h.vectorStore, h.reranker, retrievalBaseQuery); origErr == nil {
			results = mergeCrossLingualRRF(results, origResults)
			diag.InitialCandidates += origDiag.InitialCandidates
			diag.TablesReconstructed += origDiag.TablesReconstructed
			diag.NeighborsExpanded += origDiag.NeighborsExpanded
		}
	}

	// 5. Filter low-signal hits while respecting RRF consensus & structural provenance.
	queryWords := tokenizeQuery(req.Message + " " + retrievalBaseQuery + " " + searchQuery)
	qualifying := filterQualifyingResults(results, queryWords)

	// Bounded second-pass retrieval retry with relaxed original query if initial rewrite missed qualifying chunks.
	if len(qualifying) == 0 && retrievalBaseQuery != strings.TrimSpace(req.Message) {
		if broader, bDiag, bErr := RetrieveStructuralCandidates(ctx, h.vectorStore, h.reranker, req.Message); bErr == nil {
			qualifying = filterQualifyingResults(broader, queryWords)
			diag.InitialCandidates += bDiag.InitialCandidates
		}
	}

	// 6. Select runtime prompt and enforce universal core RAG grounding rules (FIX-16).
	var basePrompt string
	var variantID int64
	if h.promptSelector != nil {
		sel := h.promptSelector.Select(ctx, req.Language)
		basePrompt = sel.PromptText
		variantID = sel.VariantID
	} else if req.Language == domain.LangEn {
		basePrompt = domain.SystemPromptEN
	} else {
		basePrompt = domain.SystemPromptUA
	}
	sysPrompt := domain.GroundSystemPrompt(basePrompt, req.Language, h.botProfile, h.botContact)

	effectiveModel := h.resolveAnswerModel(ctx, req.Model)
	modelContextTokens := defaultModelContextTokens
	if clp, ok := h.llm.(contextLengthProvider); ok {
		if cl := clp.GetModelContextLength(ctx, effectiveModel); cl > 0 {
			modelContextTokens = cl
		}
	}

	// 7. Token-aware context assembly (FIX-04, FIX-14).
	plan := ClassifyQueryIntent(searchQuery)
	assembled := AssembleContext(qualifying, history, modelContextTokens, sysPrompt, req.Message, plan)

	if assembled.IncludedChunks == 0 && len(history) == 0 {
		fallback := domain.FallbackResponseUA
		if req.Language == domain.LangEn {
			fallback = domain.FallbackResponseEN
		}
		if writeErr := writeCleanSSEText(w, fallback); writeErr != nil {
			return nil, writeErr
		}
		h.recordAnalyticsAsync(queryHash, req.Message, req.Language, time.Since(start).Milliseconds(), 0, false)
		return &AskBotResult{
			Sources:        []domain.Source{},
			QueryHash:      queryHash,
			StartedAt:      start,
			VariantID:      variantID,
			EffectiveModel: effectiveModel,
			FinishReason:   "no_context",
			Diagnostics:    diag,
		}, nil
	}

	var promptContext strings.Builder
	promptContext.WriteString(assembled.ContextText)
	if historyText != "" {
		promptContext.WriteString("--- Conversation History (context only, verify all facts against documents above) ---\n")
		promptContext.WriteString(historyText)
		promptContext.WriteString("--- End Conversation History ---\n")
	}

	// 8. Comprehensive versioned Cache lookup (FIX-08, FIX-10).
	corpusEpoch := int64(1)
	if ep, ok := h.cache.(epochCacheProvider); ok {
		corpusEpoch = ep.Epoch()
	}
	promptHash := sha12Hex(sysPrompt)
	normQuery := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(req.Message))), " ")
	cacheKey := fmt.Sprintf("resp:v2:%s:%d:%s:%d:%s:%s:%s:%s:%s",
		effectiveModel, variantID, promptHash, corpusEpoch,
		req.Language, sha12Hex(normQuery), historyHash, diag.Strategy, assembled.ContextDigest,
	)

	if h.cache != nil {
		if rawCached, cacheErr := h.cache.Get(ctx, cacheKey); cacheErr == nil && rawCached != "" {
			payload := decodeCachedPayload(rawCached, assembled.Sources)
			if payload.Text != "" {
				metrics.CacheHitsTotal.WithLabelValues("hit").Inc()
				if err := writeCleanSSEText(w, payload.Text); err != nil {
					return nil, err
				}
				// Ensure identical memory semantics on cache hit and miss.
				h.persistConversationTurn(req.SessionID, req.Message, payload.Text)
				h.recordAnalyticsAsync(queryHash, req.Message, req.Language, time.Since(start).Milliseconds(), len(payload.Sources), false)
				return &AskBotResult{
					Sources:        payload.Sources,
					QueryHash:      queryHash,
					StartedAt:      start,
					VariantID:      variantID,
					EffectiveModel: effectiveModel,
					FinishReason:   "cache_hit",
					Diagnostics:    diag,
				}, nil
			}
		}
	}

	metrics.CacheHitsTotal.WithLabelValues("miss").Inc()

	// 9. Clean token streaming: capture raw clean text separately from SSE transport framing (FIX-08, FIX-11).
	answerCtx := domain.WithModelRole(ctx, domain.ModelRoleAnswer)
	cleanText, usedModel, finishReason, streamErr := h.streamAndCaptureClean(
		answerCtx, sysPrompt, req.Message, promptContext.String(), req.Language, w,
	)

	truncated := errors.Is(streamErr, domain.ErrResponseTruncated)
	if streamErr != nil && !truncated {
		return nil, fmt.Errorf("llm stream: %w", streamErr)
	}
	if usedModel != "" {
		effectiveModel = usedModel
	}

	if truncated {
		notice := "\n\n[Відповідь частково обрізано через ліміт токенів моделі.]"
		if req.Language == domain.LangEn {
			notice = "\n\n[Response partially truncated due to model output token limit.]"
		}
		_ = writeCleanSSEText(w, notice)
		cleanText += notice
	}

	// Only cache & record memory when complete and non-empty (FIX-08, FIX-09, FIX-10).
	cleanTrimmed := strings.TrimSpace(cleanText)
	if cleanTrimmed != "" && !truncated {
		if h.cache != nil {
			payloadBytes, _ := json.Marshal(cachedChatPayload{
				Text:         cleanText,
				Sources:      assembled.Sources,
				Model:        effectiveModel,
				FinishReason: finishReason,
			})
			if err := h.cache.Set(context.Background(), cacheKey, string(payloadBytes), time.Hour); err != nil {
				slog.Warn("Failed to cache response", "error", err)
			}
		}
		h.persistConversationTurn(req.SessionID, req.Message, cleanText)
	}

	elapsed := time.Since(start).Milliseconds()
	h.recordAnalyticsAsync(queryHash, req.Message, req.Language, elapsed, len(assembled.Sources), false)

	slog.Debug("RAG turn completed",
		"strategy", diag.Strategy,
		"candidates", diag.InitialCandidates,
		"tables_reconstructed", diag.TablesReconstructed,
		"included_chunks", assembled.IncludedChunks,
		"est_tokens", assembled.EstimatedTokens,
		"model", effectiveModel,
		"finish_reason", finishReason,
		"latency_ms", elapsed,
	)

	return &AskBotResult{
		Sources:        assembled.Sources,
		QueryHash:      queryHash,
		StartedAt:      start,
		VariantID:      variantID,
		EffectiveModel: effectiveModel,
		FinishReason:   finishReason,
		Diagnostics:    diag,
	}, nil
}

func (h *AskBotHandler) streamAndCaptureClean(
	ctx context.Context,
	sysPrompt, userQuery, docContext string,
	lang domain.Language,
	w io.Writer,
) (cleanText, usedModel, finishReason string, err error) {
	if cs, ok := h.llm.(cleanStreamingLLM); ok {
		res, streamErr := cs.StreamCleanAnswer(ctx, sysPrompt, userQuery, docContext, lang, func(delta string) error {
			return writeCleanSSEText(w, delta)
		})
		clean := res.Text
		if streamErr == nil && strings.TrimSpace(clean) == "" {
			fallback := domain.FallbackResponseUA
			if lang == domain.LangEn {
				fallback = domain.FallbackResponseEN
			}
			clean = fallback
			_ = writeCleanSSEText(w, fallback)
		}
		return clean, res.Model, res.FinishReason, streamErr
	}

	// Fallback adapter for domain.LLMClient implementations (e.g. unit test mocks)
	// that write SSE "data: <token>\n\n" lines directly to an io.Writer.
	var rawBuf strings.Builder
	tee := io.MultiWriter(w, &rawBuf)
	if streamErr := h.llm.StreamAnswer(ctx, sysPrompt, userQuery, docContext, lang, tee); streamErr != nil {
		return stripSSEFraming(rawBuf.String()), "", "", streamErr
	}
	return stripSSEFraming(rawBuf.String()), "", "stop", nil
}

func (h *AskBotHandler) rewriteFollowUpQuery(ctx context.Context, query, historyText string) string {
	if h.llm == nil || strings.TrimSpace(historyText) == "" {
		return ""
	}
	utilCtx := domain.WithModelRole(ctx, domain.ModelRoleUtility)
	prompt := fmt.Sprintf(
		`Rewrite the follow-up user question into a single clear, self-contained search query in the SAME language, resolving any pronouns, ordinals ("second one", "другій"), or implicit topics from the conversation history.
Do not answer the question. Preserve exact codes, names, and technical terms.
Return ONLY a JSON object with a single key "rewritten".

Conversation History:
%s

Follow-up question: %s`,
		historyText, query,
	)
	var out struct {
		Rewritten string `json:"rewritten"`
	}
	if err := h.llm.GenerateJSON(utilCtx, prompt, &out); err != nil {
		slog.Debug("Follow-up query rewrite skipped", "error", err)
		return ""
	}
	return strings.TrimSpace(out.Rewritten)
}

func (h *AskBotHandler) translateQueryToUkrainian(ctx context.Context, query string) string {
	if h.llm == nil {
		return ""
	}
	utilCtx := domain.WithModelRole(ctx, domain.ModelRoleUtility)
	var tr struct {
		Translated string `json:"translated"`
	}
	prompt := "Translate the following user query to Ukrainian preserving exact terms, names, and codes. " +
		"Return ONLY a JSON object with a single key 'translated'. Query: " + query
	if err := h.llm.GenerateJSON(utilCtx, prompt, &tr); err != nil {
		slog.Warn("Failed to translate query, using original", "error", err)
		return ""
	}
	return strings.TrimSpace(tr.Translated)
}

func (h *AskBotHandler) resolveAnswerModel(ctx context.Context, reqModel string) string {
	if m := strings.TrimSpace(reqModel); m != "" {
		return m
	}
	if resolver, ok := h.llm.(interface {
		ResolveEffectiveModel(context.Context, bool) (string, error)
	}); ok {
		if m, err := resolver.ResolveEffectiveModel(domain.WithModelRole(ctx, domain.ModelRoleAnswer), false); err == nil {
			return m
		}
	}
	return ""
}

func (h *AskBotHandler) persistConversationTurn(sessionID, userMsg, assistantClean string) {
	if h.memory == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(assistantClean) == "" {
		return
	}
	// Persist synchronously in bounded background context so an immediate next turn
	// sees the completed turn deterministically without goroutine race conditions (FIX-09).
	bgCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = h.memory.AddMessage(bgCtx, sessionID, domain.Message{Role: "user", Content: userMsg})
	_ = h.memory.AddMessage(bgCtx, sessionID, domain.Message{Role: "assistant", Content: assistantClean})
}

func (h *AskBotHandler) recordAnalyticsAsync(queryHash, queryText string, lang domain.Language, elapsedMs int64, sourcesCnt int, blocked bool) {
	if h.analytics == nil {
		return
	}
	go func() {
		if err := h.analytics.Record(context.Background(), domain.QueryRecord{
			QueryHash:  queryHash,
			QueryText:  queryText,
			Language:   lang,
			ResponseMs: elapsedMs,
			SourcesCnt: sourcesCnt,
			IsBlocked:  blocked,
		}); err != nil {
			slog.Error("Failed to record analytics", "error", err)
		}
	}()
}

func filterQualifyingResults(results []domain.SearchResult, queryWords []string) []domain.SearchResult {
	out := make([]domain.SearchResult, 0, len(results))
	for _, r := range results {
		trimmed := strings.TrimSpace(r.Chunk.Text)
		if trimmed == "" {
			continue
		}
		hasKw := chunkContainsKeyword(trimmed, queryWords)

		// Dual calibration: real hybrid RRF hits carry DenseScore/LexicalScore; simple mocks set Score directly.
		if r.Channel == "table_reconstructed" || r.Channel == "parent_block" || r.Channel == "neighbor" {
			if r.Score >= 0.25 || hasKw {
				out = append(out, r)
			}
			continue
		}
		if r.DenseScore > 0 || r.LexicalScore > 0 || r.RRFScore > 0 {
			if r.DenseScore >= 0.34 || r.LexicalScore >= 0.02 || (r.RRFScore > 0 && r.Score >= 0.32) || (r.DenseScore >= 0.28 && hasKw) {
				out = append(out, r)
			}
			continue
		}
		// Simple mock SearchResult path
		if r.Score >= 0.42 || (r.Score >= 0.34 && hasKw) {
			out = append(out, r)
		}
	}
	return out
}

func writeCleanSSEText(w io.Writer, cleanText string) error {
	if cleanText == "" {
		return nil
	}
	escaped := strings.ReplaceAll(cleanText, "\n", "\\n")
	if _, err := fmt.Fprintf(w, "data: %s\n\n", escaped); err != nil {
		return err
	}
	if f, ok := w.(interface{ Flush() }); ok {
		f.Flush()
	}
	return nil
}

func stripSSEFraming(raw string) string {
	if !strings.Contains(raw, "data: ") {
		return raw
	}
	var sb strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "data: ") {
			payload := strings.TrimPrefix(line, "data: ")
			if payload == "[DONE]" {
				continue
			}
			sb.WriteString(strings.ReplaceAll(payload, "\\n", "\n"))
		}
	}
	return sb.String()
}

func decodeCachedPayload(raw string, fallbackSources []domain.Source) cachedChatPayload {
	var p cachedChatPayload
	if strings.HasPrefix(strings.TrimSpace(raw), "{") {
		if err := json.Unmarshal([]byte(raw), &p); err == nil && p.Text != "" {
			if len(p.Sources) == 0 {
				p.Sources = fallbackSources
			}
			return p
		}
	}
	// Cleanly unwrap any legacy SSE-framed value if ever encountered.
	return cachedChatPayload{
		Text:    stripSSEFraming(raw),
		Sources: fallbackSources,
	}
}

func sha12Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// tokenizeQuery splits a query into lowercase keyword tokens,
// removing stop words (UK/EN) and tokens shorter than 3 runes.
func tokenizeQuery(q string) []string {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' ||
			r == ',' || r == '.' || r == '?' || r == '!' ||
			r == ';' || r == ':' || r == '(' || r == ')' ||
			r == '"' || r == '\'' || r == '«' || r == '»'
	})

	stopWords := map[string]bool{
		"і": true, "та": true, "в": true, "у": true, "на": true,
		"з": true, "до": true, "як": true, "що": true, "це": true,
		"для": true, "не": true, "але": true, "а": true,
		"the": true, "a": true, "an": true, "in": true, "on": true,
		"at": true, "is": true, "are": true, "was": true, "how": true,
	}

	seen := make(map[string]bool)
	result := make([]string, 0, len(words))
	addToken := func(tok string) {
		if tok != "" && !seen[tok] {
			seen[tok] = true
			result = append(result, tok)
		}
	}
	for _, w := range words {
		runes := []rune(w)
		if len(runes) <= 2 || stopWords[w] {
			continue
		}
		if len(runes) > 7 {
			addToken(string(runes[:len(runes)-3]))
		} else if len(runes) > 5 {
			addToken(string(runes[:len(runes)-1]))
		} else {
			addToken(w)
		}
	}
	return result
}

func chunkContainsKeyword(chunkText string, queryWords []string) bool {
	lower := strings.ToLower(chunkText)
	for _, word := range queryWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}
