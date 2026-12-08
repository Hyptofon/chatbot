package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"university-chatbot/backend/internal/domain"
)

// AnalyticsRepo implements domain.AnalyticsRepo using PostgreSQL.
type AnalyticsRepo struct {
	db *sql.DB
}

// NewAnalyticsRepo creates a new AnalyticsRepo.
func NewAnalyticsRepo(db *sql.DB) (*AnalyticsRepo, error) {
	return &AnalyticsRepo{db: db}, nil
}

// Record inserts a single analytics event into the queries table.
func (r *AnalyticsRepo) Record(ctx context.Context, rec domain.QueryRecord) error {
	lang := string(rec.Language)
	if lang == "" {
		lang = string(domain.LangUk)
	}

	_, err := r.db.ExecContext(ctx,
		`INSERT INTO queries (query_hash, query_text, language, response_ms, sources_cnt, feedback, is_blocked)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		rec.QueryHash, rec.QueryText, lang, rec.ResponseMs, rec.SourcesCnt, int(rec.Feedback), rec.IsBlocked,
	)
	return err
}

// UpdateFeedback sets the feedback value for all queries matching the given hash.
func (r *AnalyticsRepo) UpdateFeedback(ctx context.Context, queryHash string, fb domain.Feedback) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE queries SET feedback = $1 WHERE query_hash = $2`,
		int(fb), queryHash,
	)
	return err
}

// Summary returns aggregate KPIs for the last `days` days.
func (r *AnalyticsRepo) Summary(ctx context.Context, days int) (*domain.AnalyticsSummary, error) {
	since := time.Now().UTC().AddDate(0, 0, -days)

	row := r.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(COUNT(*), 0),
			COALESCE(SUM(CASE WHEN is_blocked THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN feedback = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN feedback = -1 THEN 1 ELSE 0 END), 0),
			AVG(response_ms)
		FROM queries
		WHERE created_at >= $1
	`, since)

	s := &domain.AnalyticsSummary{}
	var avgMs sql.NullFloat64
	if err := row.Scan(&s.TotalQueries, &s.BlockedQueries, &s.PositiveFeedback, &s.NegativeFeedback, &avgMs); err != nil {
		return nil, fmt.Errorf("postgres: summary: %w", err)
	}
	if avgMs.Valid {
		s.AvgResponseMs = avgMs.Float64
	}
	return s, nil
}

// TopQueries returns the most frequently asked non-blocked queries.
func (r *AnalyticsRepo) TopQueries(ctx context.Context, days, limit int) ([]domain.TopQuery, error) {
	if limit <= 0 {
		limit = 20
	}
	since := time.Now().UTC().AddDate(0, 0, -days)

	rows, err := r.db.QueryContext(ctx, `
		SELECT query_hash AS display_name, COUNT(*) AS cnt, language,
		       to_char(MAX(created_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS last_seen
		FROM queries
		WHERE created_at >= $1 AND NOT is_blocked
		GROUP BY query_hash, language
		ORDER BY cnt DESC
		LIMIT $2
	`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: top queries: %w", err)
	}
	defer rows.Close()

	var results []domain.TopQuery
	for rows.Next() {
		var q domain.TopQuery
		if err := rows.Scan(&q.QueryText, &q.Count, &q.Language, &q.LastSeen); err != nil {
			return nil, fmt.Errorf("postgres: scan top query: %w", err)
		}
		results = append(results, q)
	}
	return results, rows.Err()
}

// DailyStats returns per-day aggregates ordered by date ASC.
func (r *AnalyticsRepo) DailyStats(ctx context.Context, days int) ([]domain.DailyStat, error) {
	since := time.Now().UTC().AddDate(0, 0, -days)

	rows, err := r.db.QueryContext(ctx, `
		SELECT
			to_char(DATE(created_at AT TIME ZONE 'UTC'), 'YYYY-MM-DD') AS day,
			COUNT(*) AS total,
			COALESCE(SUM(CASE WHEN is_blocked THEN 1 ELSE 0 END), 0) AS blocked,
			AVG(response_ms) AS avg_ms,
			COALESCE(SUM(CASE WHEN feedback = 1 THEN 1 ELSE 0 END), 0) AS pos,
			COALESCE(SUM(CASE WHEN feedback = -1 THEN 1 ELSE 0 END), 0) AS neg
		FROM queries
		WHERE created_at >= $1
		GROUP BY DATE(created_at AT TIME ZONE 'UTC')
		ORDER BY day ASC
	`, since)
	if err != nil {
		return nil, fmt.Errorf("postgres: daily stats: %w", err)
	}
	defer rows.Close()

	var stats []domain.DailyStat
	for rows.Next() {
		var s domain.DailyStat
		var avgMs sql.NullFloat64
		if err := rows.Scan(&s.Date, &s.TotalQueries, &s.BlockedQueries, &avgMs, &s.PositiveFeedback, &s.NegativeFeedback); err != nil {
			return nil, fmt.Errorf("postgres: scan daily stat: %w", err)
		}
		if avgMs.Valid {
			s.AvgResponseMs = avgMs.Float64
		}
		stats = append(stats, s)
	}
	return stats, rows.Err()
}

// FeedbackStats returns aggregate feedback counts and ratio.
func (r *AnalyticsRepo) FeedbackStats(ctx context.Context, days int) (*domain.FeedbackStat, error) {
	since := time.Now().UTC().AddDate(0, 0, -days)

	row := r.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN feedback != 0 THEN 1 ELSE 0 END), 0) AS total,
			COALESCE(SUM(CASE WHEN feedback = 1 THEN 1 ELSE 0 END), 0) AS pos,
			COALESCE(SUM(CASE WHEN feedback = -1 THEN 1 ELSE 0 END), 0) AS neg
		FROM queries
		WHERE created_at >= $1
	`, since)

	fs := &domain.FeedbackStat{}
	if err := row.Scan(&fs.Total, &fs.Positive, &fs.Negative); err != nil {
		return nil, fmt.Errorf("postgres: feedback stats: %w", err)
	}

	if fs.Total > 0 {
		fs.Ratio = float64(fs.Positive) / float64(fs.Total)
	}
	return fs, nil
}

// RecentQueries returns the most recent queries (newest first).
func (r *AnalyticsRepo) RecentQueries(ctx context.Context, days, limit int) ([]domain.QueryRow, error) {
	if limit <= 0 {
		limit = 50
	}
	since := time.Now().UTC().AddDate(0, 0, -days)

	rows, err := r.db.QueryContext(ctx, `
		SELECT
			query_hash,
			COALESCE(NULLIF(query_text, ''), '[Текст не збережено]') AS query_text,
			language,
			response_ms,
			sources_cnt,
			feedback,
			CASE WHEN is_blocked THEN 1 ELSE 0 END AS is_blocked,
			to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS created_at
		FROM queries
		WHERE created_at >= $1
		ORDER BY created_at DESC
		LIMIT $2
	`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: recent queries: %w", err)
	}
	defer rows.Close()

	var results []domain.QueryRow
	for rows.Next() {
		var q domain.QueryRow
		if err := rows.Scan(&q.QueryHash, &q.QueryText, &q.Language, &q.ResponseMs, &q.SourcesCnt, &q.Feedback, &q.IsBlocked, &q.CreatedAt); err != nil {
			return nil, fmt.Errorf("postgres: scan query row: %w", err)
		}
		results = append(results, q)
	}
	return results, rows.Err()
}

