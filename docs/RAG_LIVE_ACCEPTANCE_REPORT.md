# RAG Live Validation & Production Acceptance Report

**Branch:** `fix/rag-regression-universal-retrieval`  
**Pull Request:** https://github.com/Hyptofon/chatbot/pull/2  
**Tracked Issue:** https://github.com/Hyptofon/chatbot/issues/1 (kept open for final owner practical sign-off)  
**Validation Timestamp:** `2026-12-09`

---

## 1. Runtime Configuration Verified (`GATE-01`, no secrets)

- **Backend Process & Port:** Rebuilt Go binary (`apps/backend/bin/chatbot-api.exe`) serving `http://0.0.0.0:8280`.
- **Frontend Server & Proxy:** Astro dev server serving `http://localhost:4321`, proxying `/api` and `/admin/*` requests to `http://localhost:8280` per [astro.config.mjs](../astro.config.mjs).
- **Database:** `chatbot-postgres` (`pgvector/pgvector:pg16`) on port `5432`, schema migrations `1` and `2` applied cleanly (`schema_version`).
- **Configured OpenRouter State:**
  - `openrouter_selection_mode = explicit`
  - `openrouter_active_model = openai/gpt-6-luna`
  - `embedding_model = baai/bge-m3` (1024-dimensional pgvector embeddings)
  - `prompt_variants`: `0` active custom overrides (core grounded prompt engine running).

---

## 2. Live Root Cause Discovered & Fixed (`GATE-03`, `GATE-04`, `GATE-05`)

During live inspection after full structural reindexing of both PDFs (`ca2ed68085635033` [CS, 58 chunks] and `6096e610cd2985c7` [EK, 59 chunks]), direct PostgreSQL dumps proved **100% of original table rows** from both PDFs were accurately extracted, chunked, and stored:
- CS (`ca2ed68085635033`, pages 13–14, Table `7b238597816e44058b25ced49eae4ce0`, Parent `80197fa9...`): All 32 compulsory subjects + 4 practices + thesis (`180` ECTS compulsory + `60` ECTS elective = `240` ECTS).
- EK (`6096e610cd2985c7`, pages 12–13, Table `1d7f88b69485063df2475609256e6c3c`, Parent `66fdfb20...`): All 39 compulsory components (`10.301`–`31.106`, `177` ECTS) + electives (`63` ECTS including original named `"Навчальна дисципліна 1..8"`) + qualification exam `32.102` (`240` ECTS).

Yet the initial live query `"Які предмети доступні на кожній спеціальності?"` omitted Economic Cybernetics items (`HAS EK 05.216 = false`). End-to-end stage tracing in `TestDiagGate05_LiveTrace` isolated the exact cause at **Retrieval (`HybridSearchRRF` + `ClassifyQueryIntent`)**:
1. **Header-Term Domination in Global `LIMIT`:** CS's `heading_path` (`"... зі спеціальності ..."`, FTS weight `'A'`) matched `"спеціальності"` on almost every chunk, filling `18/20` slots in global `LexicalSearch` (`LIMIT 25`) and pushing EK's Table `2.1` (despite ranking `#09` in `DenseSearch`) out of top-`16` `RRF`.
2. **Go RE2 `\b` Cyrillic Boundary & Inflection Gap:** `\b` in Go RE2 only matches ASCII word boundaries, causing `reListQuestion` to return `NeedFullStructure=false` on Ukrainian queries, while `"кожній"` missed `"кожної"`/`"кожного"` in `multiCues` (`NeedMultiDocBalance=false`).

**Targeted Fix Applied (`retrieval.go`, `vector_store.go`):**
- Added per-document window candidate pooling (`denseSearchBalanced`, `lexicalSearchBalanced` using `ROW_NUMBER() OVER (PARTITION BY document_id ...)` with `doc_rn <= 12..14`) inside `HybridSearchRRF`, keeping pure `DenseSearch` untouched for exact parity.
- Replaced ASCII `\b` with Unicode whitespace/punctuation boundaries in `reListQuestion` and generalized `"кожн"` prefix matching in `multiCues`, plus expanded `seedLimit = 16` for multi-doc exhaustive queries.

**Post-Fix Re-Verification (`TestDiagGate05_LiveTrace`):**
- Full EK Table `2.1` (`len=5511` chars) and full CS Table `2.1` (`len=5220` chars) **both reconstructed and packed** (`included=22`, `tokens=18428/22000`, `HAS EK 05.216=true`, `HAS EK 31.125=true`, `HAS CS 05.265=true`).

---

## 3. GATE Summary Matrix

