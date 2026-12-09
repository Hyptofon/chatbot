package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"

	"github.com/pgvector/pgvector-go"
	"university-chatbot/backend/internal/domain"
)

const (
	defaultVectorDim      = 1024
	embedConcurrencyLimit = 4
	rrfK                  = 60
	rrfDenseWeight        = 1.0
	rrfLexicalWeight      = 0.85
)

type embedderWithModel interface {
	Embed(ctx context.Context, text string) ([]float32, error)
	EmbeddingModelName() string
}

// VectorStore implements domain.VectorStore and domain.StructuralVectorStore
// using PostgreSQL, pgvector (HNSW cosine distance), and PostgreSQL GIN FTS.
type VectorStore struct {
	db       *sql.DB
	embedder interface {
		Embed(ctx context.Context, text string) ([]float32, error)
	}
}

// NewVectorStore creates a pgvector + FTS backed VectorStore.
func NewVectorStore(db *sql.DB, embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}) *VectorStore {
	return &VectorStore{
		db:       db,
		embedder: embedder,
	}
}

func (v *VectorStore) currentEmbeddingModel() string {
	if m, ok := v.embedder.(embedderWithModel); ok {
		if name := m.EmbeddingModelName(); name != "" {
			return name
		}
	}
	return "baai/bge-m3"
}

// EnsureCollection verifies the pgvector extension and structural tables exist.
func (v *VectorStore) EnsureCollection(ctx context.Context) error {
	return RunMigrations(ctx, v.db)
}

// embedChunksConcurrently embeds chunks using bounded parallelism and reuses identical
// embeddings within the same batch by (embedding_model, embed_text_hash).
func (v *VectorStore) embedChunksConcurrently(ctx context.Context, chunks []domain.Chunk, modelName string) ([][]float32, error) {
	vecs := make([][]float32, len(chunks))
	if len(chunks) == 0 {
		return vecs, nil
	}

	var mu sync.Mutex
	inMemoryCache := make(map[string][]float32, len(chunks))

	type job struct {
		idx       int
		embedText string
		cacheKey  string
	}
	jobs := make(chan job, len(chunks))
	for i, ch := range chunks {
		textToEmbed := ch.RetrievalText
		if textToEmbed == "" {
			textToEmbed = ch.Text
		}
		sum := sha256.Sum256([]byte(modelName + "|" + textToEmbed))
		key := hex.EncodeToString(sum[:])
		jobs <- job{idx: i, embedText: textToEmbed, cacheKey: key}
	}
	close(jobs)

	workers := embedConcurrencyLimit
	if len(chunks) < workers {
		workers = len(chunks)
	}
	if workers < 1 {
		workers = 1
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					return
				}

				mu.Lock()
				cached, ok := inMemoryCache[j.cacheKey]
				mu.Unlock()
				if ok {
					vecs[j.idx] = cached
					continue
				}

				vec, err := v.embedder.Embed(ctx, j.embedText)
				if err != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("pgvector: embed chunk %s: %w", chunks[j.idx].ID, err)
						cancel()
					})
					return
				}
				if len(vec) != defaultVectorDim {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("pgvector: unexpected embedding dimension %d (expected %d) for chunk %s", len(vec), defaultVectorDim, chunks[j.idx].ID)
						cancel()
					})
					return
				}

				mu.Lock()
				inMemoryCache[j.cacheKey] = vec
				mu.Unlock()
				vecs[j.idx] = vec
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}
	return vecs, nil
}

// UpsertChunks embeds each chunk (from RetrievalText when present) and upserts it as active.
func (v *VectorStore) UpsertChunks(ctx context.Context, chunks []domain.Chunk) error {
	if len(chunks) == 0 {
		return nil
	}
	modelName := v.currentEmbeddingModel()
	vecs, err := v.embedChunksConcurrently(ctx, chunks, modelName)
	if err != nil {
		return err
	}

	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("pgvector: begin tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if err = upsertChunkRowsTx(ctx, tx, chunks, vecs, modelName, true); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("pgvector: commit: %w", err)
	}
	return nil
}

