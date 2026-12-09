# RAG Regression Analysis & Stabilization Report

**Repository:** `Hyptofon/chatbot`  
**Baseline Audited:** `2d5dfc3` (post-SQLite/Qdrant→PostgreSQL migration, tracked in [Issue #1](https://github.com/Hyptofon/chatbot/issues/1))  
**Reference Pre-Migration Commit:** `7f83337`  
**Stabilized Branch:** `fix/rag-regression-universal-retrieval`  

---

## 1. Confirmed Root Causes of Regression (`7f83337 -> 2d5dfc3`)

Independent source inspection and live diagnostics identified 16 interconnected failure points across the pipeline (`FIX-01`..`FIX-16`):

1. **Score Distortion (`FIX-01`):** `postgres/vector_store.go` added a flat `+0.06` heuristic via PostgreSQL `~*` regex (`buildLexicalRegex`), pushing generic descriptive chunks containing common query stems ahead of continuation table chunks (`0.468`–`0.494`) lacking repeated titles.
2. **PDF Scanned Page Skipping & Extraction Truncation (`FIX-02`):** Local inspection of the 6 PDF files stored in `apps/backend/data/documents` (`79e10e897a710de2.pdf`, `afa85a7f4c4c80bf.pdf`, `c694970f39ec3418.pdf`, `e2c2971b41c966d7.pdf`, `f0eaf08875e93f13.pdf`, `fd8799fd1221bda6.pdf` — 18–19 pages each) confirmed `0` extractable digital text characters (`need_ocr_pages = 18` or `19`), meaning extraction depends 100% on OpenRouter PDF/vision OCR. Previously, `PDFExtractionPrompt` forbade Markdown while chunker required Markdown tables, `ExtractPDFText` ignored `finish_reason == "length"`, and `doWithRetry` re-sent consumed `req.Body` payloads on HTTP retries.
3. **Structure-Blind Flat Chunking & Wrong Page Provenance (`FIX-03`):** `chunker.go` set `PageNumber = i + 1` (ordinal chunk index instead of physical page), split on bytes instead of Unicode runes, dropped document/section headings from continuation chunks, and had no parent blocks or `TableID` continuity.
4. **Destructive Context Break & Fixed Char Cap (`FIX-04`, `FIX-14`):** `AskBotHandler` broke out of context packing on the first chunk overflowing `24000` bytes and deduplicated/grouped sources by `DocumentName` instead of `DocumentID` + version.
5. **Post-Retrieval History & Broken Follow-Ups (`FIX-05`):** `ChatMemory.GetHistory` ran *after* `HybridSearch`, making follow-up queries ("on the second one") fail to resolve referenced entities before retrieval.
6. **Single-Slot Model Coupling (`FIX-06`):** User chat model selection affected extraction/utility paths without role isolation.
7. **Destructive Reindexing (`FIX-07`):** `HandleReindexDocument` and `HandleReindexAll` called `VectorStore.DeleteByDocumentID` *before* extraction or embedding succeeded, wiping searchable data whenever OpenRouter or extraction errored.
8. **SSE Framing Polluting Cache & Memory (`FIX-08`, `FIX-09`, `FIX-10`):** `io.MultiWriter` captured raw `data: token\n\n` wire frames into `MemoryCache` and `ChatMemory`, causing `data: data:` double framing on cache hits and racing asynchronous writes.
9. **Streaming Timeouts & Client Event Misclassification (`FIX-11`, `FIX-12`):** `http.Server.WriteTimeout: 60s` killed long answers; frontend `api.ts` aborted after `15s` and parsed JSON-like text chunks (`{...}`/`[...]`) as `meta`/`sources` events.
10. **Contradictory Prompts & Placeholder Contacts (`FIX-16`):** Runtime prompts embedded `kaf@example.edu.ua` / `+380 (XX) XXX-XX-XX` and allowed blanket refusal templates to append immediately after valid partial lists.

---

## 2. Measured Evaluation Results (`eval_test.go` + `rag_eval_metrics.json`)

Deterministic evaluation suite executed cleanly against the **Universal Multi-Domain Corpus + Issue #1 Regression Fixtures + Holdout Suite** (no mocks returning pre-canned answers; real structural chunker, RRF fusion, table reconstructor, and token-aware context assembler running offline):

| Suite / Metric | Legacy Baseline (`+0.06` / 24k break) | Stabilized Universal Pipeline | Delta / Status |
|---|---|---|---|
| **Average Document Recall** (7 scenarios) | `1.00` | `1.00` | Preserved (`100%`) |
| **Average Required Fact / Table Row Recall** | `0.048` (`4.8%`) | **`1.00` (`100%`)** | **+95.2 pp** |
| **Holdout Unseen Corpus Fact Recall** (2 scenarios) | `0.00` (`0%`) | **`1.00` (`100%`)** | **+100 pp** |
| **Multi-Page 39-Row & 26-Row Table Recovery** | `0.00` (`0%`) | **`1.00` (`100%`)** | Full rows reconstructed |
| **Identical-Filename (`api_spec.pdf`) Disambiguation** | `0.333` | **`1.00`** | Clean `DocumentID` isolation |
| **Pipeline Latency (in-process p50 / p95)** | — | **`0.545 ms` / `1.058 ms`** | Verified (`docs/artifacts/rag_eval_metrics.json`) |

*(Note: p50/p95 above measures retrieval/expansion/assembly CPU latency excluding external OpenRouter network inference & PostgreSQL disk I/O.)*

---

## 3. Environment & Live Integration Execution Status

Honest verification status per Global Engineering Policy:

| Verification Target | Outcome | Evidence / Constraint |
|---|---|---|
| Go Unit & Regression Suites (`13` packages) | **PASS** | `go test -count=1 ./...` + `go test -v -count=1 ./internal/testing/eval/...` (`exit 0`) |
| Frontend TypeScript & Production Build | **PASS** | `npx astro check` (`0` errors, `0` warnings) & `npm run build` (`exit 0`) |
| Live PostgreSQL + pgvector Integration Suite (`TestPostgres_HybridRRF_TableReconstruction_And_AtomicReindex`) | **PASS** | `go test -tags=integration -v -count=1 ./internal/testing/integration/...` passed (`1.002s`, Postgres test `0.47s`) on `pgvector/pgvector:pg16` (`chatbot-postgres`); migration v2 applied cleanly preserving all `136` existing active chunks (`75` + `61`); live FTS `'simple'` `ts_rank_cd` and `<=>` cosine execution (`1.124 ms`) verified |
| Live OpenRouter End-to-End Chat (`GATE-06`, 18 scenarios) & Universal Multi-Format (`GATE-07`) | **PASS** | See [RAG_LIVE_ACCEPTANCE_REPORT.md](RAG_LIVE_ACCEPTANCE_REPORT.md): `18/18` live queries passed (`TTFT p50=5840ms`, `Warm Cache=638ms`); full 39 EK + 32 CS subjects & follow-ups verified |
| Isolated HNSW Benchmark (`GATE-08`, `N=2000 × 1024-D`) | **PASS** | Verified `Index Scan` (`5.792 ms`), clustered `Recall@10 = 0.956–0.960` ([hnsw_benchmark_report.json](artifacts/hnsw_benchmark_report.json)) |
| Interactive Chrome DevTools Browser Subagent Check | **BLOCKED (Manual check needed)** | `chrome_devtools` MCP tools unavailable in subagent session; Astro server `:4321 -> :8280` live and ready for owner check |
| PDF Digital Layer Inspection (6 stored PDFs) | **VERIFIED** | `parser.InspectPDFDigitalLayer` confirmed `0` digital chars (`18/18` & `19/19` OCR-dependent scanned pages). |

---

## 4. Residual Constraints & Final Acceptance

1. **Interactive Browser UI Confirmation:** Chrome DevTools MCP is absent in this environment, so visual rendering verification of streaming tables in `http://localhost:4321/` should be done once manually by the owner before closing Issue #1.
2. **Scanned PDF Dependency:** Because the sample curriculum PDFs contain purely scanned images without an embedded text layer, OCR fidelity remains bounded by either OpenRouter vision/file model quality (`EXTRACTION_MODEL`) or Linux container `pdftoppm` + `tesseract` availability.
3. **Full Live Acceptance Evidence:** Recorded in [RAG_LIVE_ACCEPTANCE_REPORT.md](RAG_LIVE_ACCEPTANCE_REPORT.md) and [gate06_live_transcripts.json](artifacts/gate06_live_transcripts.json).