| Gate | Description | Result | Observed Evidence |
|---|---|---|---|
| **GATE-01** | Runtime, Processes, DB, Models | **PASS** | `chatbot-api.exe` on `:8280`, Vite proxy `:4321 -> :8280`, PostgreSQL `pgvector:pg16` v2 migrations |
| **GATE-02** | Document Content Hashes & Atomic Reindex | **PASS** | CS (`58` chunks, v1) & EK (`59` chunks, v1) active; atomic stage/rollback verified live in PG integration (`TestPostgres_HybridRRF_TableReconstruction_And_AtomicReindex`) |
| **GATE-03** | Extraction Ground Truth vs Original PDFs | **PASS** | Direct DB row verification confirmed all `180/60/240` (CS) and `177/63/240` (EK, `39` compulsory + electives + `32.102`) rows match source PDFs without fabricated placeholders |
| **GATE-04** | PostgreSQL Structural & FTS Integrity | **PASS** | Active `document_parent_blocks` (CS `28+` / EK `17+` from p12+), `table_id`, real `page_start`/`page_end`, `fts_vector` GIN active |
| **GATE-05** | Retrieval & Context Pipeline Trace | **PASS** | Post-fix `TestDiagGate05_LiveTrace`: both reconstructed tables enter `AssembleContext` (`tokens=18428/22000`) |
| **GATE-06 (API)** | 18 Live E2E Scenarios (UK 10, EN 6, Paraphrase Cold/Warm) | **PASS** | `18/18` returned `HTTP 200`, `done=true`, zero SSE errors or `data:` leaks; stored verbatim in [gate06_live_transcripts.json](artifacts/gate06_live_transcripts.json) |
| **GATE-06 (Browser UI)** | Interactive Chrome UI Test | **NEEDS MANUAL CHECK (`BLOCKED`)** | `chrome_devtools` MCP tools unavailable in subagent session (`Chrome remote debugging port unavailable`). Server `:4321`, `astro check`, and `npm run build` verified cleanly (`0` errors) |
| **GATE-07** | Universal Multi-Format Live Validation | **PASS** | `TestGate07_UniversalMultiFormat_LiveEmbeddings_Postgres` (`27.67s`): real DOCX, 2-page digital PDF (`0` OCR pages), multi-page UK table, same-filename isolation using live OpenRouter `baai/bge-m3` |
| **GATE-08** | Isolated HNSW Benchmark & Live Latencies | **PASS** | Measured in PostgreSQL `pgvector:pg16` (`N=2000`, `dim=1024`, [hnsw_benchmark_report.json](artifacts/hnsw_benchmark_report.json)) + live OpenRouter SSE p50/p95 (`18` runs) |

---

## 4. Measured Performance Metrics (`GATE-06` Live & `GATE-08` PostgreSQL)

### 4.1 Live End-to-End Chat Streaming (`GATE-06`, `N=17` cold + `1` warm, `openai/gpt-6-luna` + `baai/bge-m3`)
- **Success Rate:** `18 / 18` (`HTTP 200`, `done=true`, `0` truncated responses)
- **Cold TTFT p50 / p95:** **`5,840 ms`** / **`11,059 ms`**
- **Cold Total Duration p50 / p95:** **`6,978 ms`** / **`13,772 ms`**
- **Warm Cache Response (`uk_paraphrase_warm`):** **`638 ms`** total (exact match `4,136` chars vs `13,731 ms` cold miss — **21.5× faster**, clean SSE formatting verified)

### 4.2 Isolated PostgreSQL HNSW vs Exact Search (`GATE-08`, `N=2,000 × 1024-D`, [hnsw_benchmark_report.json](artifacts/hnsw_benchmark_report.json))
- **EXPLAIN ANALYZE Verification:** Confirmed `Index Scan using idx_bench_hnsw_clust_dflt_hnsw` (`Execution Time: 5.792 ms`)
- **Uniform Isotropic (`ef_search=64`):** `Recall@5 = 0.840`, `Recall@10 = 0.820` (`Exact p50 = 14.19 ms` vs `HNSW p50 = 14.90 ms`)
- **Clustered Semantic-Like (`ef_search=40`):** `Recall@5 = 0.952`, `Recall@10 = 0.956` (`Exact p50 = 10.21 ms` vs `HNSW p50 = 8.52 ms`, `HNSW p95 = 19.13 ms` vs `Exact p95 = 52.64 ms`)
- **Clustered Semantic-Like (`ef_search=128`):** `Recall@5 = 0.960`, `Recall@10 = 0.960` (`Exact p50 = 27.50 ms` vs `HNSW p50 = 12.67 ms`)

---

## 5. Final Readiness & Remaining Manual Check

PostgreSQL (`chatbot-postgres`), Go backend (`:8280`), and Astro frontend (`:4321`) are all live and ready for owner acceptance testing.  
**Only residual item:** Interactive Chrome DevTools session check could not be driven automatically (`chrome_devtools` MCP unavailable in environment). Owner can test directly at `http://localhost:4321/` and close Issue #1 once visually confirmed.
