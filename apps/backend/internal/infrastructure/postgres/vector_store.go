package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/pgvector/pgvector-go"
	"university-chatbot/backend/internal/domain"
)

// VectorStore implements domain.VectorStore using PostgreSQL and pgvector.
// Stores 1024-dimensional cosine embeddings in the "document_chunks" table.
type VectorStore struct {
	db       *sql.DB
	embedder interface {
		Embed(ctx context.Context, text string) ([]float32, error)
	}
}

// NewVectorStore creates a pgvector-backed VectorStore.
func NewVectorStore(db *sql.DB, embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}) *VectorStore {
	return &VectorStore{
		db:       db,
		embedder: embedder,
	}
}

// EnsureCollection verifies the pgvector extension and document_chunks table exist.
func (v *VectorStore) EnsureCollection(ctx context.Context) error {
	_, err := v.db.ExecContext(ctx, `
		CREATE EXTENSION IF NOT EXISTS vector;
		CREATE TABLE IF NOT EXISTS document_chunks (
			id            TEXT PRIMARY KEY,
			document_id   TEXT NOT NULL,
			document_name TEXT NOT NULL,
			text          TEXT NOT NULL,
			page_number   INTEGER NOT NULL DEFAULT 0,
			metadata      JSONB NOT NULL DEFAULT '{}'::jsonb,
			embedding     vector(1024) NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_document_chunks_doc_id ON document_chunks(document_id);
		CREATE INDEX IF NOT EXISTS idx_document_chunks_embedding ON document_chunks USING hnsw (embedding vector_cosine_ops);
	`)
	if err != nil {
		return fmt.Errorf("pgvector: ensure collection: %w", err)
	}
	return nil
}

