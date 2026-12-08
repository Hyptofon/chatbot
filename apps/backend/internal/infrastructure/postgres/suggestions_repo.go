package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"university-chatbot/backend/internal/domain"
)

// SuggestionsRepo implements domain.SuggestionsRepo using PostgreSQL.
type SuggestionsRepo struct {
	db *sql.DB
}

// NewSuggestionsRepo creates a new SuggestionsRepo.
func NewSuggestionsRepo(db *sql.DB) *SuggestionsRepo {
	return &SuggestionsRepo{db: db}
}

// List returns up to `limit` suggested questions for the given language.
func (r *SuggestionsRepo) List(ctx context.Context, lang domain.Language, limit int) ([]domain.SuggestedQuestion, error) {
	if limit <= 0 {
		limit = 5
	}

	rows, err := r.db.QueryContext(ctx,
		`SELECT id, question, language, is_auto, priority
		 FROM suggested_questions
		 WHERE language = $1
		 ORDER BY priority ASC
		 LIMIT $2`, string(lang), limit)
	if err != nil {
		return nil, fmt.Errorf("suggestions list: %w", err)
	}
	defer rows.Close()

	var questions []domain.SuggestedQuestion
	for rows.Next() {
		var q domain.SuggestedQuestion
		var langStr string
		if err := rows.Scan(&q.ID, &q.Question, &langStr, &q.IsAuto, &q.Priority); err != nil {
			return nil, fmt.Errorf("suggestions scan: %w", err)
		}
		q.Language = domain.Language(langStr)
		questions = append(questions, q)
	}
	return questions, rows.Err()
}

// Upsert inserts a new question (when q.ID == 0) or updates an existing one.
func (r *SuggestionsRepo) Upsert(ctx context.Context, q *domain.SuggestedQuestion) error {
	if q.ID > 0 {
		_, err := r.db.ExecContext(ctx,
			`UPDATE suggested_questions SET question = $1, language = $2, is_auto = $3, priority = $4 WHERE id = $5`,
			q.Question, string(q.Language), q.IsAuto, q.Priority, q.ID)
		return err
	}

	err := r.db.QueryRowContext(ctx,
		`INSERT INTO suggested_questions (question, language, is_auto, priority) VALUES ($1, $2, $3, $4) RETURNING id`,
		q.Question, string(q.Language), q.IsAuto, q.Priority,
	).Scan(&q.ID)
	if err != nil {
		return fmt.Errorf("suggestions upsert: %w", err)
	}
	return nil
}

// DeleteAuto removes all auto-generated suggestions for the given language.
func (r *SuggestionsRepo) DeleteAuto(ctx context.Context, lang domain.Language) error {
	_, err := r.db.ExecContext(ctx,
		"DELETE FROM suggested_questions WHERE is_auto = TRUE AND language = $1", string(lang))
	return err
}

