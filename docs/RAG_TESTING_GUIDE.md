# RAG Testing & Diagnostics Guide

## 1. Deterministic Unit & Regression Tests (No DB / No API Key Needed)

From `apps/backend/`:
```powershell
go test -count=1 ./...
```

Run the structural chunking, RRF fusion, streaming/cache, atomic reindex, and multi-domain evaluation suites individually:
```powershell
go test -v -count=1 ./internal/infrastructure/chunker/...
go test -v -count=1 ./internal/infrastructure/parser/...
go test -v -count=1 ./internal/infrastructure/postgres/...
go test -v -count=1 ./internal/application/features/chat/queries/...
go test -v -count=1 ./internal/infrastructure/openrouter/...
go test -v -count=1 ./internal/presentation/http/...
```

---

## 2. Universal Document Corpus & Benchmark Suite

Runs the offline comparison (`legacy` baseline vs `stabilized` RRF + Table Reconstruction + Context Assembly) and outputs machine-readable metrics to `docs/artifacts/rag_eval_metrics.json`:
```powershell
cd apps/backend
go test -v -count=1 ./internal/testing/eval/...
```

---

## 3. Real PostgreSQL + pgvector Integration Tests

Requires a running PostgreSQL instance with `pgvector` (e.g. `docker compose up -d postgres` inside `apps/backend`):
```powershell
cd apps/backend
$env:TEST_DATABASE_URL = "postgres://postgres:postgres@localhost:5432/chatbot?sslmode=disable"
go test -tags=integration -v -count=1 ./internal/testing/integration/...
```

Optional live diagnostics & benchmarks against running PostgreSQL + `.env` OpenRouter:
```powershell
# Trace full retrieval -> table reconstruction -> context assembly for a live query
$env:RUN_LIVE_DIAG = "1"
go test -tags=integration -v -count=1 -run TestDiagGate05_LiveTrace ./internal/testing/integration/...

# Universal multi-format live BGE-M3 validation (DOCX, Digital PDF, Multi-page UK table, Same-filename isolation)
$env:RUN_GATE07_LIVE = "1"
go test -tags=integration -v -count=1 -run TestGate07_UniversalMultiFormat_LiveEmbeddings_Postgres ./internal/testing/integration/...

# Isolated 2,000-vector HNSW vs Exact Search benchmark + EXPLAIN ANALYZE
$env:RUN_HNSW_BENCH = "1"
go test -tags=integration -v -count=1 -run TestPostgres_Isolated_HNSW_RecallAndExplainAnalyze ./internal/testing/integration/...
```

To verify compilation even without PostgreSQL running:
```powershell
cd apps/backend
go test -tags=integration -c ./internal/testing/integration
```

---

## 4. Frontend Verification

From repository root (`e:\botangl`):
```powershell
npx astro check
npm run build
```

---

## 5. Diagnosing Poor RAG Answers

Check backend debug logs (`slog` output) for `"RAG turn completed"` and `"Rewrote follow-up query"`:
1. **Extraction loss (PDFs):** Inspect `need_ocr_pages` via `parser.InspectPDFDigitalLayer` or check `upload_jobs.error` for `ErrExtractionTruncated`.
2. **Missing rows in lists/tables:** Verify `chunk_index`, `table_id`, and `parent_id` exist for active chunks (`is_active = TRUE` in `document_chunks`), and verify `tables_reconstructed > 0` in query logs.
3. **Follow-up resolution failure:** Check whether `ChatMemory.GetHistory` returned prior turns before retrieval and whether `Rewrite` fired on context-dependent questions.
4. **Stale cache hits:** Ensure index/prompt/model mutations call `BumpEpoch()` (or restart in-memory cache). Verify stored cache values are JSON payloads without `"data: "` SSE prefixes.
5. **Streaming cutoff:** Verify `finish_reason` (`"stop"` vs `"length"`) and confirm reverse proxies allow idle intervals above `12s` SSE `: keepalive` comments.