func upsertChunkRowsTx(ctx context.Context, tx *sql.Tx, chunks []domain.Chunk, vecs [][]float32, modelName string, isActive bool) error {
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO document_chunks (
			id, document_id, document_version, document_name, text, retrieval_text,
			page_number, page_start, page_end, chunk_index,
			section_id, parent_id, table_id, block_type, heading_path,
			language, content_hash, embedding_model, source_reference,
			metadata, embedding, is_active
		)
		VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10,
			$11, $12, $13, $14, $15,
			$16, $17, $18, $19,
			$20, $21, $22
		)
		ON CONFLICT (id) DO UPDATE SET
			document_id      = EXCLUDED.document_id,
			document_version = EXCLUDED.document_version,
			document_name    = EXCLUDED.document_name,
			text             = EXCLUDED.text,
			retrieval_text   = EXCLUDED.retrieval_text,
			page_number      = EXCLUDED.page_number,
			page_start       = EXCLUDED.page_start,
			page_end         = EXCLUDED.page_end,
			chunk_index      = EXCLUDED.chunk_index,
			section_id       = EXCLUDED.section_id,
			parent_id        = EXCLUDED.parent_id,
			table_id         = EXCLUDED.table_id,
			block_type       = EXCLUDED.block_type,
			heading_path     = EXCLUDED.heading_path,
			language         = EXCLUDED.language,
			content_hash     = EXCLUDED.content_hash,
			embedding_model  = EXCLUDED.embedding_model,
			source_reference = EXCLUDED.source_reference,
			metadata         = EXCLUDED.metadata,
			embedding        = EXCLUDED.embedding,
			is_active        = EXCLUDED.is_active
	`)
	if err != nil {
		return fmt.Errorf("pgvector: prepare upsert: %w", err)
	}
	defer stmt.Close()

	for i, chunk := range chunks {
		metaMap := chunk.Metadata
		if metaMap == nil {
			metaMap = map[string]string{}
		}
		metaBytes, marshalErr := json.Marshal(metaMap)
		if marshalErr != nil {
			return fmt.Errorf("pgvector: marshal metadata %s: %w", chunk.ID, marshalErr)
		}

		ver := chunk.DocumentVersion
		if ver <= 0 {
			ver = 1
		}
		pStart := chunk.PageStart
		if pStart == 0 && chunk.PageNumber > 0 {
			pStart = chunk.PageNumber
		}
		pEnd := chunk.PageEnd
		if pEnd == 0 {
			pEnd = pStart
		}
		chunkIdx := chunk.ChunkIndex
		if chunkIdx <= 0 {
			chunkIdx = i + 1
		}
		blockType := chunk.BlockType
		if blockType == "" {
			blockType = "text"
		}
		embModel := chunk.EmbeddingModel
		if embModel == "" {
			embModel = modelName
		}

		if _, execErr := stmt.ExecContext(
			ctx,
			chunk.ID,
			chunk.DocumentID,
			ver,
			chunk.DocumentName,
			chunk.Text,
			chunk.RetrievalText,
			pStart,
			pStart,
			pEnd,
			chunkIdx,
			chunk.SectionID,
			chunk.ParentID,
			chunk.TableID,
			blockType,
			chunk.HeadingPath,
			chunk.Language,
			chunk.ContentHash,
			embModel,
			chunk.SourceReference,
			string(metaBytes),
			pgvector.NewVector(vecs[i]),
			isActive,
		); execErr != nil {
			return fmt.Errorf("pgvector: upsert chunk %s: %w", chunk.ID, execErr)
		}
	}
	return nil
}

// DenseSearch executes pure cosine similarity retrieval on active chunks using pgvector (<=>),
// without heuristic bonuses or score distortion.
func (v *VectorStore) DenseSearch(ctx context.Context, query string, topK int) ([]domain.SearchResult, error) {
	if topK <= 0 {
		topK = 10
	}
	vec, err := v.embedder.Embed(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("pgvector: embed query: %w", err)
	}
	vecLit := pgvector.NewVector(vec)

	rows, err := v.db.QueryContext(ctx, `
		SELECT id, document_id, document_version, document_name, text, retrieval_text,
		       page_number, page_start, page_end, chunk_index,
		       section_id, parent_id, table_id, block_type, heading_path,
		       language, content_hash, embedding_model, source_reference, metadata,
		       1 - (embedding <=> $1) AS score
		FROM document_chunks
		WHERE is_active = TRUE
		ORDER BY embedding <=> $1, document_id ASC, chunk_index ASC
		LIMIT $2
	`, vecLit, topK)
	if err != nil {
		return nil, fmt.Errorf("pgvector: dense search: %w", err)
	}
	defer rows.Close()

	return scanScoredChunks(rows, "dense")
}

// LexicalSearch runs independent PostgreSQL full-text search using the stored GIN tsvector
// index (`fts_vector`) and weighted `ts_rank_cd`.
func (v *VectorStore) LexicalSearch(ctx context.Context, query string, topK int) ([]domain.SearchResult, error) {
	if topK <= 0 {
		topK = 10
	}
	tsQuery := BuildPostgresTSQuery(query)
	if tsQuery == "" {
		return nil, nil
	}

	rows, err := v.db.QueryContext(ctx, `
		WITH q AS (SELECT to_tsquery('simple', $1) AS tsq)
		SELECT c.id, c.document_id, c.document_version, c.document_name, c.text, c.retrieval_text,
		       c.page_number, c.page_start, c.page_end, c.chunk_index,
		       c.section_id, c.parent_id, c.table_id, c.block_type, c.heading_path,
		       c.language, c.content_hash, c.embedding_model, c.source_reference, c.metadata,
		       ts_rank_cd(c.fts_vector, q.tsq, 32)::float8 AS score
		FROM document_chunks c, q
		WHERE c.is_active = TRUE
		  AND c.fts_vector @@ q.tsq
		ORDER BY score DESC, c.document_id ASC, c.chunk_index ASC
		LIMIT $2
	`, tsQuery, topK)
	if err != nil {
		return nil, fmt.Errorf("pgvector: lexical search: %w", err)
	}
	defer rows.Close()

	return scanScoredChunks(rows, "lexical")
}

// HybridSearch implements domain.VectorStore via separated dense + FTS retrieval fused with RRF.
func (v *VectorStore) HybridSearch(ctx context.Context, query string, topK int) ([]domain.SearchResult, error) {
	return v.HybridSearchRRF(ctx, query, topK)
}

// HybridSearchRRF executes balanced dense vector similarity and PostgreSQL GIN FTS
// channels in parallel (capping per-document slots before global cutoff so repeated
// document headers cannot crowd out relevant tables from other documents), then combines
// them with Reciprocal Rank Fusion (RRF).
func (v *VectorStore) HybridSearchRRF(ctx context.Context, query string, topK int) ([]domain.SearchResult, error) {
	if topK <= 0 {
		topK = 10
	}
	candidateLimit := topK * 2
	if candidateLimit < 32 {
		candidateLimit = 32
	}
	perDocCap := 12
	if topK > 24 {
		perDocCap = 14
	}

	var (
		denseRes []domain.SearchResult
		denseErr error
		lexRes   []domain.SearchResult
		lexErr   error
		wg       sync.WaitGroup
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		denseRes, denseErr = v.denseSearchBalanced(ctx, query, perDocCap, candidateLimit)
	}()
	go func() {
		defer wg.Done()
		lexRes, lexErr = v.lexicalSearchBalanced(ctx, query, perDocCap, candidateLimit)
	}()
	wg.Wait()

	if denseErr != nil {
		return nil, denseErr
	}
	if lexErr != nil {
		// Graceful FTS degradation: log warning and return clean dense parity results.
		slog.Warn("PostgreSQL FTS search failed, falling back to dense results", "error", lexErr)
		if len(denseRes) > topK {
			return denseRes[:topK], nil
		}
		return denseRes, nil
	}

	return FuseRRF(denseRes, lexRes, rrfK, rrfDenseWeight, rrfLexicalWeight, topK), nil
}

// search using vector similarity + PostgreSQL GIN FTS with Reciprocal Rank Fusion (RRF)
func (v *VectorStore) denseSearchBalanced(ctx context.Context, query string, perDocCap, totalLimit int) ([]domain.SearchResult, error) {
	vec, err := v.embedder.Embed(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("pgvector: embed query: %w", err)
	}
	vecLit := pgvector.NewVector(vec)

	rows, err := v.db.QueryContext(ctx, `
		WITH ranked AS (
			SELECT id, document_id, document_version, document_name, text, retrieval_text,
			       page_number, page_start, page_end, chunk_index,
			       section_id, parent_id, table_id, block_type, heading_path,
			       language, content_hash, embedding_model, source_reference, metadata,
			       1 - (embedding <=> $1) AS score,
			       ROW_NUMBER() OVER (PARTITION BY document_id ORDER BY embedding <=> $1, chunk_index ASC) AS doc_rn
			FROM document_chunks
			WHERE is_active = TRUE
		)
		SELECT id, document_id, document_version, document_name, text, retrieval_text,
		       page_number, page_start, page_end, chunk_index,
		       section_id, parent_id, table_id, block_type, heading_path,
		       language, content_hash, embedding_model, source_reference, metadata,
		       score
		FROM ranked
		WHERE doc_rn <= $2
		ORDER BY score DESC, document_id ASC, chunk_index ASC
		LIMIT $3
	`, vecLit, perDocCap, totalLimit)
	if err != nil {
		return nil, fmt.Errorf("pgvector: balanced dense search: %w", err)
	}
	defer rows.Close()
	return scanScoredChunks(rows, "dense")
}

// search using PostgreSQL GIN FTS with Reciprocal Rank Fusion (RRF)
func (v *VectorStore) lexicalSearchBalanced(ctx context.Context, query string, perDocCap, totalLimit int) ([]domain.SearchResult, error) {
	tsQuery := BuildPostgresTSQuery(query)
	if tsQuery == "" {
		return nil, nil
	}
	rows, err := v.db.QueryContext(ctx, `
		WITH q AS (SELECT to_tsquery('simple', $1) AS tsq),
		ranked AS (
			SELECT c.id, c.document_id, c.document_version, c.document_name, c.text, c.retrieval_text,
			       c.page_number, c.page_start, c.page_end, c.chunk_index,
			       c.section_id, c.parent_id, c.table_id, c.block_type, c.heading_path,
			       c.language, c.content_hash, c.embedding_model, c.source_reference, c.metadata,
			       ts_rank_cd(c.fts_vector, q.tsq, 32)::float8 AS score,
			       ROW_NUMBER() OVER (PARTITION BY c.document_id ORDER BY ts_rank_cd(c.fts_vector, q.tsq, 32) DESC, c.chunk_index ASC) AS doc_rn
			FROM document_chunks c, q
			WHERE c.is_active = TRUE
			  AND c.fts_vector @@ q.tsq
		)
		SELECT id, document_id, document_version, document_name, text, retrieval_text,
		       page_number, page_start, page_end, chunk_index,
		       section_id, parent_id, table_id, block_type, heading_path,
		       language, content_hash, embedding_model, source_reference, metadata,
		       score
		FROM ranked
		WHERE doc_rn <= $2
		ORDER BY score DESC, document_id ASC, chunk_index ASC
		LIMIT $3
	`, tsQuery, perDocCap, totalLimit)
	if err != nil {
		return nil, fmt.Errorf("pgvector: balanced lexical search: %w", err)
	}
	defer rows.Close()
	return scanScoredChunks(rows, "lexical")
}

// GetParentBlocksByIDs fetches logical parent sections/tables for matched child chunks.
func (v *VectorStore) GetParentBlocksByIDs(ctx context.Context, parentIDs []string) ([]domain.ParentBlock, error) {
	if len(parentIDs) == 0 {
		return nil, nil
	}
	rows, err := v.db.QueryContext(ctx, `
		SELECT id, document_id, document_version, document_name, section_id, table_id,
		       block_type, heading_path, page_start, page_end, order_index,
		       text, language, source_reference, created_at
		FROM document_parent_blocks
		WHERE id = ANY($1) AND is_active = TRUE
		ORDER BY document_id ASC, order_index ASC
	`, stringSliceParam(parentIDs))
	if err != nil {
		return nil, fmt.Errorf("pgvector: get parent blocks: %w", err)
	}
	defer rows.Close()

	var blocks []domain.ParentBlock
	for rows.Next() {
		var pb domain.ParentBlock
		var lang string
		if err := rows.Scan(
			&pb.ID, &pb.DocumentID, &pb.DocumentVersion, &pb.DocumentName,
			&pb.SectionID, &pb.TableID, &pb.BlockType, &pb.HeadingPath,
			&pb.PageStart, &pb.PageEnd, &pb.OrderIndex,
			&pb.Text, &lang, &pb.SourceReference, &pb.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("pgvector: scan parent block: %w", err)
		}
		pb.Language = domain.Language(lang)
		blocks = append(blocks, pb)
	}
	return blocks, rows.Err()
}

// GetChunksByTableID returns all active chunks belonging to a single reconstructed table, ordered sequentially.
func (v *VectorStore) GetChunksByTableID(ctx context.Context, documentID string, version int, tableID string) ([]domain.Chunk, error) {
	if documentID == "" || tableID == "" {
		return nil, nil
	}
	if version <= 0 {
		version = 1
	}
	rows, err := v.db.QueryContext(ctx, `
		SELECT id, document_id, document_version, document_name, text, retrieval_text,
		       page_number, page_start, page_end, chunk_index,
		       section_id, parent_id, table_id, block_type, heading_path,
		       language, content_hash, embedding_model, source_reference, metadata
		FROM document_chunks
		WHERE document_id = $1 AND document_version = $2 AND table_id = $3 AND is_active = TRUE
		ORDER BY chunk_index ASC, id ASC
	`, documentID, version, tableID)
	if err != nil {
		return nil, fmt.Errorf("pgvector: get table chunks: %w", err)
	}
	defer rows.Close()
	return scanChunks(rows)
}

// GetNeighborChunks fetches structural sibling chunks around chunkIndex within the same document, version, and section.
func (v *VectorStore) GetNeighborChunks(ctx context.Context, documentID string, version int, chunkIndex, delta int, sectionID string) ([]domain.Chunk, error) {
	if documentID == "" || chunkIndex <= 0 || delta <= 0 {
		return nil, nil
	}
	if version <= 0 {
		version = 1
	}
	minIdx := chunkIndex - delta
	if minIdx < 1 {
		minIdx = 1
	}
	maxIdx := chunkIndex + delta

	var (
		rows *sql.Rows
		err  error
	)
	if sectionID != "" {
		rows, err = v.db.QueryContext(ctx, `
			SELECT id, document_id, document_version, document_name, text, retrieval_text,
			       page_number, page_start, page_end, chunk_index,
			       section_id, parent_id, table_id, block_type, heading_path,
			       language, content_hash, embedding_model, source_reference, metadata
			FROM document_chunks
			WHERE document_id = $1 AND document_version = $2 AND is_active = TRUE
			  AND section_id = $3
			  AND chunk_index BETWEEN $4 AND $5
			ORDER BY chunk_index ASC, id ASC
		`, documentID, version, sectionID, minIdx, maxIdx)
	} else {
		rows, err = v.db.QueryContext(ctx, `
			SELECT id, document_id, document_version, document_name, text, retrieval_text,
			       page_number, page_start, page_end, chunk_index,
			       section_id, parent_id, table_id, block_type, heading_path,
			       language, content_hash, embedding_model, source_reference, metadata
			FROM document_chunks
			WHERE document_id = $1 AND document_version = $2 AND is_active = TRUE
			  AND chunk_index BETWEEN $3 AND $4
			ORDER BY chunk_index ASC, id ASC
		`, documentID, version, minIdx, maxIdx)
	}
	if err != nil {
		return nil, fmt.Errorf("pgvector: get neighbor chunks: %w", err)
	}
	defer rows.Close()
	return scanChunks(rows)
}

// NextDocumentVersion returns max(existing versions) + 1 so staged reindexing never collides.
func (v *VectorStore) NextDocumentVersion(ctx context.Context, documentID string) (int, error) {
	var maxVer sql.NullInt64
	err := v.db.QueryRowContext(ctx, `
		SELECT GREATEST(
			COALESCE((SELECT MAX(version) FROM document_versions WHERE document_id = $1), 0),
			COALESCE((SELECT MAX(document_version) FROM document_chunks WHERE document_id = $1), 0),
			COALESCE((SELECT active_version FROM documents WHERE id = $1), 0)
		)
	`, documentID).Scan(&maxVer)
	if err != nil {
		return 0, fmt.Errorf("pgvector: next document version: %w", err)
	}
	if !maxVer.Valid || maxVer.Int64 < 1 {
		return 1, nil
	}
	return int(maxVer.Int64) + 1, nil
}

// StageDocumentVersion embeds and persists inactive chunks & parent blocks for a candidate document version.
// Existing active chunks remain completely untouched and searchable until ActivateDocumentVersion succeeds.
func (v *VectorStore) StageDocumentVersion(
	ctx context.Context,
	documentID, docName string,
	version int,
	chunks []domain.Chunk,
	parents []domain.ParentBlock,
	embeddingModel string,
) error {
	if len(chunks) == 0 {
		return fmt.Errorf("pgvector: cannot stage empty chunk list for %s v%d", documentID, version)
	}
	if embeddingModel == "" {
		embeddingModel = v.currentEmbeddingModel()
	}

	// Ensure all chunks/parents carry coherent version & doc metadata before embedding.
	for i := range chunks {
		chunks[i].DocumentID = documentID
		chunks[i].DocumentVersion = version
		if docName != "" {
			chunks[i].DocumentName = docName
		}
		if chunks[i].EmbeddingModel == "" {
			chunks[i].EmbeddingModel = embeddingModel
		}
	}
	for i := range parents {
		parents[i].DocumentID = documentID
		parents[i].DocumentVersion = version
		if docName != "" {
			parents[i].DocumentName = docName
		}
	}

	// Compute all external OpenRouter embeddings BEFORE opening the short write transaction.
	vecs, err := v.embedChunksConcurrently(ctx, chunks, embeddingModel)
	if err != nil {
		_ = v.RollbackDocumentVersion(context.Background(), documentID, version, err.Error())
		return err
	}

	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("pgvector: stage begin tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.ExecContext(ctx, `
		INSERT INTO document_versions (document_id, version, status, chunk_count, embedding_model, error)
		VALUES ($1, $2, 'staging', $3, $4, '')
		ON CONFLICT (document_id, version) DO UPDATE SET
			status          = 'staging',
			chunk_count     = EXCLUDED.chunk_count,
			embedding_model = EXCLUDED.embedding_model,
			error           = ''
	`, documentID, version, len(chunks), embeddingModel); err != nil {
		return fmt.Errorf("pgvector: record staging version: %w", err)
	}

	// Clean any partial stale rows for this exact candidate version before inserting.
	if _, err = tx.ExecContext(ctx, `DELETE FROM document_chunks WHERE document_id = $1 AND document_version = $2`, documentID, version); err != nil {
		return fmt.Errorf("pgvector: clean staging chunks: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM document_parent_blocks WHERE document_id = $1 AND document_version = $2`, documentID, version); err != nil {
		return fmt.Errorf("pgvector: clean staging parent blocks: %w", err)
	}

	if err = upsertParentBlocksTx(ctx, tx, parents, false); err != nil {
		return err
	}
	if err = upsertChunkRowsTx(ctx, tx, chunks, vecs, embeddingModel, false); err != nil {
		return err
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("pgvector: stage commit: %w", err)
	}
	return nil
}

