package queries

import (
	"context"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"university-chatbot/backend/internal/domain"
)

type rerankMockLLM struct {
	onJSON func(prompt string, result any) error
}

func (m *rerankMockLLM) Embed(context.Context, string) ([]float32, error) { return nil, nil }
func (m *rerankMockLLM) StreamAnswer(context.Context, string, string, string, domain.Language, io.Writer) error {
	return nil
}
func (m *rerankMockLLM) GenerateJSON(_ context.Context, prompt string, result any) error {
	return m.onJSON(prompt, result)
}

type fakeStructStore struct {
	results   []domain.SearchResult
	parents   map[string]domain.ParentBlock
	tables    map[string][]domain.Chunk
	neighbors map[string][]domain.Chunk
}

func (f *fakeStructStore) EnsureCollection(context.Context) error                    { return nil }
func (f *fakeStructStore) UpsertChunks(context.Context, []domain.Chunk) error        { return nil }
func (f *fakeStructStore) DeleteByDocumentID(context.Context, string) error          { return nil }
func (f *fakeStructStore) Ping(context.Context) error                                { return nil }
func (f *fakeStructStore) RenameDocumentPayload(context.Context, string, string) error { return nil }
func (f *fakeStructStore) HybridSearch(ctx context.Context, q string, k int) ([]domain.SearchResult, error) {
	if len(f.results) > k && k > 0 {
		return f.results[:k], nil
	}
	return f.results, nil
}
func (f *fakeStructStore) DenseSearch(ctx context.Context, q string, k int) ([]domain.SearchResult, error) {
	return f.HybridSearch(ctx, q, k)
}
func (f *fakeStructStore) LexicalSearch(ctx context.Context, q string, k int) ([]domain.SearchResult, error) {
	return nil, nil
}
func (f *fakeStructStore) HybridSearchRRF(ctx context.Context, q string, k int) ([]domain.SearchResult, error) {
	return f.HybridSearch(ctx, q, k)
}
func (f *fakeStructStore) GetParentBlocksByIDs(_ context.Context, ids []string) ([]domain.ParentBlock, error) {
	var out []domain.ParentBlock
	for _, id := range ids {
		if pb, ok := f.parents[id]; ok {
			out = append(out, pb)
		}
	}
	return out, nil
}
func (f *fakeStructStore) GetChunksByTableID(_ context.Context, docID string, ver int, tableID string) ([]domain.Chunk, error) {
	return f.tables[docID+"|"+tableID], nil
}
func (f *fakeStructStore) GetNeighborChunks(_ context.Context, docID string, ver int, idx, delta int, sectionID string) ([]domain.Chunk, error) {
	return f.neighbors[docID+"|"+sectionID], nil
}
func (f *fakeStructStore) NextDocumentVersion(context.Context, string) (int, error) { return 1, nil }
func (f *fakeStructStore) StageDocumentVersion(context.Context, string, string, int, []domain.Chunk, []domain.ParentBlock, string) error {
	return nil
}
func (f *fakeStructStore) ActivateDocumentVersion(context.Context, string, int, bool) error {
	return nil
}
func (f *fakeStructStore) RollbackDocumentVersion(context.Context, string, int, string) error {
	return nil
}

func TestReconstructTableChunks_PreservesRowsAndRemovesRepeatedHeaders(t *testing.T) {
	chunks := []domain.Chunk{
		{
			ID: "c1", DocumentID: "d1", DocumentVersion: 1, DocumentName: "matrix.pdf",
			ChunkIndex: 1, PageStart: 4, PageEnd: 4, TableID: "tbl-1",
			HeadingPath: "Section 2 > Requirements",
			Text: "| Code | Item | Qty |\n|---|---|---|\n| A1 | Widget | 10 |\n| A2 | Duplicate Row | 1 |",
		},
		{
			ID: "c2", DocumentID: "d1", DocumentVersion: 1, DocumentName: "matrix.pdf",
			ChunkIndex: 2, PageStart: 5, PageEnd: 5, TableID: "tbl-1",
			HeadingPath: "Section 2 > Requirements",
			Text: "| Code | Item | Qty |\n|---|---|---|\n| A3 | Bracket | 2 |\n| A2 | Duplicate Row | 1 |",
		},
	}

	reconstructed := ReconstructTableChunks(chunks)
	if reconstructed.PageStart != 4 || reconstructed.PageEnd != 5 {
		t.Errorf("expected page bounds 4..5, got %d..%d", reconstructed.PageStart, reconstructed.PageEnd)
	}
	if strings.Count(reconstructed.Text, "| Code | Item | Qty |") != 1 {
		t.Errorf("expected single deduplicated table header, got:\n%s", reconstructed.Text)
	}
	// Genuine duplicate row appearing deeper in chunk 2 (not adjacent overlap) MUST be kept!
	if strings.Count(reconstructed.Text, "| A2 | Duplicate Row | 1 |") != 2 {
		t.Errorf("expected identical genuine rows at different positions to be preserved, got:\n%s", reconstructed.Text)
	}
	if !strings.Contains(reconstructed.Text, "| A3 | Bracket | 2 |") {
		t.Errorf("expected row A3 from continuation chunk, got:\n%s", reconstructed.Text)
	}
}

