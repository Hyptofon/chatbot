# Universal Document Retrieval & RAG Architecture

## 1. High-Level Data Flow

```mermaid
flowchart LR
    Upload["Document Upload (PDF / DOCX / XLSX / TXT)"] --> Extract["Stage 1: Per-Page Digital + Selective AI OCR"]
    Extract --> Validate["Extraction Validation (Coverage & [[PAGE N]])"]
    Validate --> Chunk["Stage 2: Structural Chunker (ParentBlocks + Contextual Child Chunks)"]
    Chunk --> Stage["Stage 6: Versioned Staging (v+1, is_active = FALSE)"]
    Stage --> Embed["Concurrent Embeddings (BGE-M3 1024-d, RetrievalText)"]
    Embed --> Activate["Atomic DB Swap (is_active flip inside Tx)"]
    Activate --> PG[("PostgreSQL + pgvector HNSW + GIN tsvector")]

    UserQ["User Query + SessionID"] --> History["Fetch ChatMemory BEFORE Retrieval"]
    History --> Rewrite{"Context-Dependent Follow-up?"}
    Rewrite -->|Yes| UtilityLLM["Contextual Query Rewriter (ModelRoleUtility)"]
    Rewrite -->|No| SearchPrep["Search Query Ready"]
    UtilityLLM --> SearchPrep
    SearchPrep --> Hybrid["Dense Cosine + PostgreSQL FTS ('simple') + RRF"]
    PG --> Hybrid
    Hybrid --> Expand["Parent-Child, Neighbor ±1 & Table Reconstruction"]
    Expand --> Assemble["Token-Aware Context Assembler (Model Context Window)"]
    Assemble --> CacheCheck{"Versioned Cache Hit?"}
    CacheCheck -->|Hit| StreamOut["Clean SSE Emit + Sync Memory"]
    CacheCheck -->|Miss| AnswerLLM["OpenRouter StreamCleanAnswer (ModelRoleAnswer)"]
    AnswerLLM --> StreamOut
```

---

## 2. Document Ingestion & Structural Chunking (`FIX-02`, `FIX-03`)

### 2.1 Digital vs Scanned / Mixed PDF Handling
- `parser.ExtractDetailed` inspects every PDF page independently via `github.com/ledongthuc/pdf` (`GetTextByRow` layout preservation with `" | "` column gaps + safe panic recovery to `GetPlainText`).
- Pages passing `IsPageTextReadable` stay deterministic (zero unnecessary LLM calls).
- Only contiguous ranges of pages lacking a digital text layer are routed through `openrouter.ExtractPDFRange` using adaptive page batches (`4 -> 2 -> 1`).
- Every OpenRouter extraction inspects `finish_reason`. Any truncation (`finish_reason == "length"`) halves the batch size cleanly and fails closed (`ErrExtractionTruncated`) if a single page overflows output limits rather than accepting silently cut tables.

### 2.2 Hierarchical Representation & Provenance
`chunker.ChunkStructured` builds a two-tier hierarchy (`Document -> Section/Subsection -> Block -> Chunk`):
- **`ParentBlock`** (`document_parent_blocks`): Holds complete logical units (`table`, `list`, or bounded prose section) with `ID`, `DocumentID`, `DocumentVersion`, `SectionID`, `TableID`, `HeadingPath`, real `PageStart`/`PageEnd`, and `SourceReference`.
- **`Chunk`** (`document_chunks`): Granular retrieval units (Unicode rune-counted, `1400` runes target, `180` runes prose overlap within identical section only; **zero row overlap** inside tables):
  - Clean `Text` holds pure source text (never polluted with synthetic `[Document: ...]` prefixes).
  - `RetrievalText` prepends breadcrumbs (`Document`, `Section`, `Table Columns`) specifically for embedding & FTS indexing.
  - Multi-page pipe tables with identical column structure across consecutive pages automatically strip repeated header rows and link into one shared `TableID` and `ParentBlock`.
  - Unpaginated documents record `PageStart = 0, PageEnd = 0` (`chunk N` in `SourceReference`) instead of fabricating `PageNumber = i + 1`.

---

## 3. PostgreSQL Schema & Atomic Versioned Reindexing (`FIX-07`)