// ActivateDocumentVersion validates staged rows and atomically flips active flags so queries see v+1 cleanly.
func (v *VectorStore) ActivateDocumentVersion(ctx context.Context, documentID string, version int, purgeOld bool) error {
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("pgvector: activate begin tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var stagedCount int
	if err = tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM document_chunks WHERE document_id = $1 AND document_version = $2
	`, documentID, version).Scan(&stagedCount); err != nil {
		return fmt.Errorf("pgvector: verify staged count: %w", err)
	}
	if stagedCount == 0 {
		return fmt.Errorf("pgvector: staged version %d for document %s has 0 chunks", version, documentID)
	}

	// Deactivate previous versions, activate staged version.
	if _, err = tx.ExecContext(ctx, `
		UPDATE document_chunks SET is_active = FALSE WHERE document_id = $1 AND document_version <> $2 AND is_active = TRUE
	`, documentID, version); err != nil {
		return fmt.Errorf("pgvector: deactivate old chunks: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE document_chunks SET is_active = TRUE WHERE document_id = $1 AND document_version = $2
	`, documentID, version); err != nil {
		return fmt.Errorf("pgvector: activate new chunks: %w", err)
	}

	if _, err = tx.ExecContext(ctx, `
		UPDATE document_parent_blocks SET is_active = FALSE WHERE document_id = $1 AND document_version <> $2 AND is_active = TRUE
	`, documentID, version); err != nil {
		return fmt.Errorf("pgvector: deactivate old parent blocks: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE document_parent_blocks SET is_active = TRUE WHERE document_id = $1 AND document_version = $2
	`, documentID, version); err != nil {
		return fmt.Errorf("pgvector: activate new parent blocks: %w", err)
	}

	if _, err = tx.ExecContext(ctx, `
		UPDATE document_versions SET status = 'superseded' WHERE document_id = $1 AND version <> $2 AND status = 'active'
	`, documentID, version); err != nil {
		return fmt.Errorf("pgvector: supersede old version record: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE document_versions SET status = 'active', chunk_count = $3, activated_at = NOW()
		WHERE document_id = $1 AND version = $2
	`, documentID, version, stagedCount); err != nil {
		return fmt.Errorf("pgvector: activate version record: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE documents SET active_version = $2, chunk_count = $3 WHERE id = $1
	`, documentID, version, stagedCount); err != nil {
		return fmt.Errorf("pgvector: update document active_version: %w", err)
	}

	if purgeOld {
		if _, err = tx.ExecContext(ctx, `
			DELETE FROM document_chunks WHERE document_id = $1 AND document_version <> $2 AND is_active = FALSE
		`, documentID, version); err != nil {
			return fmt.Errorf("pgvector: purge superseded chunks: %w", err)
		}
		if _, err = tx.ExecContext(ctx, `
			DELETE FROM document_parent_blocks WHERE document_id = $1 AND document_version <> $2 AND is_active = FALSE
		`, documentID, version); err != nil {
			return fmt.Errorf("pgvector: purge superseded parent blocks: %w", err)
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("pgvector: activate commit: %w", err)
	}
	return nil
}

// RollbackDocumentVersion cleans any incomplete candidate version rows while leaving active version intact.
func (v *VectorStore) RollbackDocumentVersion(ctx context.Context, documentID string, version int, reason string) error {
	if documentID == "" || version <= 0 {
		return nil
	}
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, _ = tx.ExecContext(ctx, `DELETE FROM document_chunks WHERE document_id = $1 AND document_version = $2 AND is_active = FALSE`, documentID, version)
	_, _ = tx.ExecContext(ctx, `DELETE FROM document_parent_blocks WHERE document_id = $1 AND document_version = $2 AND is_active = FALSE`, documentID, version)
	_, _ = tx.ExecContext(ctx, `
		INSERT INTO document_versions (document_id, version, status, error)
		VALUES ($1, $2, 'failed', $3)
		ON CONFLICT (document_id, version) DO UPDATE SET
			status = CASE WHEN document_versions.status = 'active' THEN 'active' ELSE 'failed' END,
			error  = EXCLUDED.error
	`, documentID, version, reason)
	return tx.Commit()
}

func upsertParentBlocksTx(ctx context.Context, tx *sql.Tx, parents []domain.ParentBlock, isActive bool) error {
	if len(parents) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO document_parent_blocks (
			id, document_id, document_version, document_name, section_id, table_id,
			block_type, heading_path, page_start, page_end, order_index,
			text, language, source_reference, is_active
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (id) DO UPDATE SET
			document_version = EXCLUDED.document_version,
			document_name    = EXCLUDED.document_name,
			section_id       = EXCLUDED.section_id,
			table_id         = EXCLUDED.table_id,
			block_type       = EXCLUDED.block_type,
			heading_path     = EXCLUDED.heading_path,
			page_start       = EXCLUDED.page_start,
			page_end         = EXCLUDED.page_end,
			order_index      = EXCLUDED.order_index,
			text             = EXCLUDED.text,
			language         = EXCLUDED.language,
			source_reference = EXCLUDED.source_reference,
			is_active        = EXCLUDED.is_active
	`)
	if err != nil {
		return fmt.Errorf("pgvector: prepare parent upsert: %w", err)
	}
	defer stmt.Close()

	for _, pb := range parents {
		ver := pb.DocumentVersion
		if ver <= 0 {
			ver = 1
		}
		if _, err := stmt.ExecContext(
			ctx,
			pb.ID, pb.DocumentID, ver, pb.DocumentName, pb.SectionID, pb.TableID,
			pb.BlockType, pb.HeadingPath, pb.PageStart, pb.PageEnd, pb.OrderIndex,
			pb.Text, string(pb.Language), pb.SourceReference, isActive,
		); err != nil {
			return fmt.Errorf("pgvector: upsert parent block %s: %w", pb.ID, err)
		}
	}
	return nil
}

// DeleteByDocumentID removes all chunks, parent blocks, and version records for the given document ID.
func (v *VectorStore) DeleteByDocumentID(ctx context.Context, documentID string) error {
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM document_chunks WHERE document_id = $1`, documentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_parent_blocks WHERE document_id = $1`, documentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM document_versions WHERE document_id = $1`, documentID); err != nil {
		return err
	}
	return tx.Commit()
}

// RenameDocumentPayload updates document_name across chunks and parent blocks.
func (v *VectorStore) RenameDocumentPayload(ctx context.Context, documentID string, newName string) error {
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE document_chunks SET document_name = $1 WHERE document_id = $2`, newName, documentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE document_parent_blocks SET document_name = $1 WHERE document_id = $2`, newName, documentID); err != nil {
		return err
	}
	return tx.Commit()
}

// Ping checks PostgreSQL connectivity.
func (v *VectorStore) Ping(ctx context.Context) error {
	return v.db.PingContext(ctx)
}

func scanScoredChunks(rows *sql.Rows, channel string) ([]domain.SearchResult, error) {
	var results []domain.SearchResult
	for rows.Next() {
		var chunk domain.Chunk
		var metaRaw []byte
		var score float64
		if err := rows.Scan(
			&chunk.ID, &chunk.DocumentID, &chunk.DocumentVersion, &chunk.DocumentName,
			&chunk.Text, &chunk.RetrievalText,
			&chunk.PageNumber, &chunk.PageStart, &chunk.PageEnd, &chunk.ChunkIndex,
			&chunk.SectionID, &chunk.ParentID, &chunk.TableID, &chunk.BlockType, &chunk.HeadingPath,
			&chunk.Language, &chunk.ContentHash, &chunk.EmbeddingModel, &chunk.SourceReference, &metaRaw,
			&score,
		); err != nil {
			return nil, fmt.Errorf("pgvector: scan scored chunk: %w", err)
		}
		if len(metaRaw) > 0 {
			_ = json.Unmarshal(metaRaw, &chunk.Metadata)
		}
		sr := domain.SearchResult{
			Chunk:   chunk,
			Score:   float32(score),
			Channel: channel,
		}
		if channel == "dense" {
			sr.DenseScore = float32(score)
		} else if channel == "lexical" {
			sr.LexicalScore = float32(score)
		}
		results = append(results, sr)
	}
	return results, rows.Err()
}

func scanChunks(rows *sql.Rows) ([]domain.Chunk, error) {
	var chunks []domain.Chunk
	for rows.Next() {
		var chunk domain.Chunk
		var metaRaw []byte
		if err := rows.Scan(
			&chunk.ID, &chunk.DocumentID, &chunk.DocumentVersion, &chunk.DocumentName,
			&chunk.Text, &chunk.RetrievalText,
			&chunk.PageNumber, &chunk.PageStart, &chunk.PageEnd, &chunk.ChunkIndex,
			&chunk.SectionID, &chunk.ParentID, &chunk.TableID, &chunk.BlockType, &chunk.HeadingPath,
			&chunk.Language, &chunk.ContentHash, &chunk.EmbeddingModel, &chunk.SourceReference, &metaRaw,
		); err != nil {
			return nil, fmt.Errorf("pgvector: scan chunk: %w", err)
		}
		if len(metaRaw) > 0 {
			_ = json.Unmarshal(metaRaw, &chunk.Metadata)
		}
		chunks = append(chunks, chunk)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(chunks, func(i, j int) bool {
		if chunks[i].ChunkIndex != chunks[j].ChunkIndex {
			return chunks[i].ChunkIndex < chunks[j].ChunkIndex
		}
		return chunks[i].ID < chunks[j].ID
	})
	return chunks, nil
}

// stringSliceParam formats a deduplicated TEXT[] literal safe for database/sql ANY($1) without pq dependency.
func stringSliceParam(items []string) any {
	seen := make(map[string]bool, len(items))
	clean := make([]string, 0, len(items))
	for _, s := range items {
		if s != "" && !seen[s] {
			seen[s] = true
			clean = append(clean, s)
		}
	}
	return pgTextArray(clean)
}

type pgTextArray []string

func (a pgTextArray) Value() (any, error) {
	if len(a) == 0 {
		return "{}", nil
	}
	var b []byte
	b = append(b, '{')
	for i, s := range a {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '"')
		for j := 0; j < len(s); j++ {
			if s[j] == '"' || s[j] == '\\' {
				b = append(b, '\\')
			}
			b = append(b, s[j])
		}
		b = append(b, '"')
	}
	b = append(b, '}')
	return string(b), nil
}
