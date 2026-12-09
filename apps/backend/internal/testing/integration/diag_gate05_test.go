//go:build integration

package integration_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"university-chatbot/backend/internal/application/features/chat/queries"
	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/openrouter"
	"university-chatbot/backend/internal/infrastructure/postgres"
)

func loadDotEnv(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok && os.Getenv(strings.TrimSpace(k)) == "" {
			_ = os.Setenv(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
}

func TestDiagGate05_LiveTrace(t *testing.T) {
	if os.Getenv("RUN_LIVE_DIAG") != "1" {
		t.Skip("Set RUN_LIVE_DIAG=1 to run live GATE-05 trace")
	}
	loadDotEnv(t, "../../../.env")
	dsn := os.Getenv("DATABASE_URL")
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	if dsn == "" || apiKey == "" {
		t.Fatalf("missing DATABASE_URL or OPENROUTER_API_KEY")
	}

	ctx := context.Background()
	db, err := postgres.InitDB(ctx, dsn)
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	defer db.Close()

	orClient := openrouter.NewClient(apiKey)
	vs := postgres.NewVectorStore(db, orClient)

	query := "Які предмети доступні на кожній спеціальності?"
	plan := queries.ClassifyQueryIntent(query)
	fmt.Printf("QUERY: %q\nPLAN: %+v\n", query, plan)
	fmt.Printf("TSQUERY: %s\n", postgres.BuildPostgresTSQuery(query))

	dense, err := vs.DenseSearch(ctx, query, 25)
	if err != nil {
		t.Fatalf("dense: %v", err)
	}
	fmt.Printf("\n--- DENSE TOP 20 ---\n")
	for i, r := range dense {
		if i >= 20 { break }
		fmt.Printf("#%02d doc=%s idx=%d p=%d-%d blk=%s tbl=%s score=%.4f | %s\n",
			i+1, r.Chunk.DocumentID, r.Chunk.ChunkIndex, r.Chunk.PageStart, r.Chunk.PageEnd,
			r.Chunk.BlockType, r.Chunk.TableID, r.Score, r.Chunk.HeadingPath)
	}

	lex, err := vs.LexicalSearch(ctx, query, 25)
	if err != nil {
		t.Fatalf("lex: %v", err)
	}
	fmt.Printf("\n--- LEXICAL TOP 20 ---\n")
	for i, r := range lex {
		if i >= 20 { break }
		fmt.Printf("#%02d doc=%s idx=%d p=%d-%d blk=%s tbl=%s lex=%.4f | %s\n",
			i+1, r.Chunk.DocumentID, r.Chunk.ChunkIndex, r.Chunk.PageStart, r.Chunk.PageEnd,
			r.Chunk.BlockType, r.Chunk.TableID, r.Score, r.Chunk.HeadingPath)
	}

	rrf, err := vs.HybridSearchRRF(ctx, query, 32)
	if err != nil {
		t.Fatalf("rrf: %v", err)
	}
	fmt.Printf("\n--- RRF TOP 20 ---\n")
	for i, r := range rrf {
		if i >= 20 { break }
		fmt.Printf("#%02d doc=%s idx=%d p=%d-%d blk=%s tbl=%s score=%.4f dense=%.4f lex=%.4f ch=%s | %s\n",
			i+1, r.Chunk.DocumentID, r.Chunk.ChunkIndex, r.Chunk.PageStart, r.Chunk.PageEnd,
			r.Chunk.BlockType, r.Chunk.TableID, r.Score, r.DenseScore, r.LexicalScore, r.Channel, r.Chunk.HeadingPath)
	}

	expanded, diag, err := queries.RetrieveStructuralCandidates(ctx, vs, nil, query)
	if err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	fmt.Printf("\n--- EXPANDED (%d items) DIAG=%+v ---\n", len(expanded), diag)
	for i, r := range expanded {
		if i >= 16 { break }
		fmt.Printf("#%02d doc=%s idx=%d p=%d-%d blk=%s tbl=%s score=%.4f ch=%s len=%d | %s\n",
			i+1, r.Chunk.DocumentID, r.Chunk.ChunkIndex, r.Chunk.PageStart, r.Chunk.PageEnd,
			r.Chunk.BlockType, r.Chunk.TableID, r.Score, r.Channel, len(r.Chunk.Text), r.Chunk.HeadingPath)
	}

	assembled := queries.AssembleContext(expanded, nil, 32768, domain.SystemPromptUA, query, plan)
	fmt.Printf("\n--- ASSEMBLED (included=%d skipped=%d tokens=%d/%d) ---\n",
		assembled.IncludedChunks, assembled.SkippedChunks, assembled.EstimatedTokens, assembled.DocBudgetTokens)
	fmt.Printf("HAS EK 05.216 (Економічна кібернетика): %v\n", strings.Contains(assembled.ContextText, "05.216"))
	fmt.Printf("HAS EK 31.125 (Навчальна практика): %v\n", strings.Contains(assembled.ContextText, "31.125"))
	fmt.Printf("HAS CS 05.265 (Python): %v\n", strings.Contains(assembled.ContextText, "05.265"))
}