```mermaid
sequenceDiagram
    participant Admin
    participant Handler as IndexHandler
    participant Store as pgvector VectorStore
    participant PG as PostgreSQL

    Admin->>Handler: POST /admin/documents/{id}/reindex
    Handler->>Handler: Acquire per-doc lock (409 if active)
    Note over PG: Active version v1 stays searchable
    Handler->>Store: StageDocumentVersion(docID, v+1, chunks, parents)
    Store->>Store: Concurrent BGE-M3 Embeddings (bounded=4)
    Store->>PG: INSERT v+1 rows with is_active = FALSE
    alt Extraction or Embedding fails
        Store->>PG: RollbackDocumentVersion(docID, v+1, error)
        Note over PG: Active version v1 preserved intact!
    else Validation passes
        Handler->>Store: ActivateDocumentVersion(docID, v+1, purgeOld=true)
        Store->>PG: BEGIN -> Flip v1 is_active=FALSE, v+1 is_active=TRUE -> UPDATE documents -> COMMIT
        Handler->>Handler: Cache.BumpEpoch()
    end
```

---

## 4. Universal Retrieval, Expansion & Table Reconstruction (`FIX-01`, `FIX-13`, `FIX-14`)

1. **Separated Retrieval Channels:**
   - **Dense Semantic:** `1 - (embedding <=> $1)` filtered by `WHERE is_active = TRUE` via HNSW index (without legacy `+0.06` distortion).
   - **Lexical PostgreSQL FTS:** Stored generated column `fts_vector` weighting headings/filename `'A'` and retrieval text `'B'` using `'simple'` config (preserving exact numeric codes `05.265`, `F3`, `422`, `503`) + algorithmic prefix stemming (`term:*`) queried via GIN index & `ts_rank_cd`.
2. **Reciprocal Rank Fusion (`FuseRRF`):** Merges dense and lexical rankings (`k = 60`, `denseWeight = 1.0`, `lexWeight = 0.85`) without mixing raw uncalibrated score scales.
3. **Adaptive Query Classification:** Detects universal structural needs (`IntentFact`, `IntentExhaustiveList`, `IntentMultiDocCompare`, `IntentExactCode`, `IntentSectionOverview`) to adjust `FetchK`, multi-document balancing (`DocumentID`-keyed), and adaptive reranking.
4. **Parent-Child, Neighbor & Table Reconstruction:**
   - Matched chunks carrying a `TableID` trigger `GetChunksByTableID` + `ReconstructTableChunks`: restores complete row order across multi-page tables, deduplicates repeated headers and adjacent overlaps cleanly, and preserves genuine duplicate data rows across positions.
   - Narrative chunks pull `±1` structural neighbors inside the same `SectionID`; lists and compact sections pull enclosing `ParentBlock`s.
5. **UTF-8 Safe Contextual Reranker:** Uses rune-safe excerpts (`1200` runes) enriched with `Document`, `Section`, and `Location` breadcrumbs, blended smoothly with prior hybrid score.

---

## 5. Answer Pipeline, Role Separation, Cache & Streaming (`FIX-04`..`FIX-12`, `FIX-16`)

- **Model Role Separation (`ModelRole`):**
  - `ModelRoleAnswer`: Respects user/admin chat selection and per-request model override.
  - `ModelRoleExtraction` & `ModelRoleUtility`: Dedicated optional env overrides (`EXTRACTION_MODEL`, `UTILITY_MODEL`, `EMBEDDING_MODEL`) isolated from chat overrides.
- **History-First Query Rewriting:** Conversation memory (`GetHistory`) runs before retrieval; context-dependent follow-ups rewrite to standalone queries via `ModelRoleUtility`.
- **Cross-Lingual Retrieval:** English queries run parallel semantic/FTS search on translated Ukrainian + original English queries merged symmetrically with RRF.
- **Token-Aware Context Assembly:** Inspects model context length, computes safe Ukrainian/Latin rune token budget, performs provenance-aware dedup, and uses non-halting bin packing.
- **Clean Cache & Memory Isolation:** `StreamCleanAnswer` separates raw LLM tokens from SSE `data:` framing. `ChatMemory` updates synchronously after verified non-truncated turns; `MemoryCache` stores structured `{text, sources, model, finish_reason}` keyed by model, variant, grounded prompt hash, `corpusEpoch`, language, query, history hash, strategy, and context digest. `BumpEpoch()` invalidates stale cache immediately on index/prompt/model mutations.
- **Resilient SSE:** Server `WriteTimeout: 0` paired with `http.ResponseController.SetWriteDeadline`, thread-safe `: keepalive` heartbeats every `12s`, pre-stream-only retry body replay, explicit `ErrResponseTruncated` handling, and `45s` frontend inactivity timeout with strict `event:` state tracking.

