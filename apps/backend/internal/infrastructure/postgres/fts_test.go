package postgres

import (
	"strings"
	"testing"

	"university-chatbot/backend/internal/domain"
)

func TestBuildPostgresTSQuery_UniversalTokensAndCodes(t *testing.T) {
	qUA := BuildPostgresTSQuery("Які предмети доступні за кодом 05.265 та F3?")
	if !strings.Contains(qUA, "(05 & 265)") {
		t.Errorf("expected dotted code clause (05 & 265), got %q", qUA)
	}
	if !strings.Contains(qUA, "f3") {
		t.Errorf("expected alphanumeric code f3, got %q", qUA)
	}
	if !strings.Contains(qUA, "предме:*") {
		t.Errorf("expected inflected Ukrainian prefix stem, got %q", qUA)
	}
	if strings.Contains(qUA, "які") {
		t.Errorf("expected grammatical stopword filtered out, got %q", qUA)
	}

	qEN := BuildPostgresTSQuery("What is the termination clause in Agreement-2025?")
	if !strings.Contains(qEN, "(agreement & 2025)") {
		t.Errorf("expected hyphenated code/term clause, got %q", qEN)
	}
	if !strings.Contains(qEN, "terminat") {
		t.Errorf("expected stemmed English prefix clause, got %q", qEN)
	}

	// Ensure special characters never leak unsafe tsquery operators.
	qDirty := BuildPostgresTSQuery("test's (query): !bad & | *")
	if strings.ContainsAny(qDirty, "'!*") && !strings.Contains(qDirty, ":*") {
		t.Errorf("unexpected unsafe operator in tsquery: %q", qDirty)
	}
}

func TestFuseRRF_DeterministicRankingAndTieBreaking(t *testing.T) {
	dense := []domain.SearchResult{
		{Chunk: domain.Chunk{ID: "c1", DocumentID: "d1", ChunkIndex: 1}, Score: 0.91},
		{Chunk: domain.Chunk{ID: "c2", DocumentID: "d1", ChunkIndex: 2}, Score: 0.72},
		{Chunk: domain.Chunk{ID: "c3", DocumentID: "d2", ChunkIndex: 1}, Score: 0.65},
	}
	lex := []domain.SearchResult{
		{Chunk: domain.Chunk{ID: "c2", DocumentID: "d1", ChunkIndex: 2}, Score: 0.45},
		{Chunk: domain.Chunk{ID: "c4", DocumentID: "d2", ChunkIndex: 5}, Score: 0.38},
	}

	fused := FuseRRF(dense, lex, 60, 1.0, 0.85, 10)
	if len(fused) != 4 {
		t.Fatalf("expected 4 unique results, got %d", len(fused))
	}

	// c2 hits both dense (#2) and lexical (#1), so RRF places c2 ahead of single-channel c1!
	if fused[0].Chunk.ID != "c2" || fused[0].Channel != "hybrid" {
		t.Errorf("expected consensus hit c2 first as hybrid, got %s (%s)", fused[0].Chunk.ID, fused[0].Channel)
	}
	if fused[0].DenseScore < 0.7 || fused[0].LexicalScore < 0.4 {
		t.Errorf("expected preserved raw dense and lexical channel scores, got dense=%f lex=%f", fused[0].DenseScore, fused[0].LexicalScore)
	}
	if fused[1].Chunk.ID != "c1" || fused[1].Channel != "dense" {
		t.Errorf("expected c1 second as dense, got %s (%s)", fused[1].Chunk.ID, fused[1].Channel)
	}
	if fused[3].Chunk.ID != "c4" || fused[3].Channel != "lexical" {
		t.Errorf("expected c4 fourth as lexical, got %s (%s)", fused[3].Chunk.ID, fused[3].Channel)
	}
}
