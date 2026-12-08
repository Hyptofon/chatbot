package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"university-chatbot/backend/internal/domain"
)

// PromptRepo implements domain.PromptRepo using PostgreSQL.
type PromptRepo struct {
	db *sql.DB
}

// NewPromptRepo creates a new PromptRepo.
func NewPromptRepo(db *sql.DB) *PromptRepo {
	return &PromptRepo{db: db}
}

// ActiveVariants returns all active prompt variants for the given language.
func (r *PromptRepo) ActiveVariants(ctx context.Context, lang domain.Language) ([]domain.PromptVariant, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, name, language, prompt_text, is_active, usage_count,
		        CASE WHEN score_count > 0 THEN total_score / score_count ELSE 0 END AS avg_score
		 FROM prompt_variants WHERE is_active = TRUE AND language = $1`, string(lang))
	if err != nil {
		return nil, fmt.Errorf("prompt active variants: %w", err)
	}
	defer rows.Close()

	return scanVariants(rows)
}

// IncrementUsage increments usage_count for the variant.
func (r *PromptRepo) IncrementUsage(ctx context.Context, variantID int64) error {
	_, err := r.db.ExecContext(ctx,
		"UPDATE prompt_variants SET usage_count = usage_count + 1 WHERE id = $1", variantID)
	return err
}

// RecordScore accumulates score and count for rolling average calculation.
func (r *PromptRepo) RecordScore(ctx context.Context, variantID int64, score float64) error {
	_, err := r.db.ExecContext(ctx,
		"UPDATE prompt_variants SET total_score = total_score + $1, score_count = score_count + 1 WHERE id = $2",
		score, variantID)
	return err
}

// List returns all variants ordered by ID ASC.
func (r *PromptRepo) List(ctx context.Context) ([]domain.PromptVariant, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, name, language, prompt_text, is_active, usage_count,
		        CASE WHEN score_count > 0 THEN total_score / score_count ELSE 0 END AS avg_score
		 FROM prompt_variants ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("prompt list: %w", err)
	}
	defer rows.Close()

	return scanVariants(rows)
}

// Create inserts a new prompt variant and sets its ID via RETURNING id.
func (r *PromptRepo) Create(ctx context.Context, variant *domain.PromptVariant) error {
	err := r.db.QueryRowContext(ctx,
		`INSERT INTO prompt_variants (name, language, prompt_text, is_active) VALUES ($1, $2, $3, $4) RETURNING id`,
		variant.Name, string(variant.Language), variant.PromptText, variant.IsActive,
	).Scan(&variant.ID)
	if err != nil {
		return fmt.Errorf("prompt create: %w", err)
	}
	return nil
}

// SetActive toggles the is_active flag for a variant.
func (r *PromptRepo) SetActive(ctx context.Context, id int64, active bool) error {
	_, err := r.db.ExecContext(ctx,
		"UPDATE prompt_variants SET is_active = $1 WHERE id = $2", active, id)
	return err
}

// Update replaces prompt_text for an existing variant.
func (r *PromptRepo) Update(ctx context.Context, id int64, text string) error {
	_, err := r.db.ExecContext(ctx, "UPDATE prompt_variants SET prompt_text = $1 WHERE id = $2", text, id)
	return err
}

// Delete permanently removes a prompt variant by ID.
func (r *PromptRepo) Delete(ctx context.Context, id int64) error {
	_, err := r.db.ExecContext(ctx, "DELETE FROM prompt_variants WHERE id = $1", id)
	return err
}

func scanVariants(rows *sql.Rows) ([]domain.PromptVariant, error) {
	var variants []domain.PromptVariant
	for rows.Next() {
		var v domain.PromptVariant
		var lang string
		if err := rows.Scan(&v.ID, &v.Name, &lang, &v.PromptText, &v.IsActive, &v.UsageCount, &v.AvgScore); err != nil {
			return nil, fmt.Errorf("prompt scan: %w", err)
		}
		v.Language = domain.Language(lang)
		variants = append(variants, v)
	}
	return variants, rows.Err()
}

