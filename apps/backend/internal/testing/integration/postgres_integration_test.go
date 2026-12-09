//go:build integration

package integration_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"os"
	"sync"
	"testing"
	"time"

	"university-chatbot/backend/internal/application/features/chat/queries"
	"university-chatbot/backend/internal/domain"
	"university-chatbot/backend/internal/infrastructure/chunker"
	"university-chatbot/backend/internal/infrastructure/postgres"
)

type deterministicTestEmbedder struct{}

func (e *deterministicTestEmbedder) EmbeddingModelName() string { return "test-deterministic-1024" }

// Embed generates a normalized 1024-d deterministic bag-of-trigrams vector so pure
// cosine search and HNSW vs exact search can be verified in real PostgreSQL without API calls.
func (e *deterministicTestEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	vec := make([]float32, 1024)
	runes := []rune(text)
	if len(runes) < 3 {
		vec[0] = 1.0
		return vec, nil
	}
	for i := 0; i <= len(runes)-3; i++ {
		sum := sha256.Sum256([]byte(string(runes[i : i+3])))
		bucket := binary.BigEndian.Uint32(sum[:4]) % 1024
		vec[bucket] += 1.0
	}
	var norm float64
	for _, v := range vec {
		norm += float64(v * v)
	}
	if norm == 0 {
		vec[0] = 1.0
		return vec, nil
	}
	inv := float32(1.0 / math.Sqrt(norm))
	for i := range vec {
		vec[i] *= inv
	}
	return vec, nil
}

func openTestPostgres(t *testing.T) (*postgres.VectorStore, *postgres.DocumentRepo, func()) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("Skipping real PostgreSQL integration test: TEST_DATABASE_URL / DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	db, err := postgres.InitDB(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test postgres: %v", err)
	}
	vs := postgres.NewVectorStore(db, &deterministicTestEmbedder{})
	docRepo := postgres.NewDocumentRepo(db)

	cleanup := func() {
		_ = db.Close()
	}
	return vs, docRepo, cleanup
}

func TestPostgres_HybridRRF_TableReconstruction_And_AtomicReindex(t *testing.T) {
	vs, docRepo, cleanup := openTestPostgres(t)
	defer cleanup()

	ctx := context.Background()
	docID := "int-test-doc-" + time.Now().Format("20060102150405")
	defer func() {
		_ = vs.DeleteByDocumentID(context.Background(), docID)
		_ = docRepo.Delete(context.Background(), docID)
	}()

	_ = docRepo.Create(ctx, &domain.DocumentRecord{
		ID:         docID,
		Filename:   "syllabus_int_test.pdf",
		DocType:    "curriculum",
		Language:   domain.LangUk,
		ChunkCount: 0,
		UploadedBy: "integration-test",
	})

	ch := chunker.NewChunker()
	docV1 := "[[PAGE 1]]\n# 2. Перелік компонент\n| Код | Назва | Кредити |\n|---|---|---|\n| 05.01 | Основи програмування | 5 |\n| 05.02 | Алгоритми | 4 |\n"
	chunks1, parents1 := ch.ChunkStructured(docID, "syllabus_int_test.pdf", 1, "curriculum", "uk", docV1)

	if err := vs.StageDocumentVersion(ctx, docID, "syllabus_int_test.pdf", 1, chunks1, parents1, "test-deterministic-1024"); err != nil {
		t.Fatalf("stage v1: %v", err)
	}
	if err := vs.ActivateDocumentVersion(ctx, docID, 1, true); err != nil {
		t.Fatalf("activate v1: %v", err)
	}

	// Verify HybridSearchRRF + table reconstruction finds v1 table.
	results, _, err := queries.RetrieveStructuralCandidates(ctx, vs, nil, "Які предмети є за кодом 05.01?")
	if err != nil {
		t.Fatalf("retrieve v1: %v", err)
	}
	if len(results) == 0 {
		t.Fatalf("expected non-empty RRF results on live Postgres")
	}

	// Simulate failed candidate v2 rollback -> v1 MUST stay readable concurrently!
	docV2 := "[[PAGE 1]]\n# 2. Перелік компонент\n| Код | Назва | Кредити |\n|---|---|---|\n| 05.99 | Нова дисципліна v2 | 6 |\n"
	chunks2, parents2 := ch.ChunkStructured(docID, "syllabus_int_test.pdf", 2, "curriculum", "uk", docV2)
	if err := vs.StageDocumentVersion(ctx, docID, "syllabus_int_test.pdf", 2, chunks2, parents2, "test-deterministic-1024"); err != nil {
		t.Fatalf("stage v2: %v", err)
	}

	// Concurrent read while v2 is only staged MUST only return v1!
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res, err := vs.HybridSearchRRF(ctx, "Основи програмування", 5)
		if err != nil {
			t.Errorf("concurrent search during staging failed: %v", err)
			return
		}
		for _, r := range res {
			if r.Chunk.DocumentID == docID && r.Chunk.DocumentVersion != 1 {
				t.Errorf("stale unactivated version %d leaked during staging!", r.Chunk.DocumentVersion)
			}
		}
	}()
	wg.Wait()

	if err := vs.RollbackDocumentVersion(ctx, docID, 2, "simulated upstream extraction failure"); err != nil {
		t.Fatalf("rollback v2: %v", err)
	}
	resAfterRollback, err := vs.DenseSearch(ctx, "Основи програмування", 5)
	if err != nil || len(resAfterRollback) == 0 {
		t.Fatalf("expected active v1 preserved after rollback, got len=%d err=%v", len(resAfterRollback), err)
	}

	// Now stage & activate v3 cleanly -> v1 replaced atomically.
	chunks3, parents3 := ch.ChunkStructured(docID, "syllabus_int_test.pdf", 3, "curriculum", "uk", docV2)
	if err := vs.StageDocumentVersion(ctx, docID, "syllabus_int_test.pdf", 3, chunks3, parents3, "test-deterministic-1024"); err != nil {
		t.Fatalf("stage v3: %v", err)
	}
	if err := vs.ActivateDocumentVersion(ctx, docID, 3, true); err != nil {
		t.Fatalf("activate v3: %v", err)
	}
	resV3, err := vs.LexicalSearch(ctx, "05.99 Нова дисципліна", 5)
	if err != nil || len(resV3) == 0 {
		t.Fatalf("expected v3 searchable via FTS GIN after atomic swap, len=%d err=%v", len(resV3), err)
	}
}