func TestRetrieveStructuralCandidates_TableNeighborAndMultiDocBalance(t *testing.T) {
	store := &fakeStructStore{
		results: []domain.SearchResult{
			{
				Chunk: domain.Chunk{
					ID: "t1-part2", DocumentID: "doc-a", DocumentVersion: 1, DocumentName: "policy.pdf",
					TableID: "tbl-a", BlockType: "table", ChunkIndex: 2, HeadingPath: "3. Schedule",
					Text: "| Code | Title |\n| 02 | Item Two |",
				},
				Score: 0.85, Channel: "hybrid",
			},
			{
				Chunk: domain.Chunk{
					ID: "p-b1", DocumentID: "doc-b", DocumentVersion: 1, DocumentName: "policy.pdf", // identical filename, distinct DocumentID!
					SectionID: "sec-b", BlockType: "text", ChunkIndex: 4, HeadingPath: "1. Overview",
					Text: "First half of paragraph.",
				},
				Score: 0.78, Channel: "dense",
			},
		},
		tables: map[string][]domain.Chunk{
			"doc-a|tbl-a": {
				{ID: "t1-part1", DocumentID: "doc-a", DocumentVersion: 1, DocumentName: "policy.pdf", TableID: "tbl-a", ChunkIndex: 1, PageStart: 2, PageEnd: 2, Text: "| Code | Title |\n|---|---|\n| 01 | Item One |"},
				{ID: "t1-part2", DocumentID: "doc-a", DocumentVersion: 1, DocumentName: "policy.pdf", TableID: "tbl-a", ChunkIndex: 2, PageStart: 3, PageEnd: 3, Text: "| Code | Title |\n|---|---|\n| 02 | Item Two |"},
			},
		},
		neighbors: map[string][]domain.Chunk{
			"doc-b|sec-b": {
				{ID: "p-b2", DocumentID: "doc-b", DocumentVersion: 1, DocumentName: "policy.pdf", SectionID: "sec-b", BlockType: "text", ChunkIndex: 5, Text: "Second half continuation."},
			},
		},
	}

	got, diag, err := RetrieveStructuralCandidates(context.Background(), store, nil, "Повний перелік для кожного документа")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if diag.TablesReconstructed != 1 {
		t.Errorf("expected 1 table reconstructed, got %d", diag.TablesReconstructed)
	}
	if diag.NeighborsExpanded != 1 {
		t.Errorf("expected 1 neighbor expanded, got %d", diag.NeighborsExpanded)
	}

	joined := make([]string, len(got))
	for i, r := range got {
		joined[i] = r.Chunk.Text
	}
	allText := strings.Join(joined, "\n")
	if !strings.Contains(allText, "| 01 | Item One |") || !strings.Contains(allText, "| 02 | Item Two |") {
		t.Errorf("expected reconstructed full table containing both Item One and Item Two, got:\n%s", allText)
	}
	if !strings.Contains(allText, "Second half continuation.") {
		t.Errorf("expected neighbor continuation from same section & second document")
	}
}

func TestReranker_UTF8SafeTruncationAndBlendedScore(t *testing.T) {
	var capturedPrompt string
	mockLLM := &rerankMockLLM{
		onJSON: func(prompt string, target any) error {
			capturedPrompt = prompt
			resp := target.(*rerankResponse)
			resp.Rankings = []rerankResult{
				{Index: 0, Score: 0.2},
				{Index: 1, Score: 0.95},
			}
			return nil
		},
	}

	longCyr := strings.Repeat("Український текст без втрати кодування. ", 60)
	results := []domain.SearchResult{
		{Chunk: domain.Chunk{ID: "1", DocumentName: "doc1.pdf", HeadingPath: "Intro", Text: longCyr}, Score: 0.80},
		{Chunk: domain.Chunk{ID: "2", DocumentName: "doc2.pdf", HeadingPath: "Table 2", Text: "| Код | Дисципліна |"}, Score: 0.60},
	}

	r := NewReranker(mockLLM, true)
	out := r.Rerank(context.Background(), "які дисципліни?", results)
	if !utf8.ValidString(capturedPrompt) {
		t.Fatalf("reranker prompt produced invalid UTF-8")
	}
	if !strings.Contains(capturedPrompt, "Section: Table 2") {
		t.Errorf("expected Section breadcrumb inside reranker prompt, got:\n%s", capturedPrompt)
	}
	if out[0].Chunk.ID != "2" {
		t.Errorf("expected chunk 2 reranked first, got %s", out[0].Chunk.ID)
	}
}

func TestClassifyQueryIntent_CyrillicWordBoundariesAndUniversalMultiDoc(t *testing.T) {
	queries := []string{
		"Які предмети доступні на кожній спеціальності?",
		"Які умови передбачені в обох договорах?",
		"What services are available for each tier?",
	}
	for _, q := range queries {
		plan := ClassifyQueryIntent(q)
		if !plan.NeedFullStructure {
			t.Errorf("query %q expected NeedFullStructure=true, got %+v", q, plan)
		}
		if !plan.NeedMultiDocBalance {
			t.Errorf("query %q expected NeedMultiDocBalance=true, got %+v", q, plan)
		}
	}
}