// UpsertChunks embeds each chunk and upserts it into PostgreSQL inside a transaction.
func (v *VectorStore) UpsertChunks(ctx context.Context, chunks []domain.Chunk) error {
	if len(chunks) == 0 {
		return nil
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

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO document_chunks (id, document_id, document_name, text, page_number, metadata, embedding)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (id) DO UPDATE SET
			document_id   = EXCLUDED.document_id,
			document_name = EXCLUDED.document_name,
			text          = EXCLUDED.text,
			page_number   = EXCLUDED.page_number,
			metadata      = EXCLUDED.metadata,
			embedding     = EXCLUDED.embedding
	`)
	if err != nil {
		return fmt.Errorf("pgvector: prepare upsert: %w", err)
	}
	defer stmt.Close()

	for _, chunk := range chunks {
		vec, embedErr := v.embedder.Embed(ctx, chunk.Text)
		if embedErr != nil {
			err = fmt.Errorf("pgvector: embed chunk %s: %w", chunk.ID, embedErr)
			return err
		}

		metaMap := chunk.Metadata
		if metaMap == nil {
			metaMap = map[string]string{}
		}
		metaBytes, marshalErr := json.Marshal(metaMap)
		if marshalErr != nil {
			err = fmt.Errorf("pgvector: marshal metadata %s: %w", chunk.ID, marshalErr)
			return err
		}

		if _, execErr := stmt.ExecContext(
			ctx,
			chunk.ID,
			chunk.DocumentID,
			chunk.DocumentName,
			chunk.Text,
			chunk.PageNumber,
			string(metaBytes),
			pgvector.NewVector(vec),
		); execErr != nil {
			err = fmt.Errorf("pgvector: upsert chunk %s: %w", chunk.ID, execErr)
			return err
		}
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("pgvector: commit: %w", err)
	}
	return nil
}

// HybridSearch combines dense cosine similarity via pgvector (<=>) with a
// lightweight lexical regex match so section headers and academic terminology
// (e.g. "перелік компонент ОПП" / "навчальні дисципліни") are reliably surfaced.
func (v *VectorStore) HybridSearch(ctx context.Context, query string, topK int) ([]domain.SearchResult, error) {
	if topK <= 0 {
		topK = 5
	}

	vec, err := v.embedder.Embed(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("pgvector: embed query: %w", err)
	}

	vecLit := pgvector.NewVector(vec)
	lexRegex := buildLexicalRegex(query)

	byID := make(map[string]domain.SearchResult)
	scanRows := func(rows *sql.Rows, bonus float64) error {
		defer rows.Close()
		for rows.Next() {
			var chunk domain.Chunk
			var metaRaw []byte
			var score float64
			if err := rows.Scan(
				&chunk.ID,
				&chunk.DocumentID,
				&chunk.DocumentName,
				&chunk.Text,
				&chunk.PageNumber,
				&metaRaw,
				&score,
			); err != nil {
				return fmt.Errorf("pgvector: scan result: %w", err)
			}
			if len(metaRaw) > 0 {
				_ = json.Unmarshal(metaRaw, &chunk.Metadata)
			}
			boosted := score + bonus
			if boosted > 1.0 {
				boosted = 1.0
			}
			if prev, exists := byID[chunk.ID]; !exists || float32(boosted) > prev.Score {
				byID[chunk.ID] = domain.SearchResult{
					Chunk: chunk,
					Score: float32(boosted),
				}
			}
		}
		return rows.Err()
	}

	rows, err := v.db.QueryContext(ctx, `
		SELECT id, document_id, document_name, text, page_number, metadata,
		       1 - (embedding <=> $1) AS score
		FROM document_chunks
		ORDER BY embedding <=> $1
		LIMIT $2
	`, vecLit, topK)
	if err != nil {
		return nil, fmt.Errorf("pgvector: search: %w", err)
	}
	if err := scanRows(rows, 0); err != nil {
		return nil, err
	}

	if lexRegex != "" {
		lexRows, lexErr := v.db.QueryContext(ctx, `
			SELECT id, document_id, document_name, text, page_number, metadata,
			       1 - (embedding <=> $1) AS score
			FROM document_chunks
			WHERE text ~* $2
			ORDER BY embedding <=> $1
			LIMIT $3
		`, vecLit, lexRegex, topK)
		if lexErr == nil {
			if err := scanRows(lexRows, 0.06); err != nil {
				return nil, err
			}
		}
	}

	results := make([]domain.SearchResult, 0, len(byID))
	for _, item := range byID {
		results = append(results, item)
	}
	sort.Slice(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})
	if len(results) > topK {
		results = results[:topK]
	}
	return results, nil
}

func buildLexicalRegex(query string) string {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	seen := make(map[string]bool)
	var terms []string
	add := func(t string) {
		if t != "" && !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	for _, w := range words {
		runes := []rune(w)
		if len(runes) < 4 {
			continue
		}
		stem := string(runes)
		if len(runes) > 6 {
			stem = string(runes[:len(runes)-2])
		}
		add(stem)
		if strings.HasPrefix(w, "предмет") || strings.HasPrefix(w, "дисциплін") || strings.HasPrefix(w, "курс") || strings.HasPrefix(w, "вивча") {
			add("компонент")
			add("дисциплін")
			add("перелік")
		}
		if strings.HasPrefix(w, "спеціальн") || strings.HasPrefix(w, "програм") {
			add("спеціальн")
			add("освітн")
		}
	}
	if len(terms) == 0 {
		return ""
	}
	if len(terms) > 10 {
		terms = terms[:10]
	}
	return strings.Join(terms, "|")
}

// DeleteByDocumentID removes all chunks belonging to the given document ID.
func (v *VectorStore) DeleteByDocumentID(ctx context.Context, documentID string) error {
	_, err := v.db.ExecContext(ctx, `DELETE FROM document_chunks WHERE document_id = $1`, documentID)
	return err
}

// RenameDocumentPayload updates document_name for all chunks of the given document ID.
func (v *VectorStore) RenameDocumentPayload(ctx context.Context, documentID string, newName string) error {
	_, err := v.db.ExecContext(ctx, `UPDATE document_chunks SET document_name = $1 WHERE document_id = $2`, newName, documentID)
	return err
}

// Ping checks PostgreSQL connectivity.
func (v *VectorStore) Ping(ctx context.Context) error {
	return v.db.PingContext(ctx)
}

