// Package postgres provides PostgreSQL + pgvector implementations of all domain
// repository and vector store interfaces plus the versioned migration system.
package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// InitDB opens a PostgreSQL connection pool for the given DSN, verifies
// connectivity, and runs all pending schema migrations.
func InitDB(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres open: %w", err)
	}

	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("postgres ping: %w", err)
	}

	if err := RunMigrations(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("postgres migrate: %w", err)
	}

	return db, nil
}

type migration struct {
	Version     int
	Description string
	SQL         string
}

var migrations = []migration{
	{
		Version:     1,
		Description: "pgvector extension and core chatbot tables",
		SQL: `
		CREATE EXTENSION IF NOT EXISTS vector;

		CREATE TABLE IF NOT EXISTS upload_jobs (
			id           TEXT PRIMARY KEY,
			filename     TEXT NOT NULL,
			status       TEXT NOT NULL,
			error        TEXT,
			progress     INTEGER NOT NULL DEFAULT 0,
			current_step TEXT NOT NULL DEFAULT '',
			chunks_count INTEGER NOT NULL DEFAULT 0,
			created_at   TIMESTAMPTZ NOT NULL,
			updated_at   TIMESTAMPTZ NOT NULL
		);

		CREATE TABLE IF NOT EXISTS documents (
			id          TEXT PRIMARY KEY,
			filename    TEXT NOT NULL,
			doc_type    TEXT NOT NULL DEFAULT 'general',
			language    TEXT CHECK (language IN ('uk', 'en')) DEFAULT 'uk',
			chunk_count INTEGER NOT NULL DEFAULT 0,
			summary     TEXT NOT NULL DEFAULT '',
			uploaded_by TEXT NOT NULL DEFAULT 'system',
			uploaded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_documents_uploaded_at ON documents(uploaded_at);

		CREATE TABLE IF NOT EXISTS audit_log (
			id          BIGSERIAL PRIMARY KEY,
			admin_email TEXT NOT NULL,
			action      TEXT NOT NULL,
			target      TEXT NOT NULL DEFAULT '',
			details     TEXT NOT NULL DEFAULT '',
			ip          TEXT NOT NULL DEFAULT '',
			created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_log(created_at);
		CREATE INDEX IF NOT EXISTS idx_audit_admin ON audit_log(admin_email);

		CREATE TABLE IF NOT EXISTS prompt_variants (
			id          BIGSERIAL PRIMARY KEY,
			name        TEXT NOT NULL UNIQUE,
			language    TEXT CHECK (language IN ('uk', 'en')) DEFAULT 'uk',
			prompt_text TEXT NOT NULL,
			is_active   BOOLEAN NOT NULL DEFAULT TRUE,
			usage_count BIGINT NOT NULL DEFAULT 0,
			total_score DOUBLE PRECISION NOT NULL DEFAULT 0,
			score_count BIGINT NOT NULL DEFAULT 0,
			created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);

		CREATE TABLE IF NOT EXISTS suggested_questions (
			id         BIGSERIAL PRIMARY KEY,
			question   TEXT NOT NULL,
			language   TEXT CHECK (language IN ('uk', 'en')) DEFAULT 'uk',
			is_auto    BOOLEAN NOT NULL DEFAULT FALSE,
			priority   INTEGER NOT NULL DEFAULT 100,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_suggestions_lang ON suggested_questions(language, priority);

		CREATE TABLE IF NOT EXISTS queries (
			id          BIGSERIAL PRIMARY KEY,
			query_hash  TEXT NOT NULL,
			query_text  TEXT NOT NULL DEFAULT '',
			language    TEXT CHECK (language IN ('uk', 'en')) DEFAULT 'uk',
			response_ms BIGINT NOT NULL DEFAULT 0,
			sources_cnt INTEGER NOT NULL DEFAULT 0,
			feedback    INTEGER NOT NULL DEFAULT 0,
			is_blocked  BOOLEAN NOT NULL DEFAULT FALSE,
			created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE INDEX IF NOT EXISTS idx_queries_created_at ON queries(created_at);
		CREATE INDEX IF NOT EXISTS idx_queries_hash ON queries(query_hash);
		CREATE INDEX IF NOT EXISTS idx_queries_feedback ON queries(feedback);

		CREATE TABLE IF NOT EXISTS admin_settings (
			key        TEXT PRIMARY KEY,
			value      TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);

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
		`,
	},
}

// RunMigrations applies any unapplied PostgreSQL migrations inside transactions.
func RunMigrations(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (
		version     INTEGER PRIMARY KEY,
		description TEXT NOT NULL,
		applied_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`)
	if err != nil {
		return fmt.Errorf("create schema_version table: %w", err)
	}

	for _, m := range migrations {
		var count int
		err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_version WHERE version = $1`, m.Version).Scan(&count)
		if err != nil {
			return fmt.Errorf("check migration v%d: %w", m.Version, err)
		}
		if count > 0 {
			continue
		}

		slog.Info("Applying migration", "version", m.Version, "description", m.Description)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin tx for migration v%d: %w", m.Version, err)
		}

		if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration v%d (%s): %w", m.Version, m.Description, err)
		}

		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO schema_version (version, description) VALUES ($1, $2) ON CONFLICT (version) DO NOTHING`,
			m.Version, m.Description,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration v%d: %w", m.Version, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration v%d: %w", m.Version, err)
		}
	}

	return nil
}

