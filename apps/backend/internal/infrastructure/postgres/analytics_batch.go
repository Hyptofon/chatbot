package postgres

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"university-chatbot/backend/internal/domain"
)

const (
	analyticsBufferSize    = 200
	analyticsBatchSize     = 50
	analyticsFlushInterval = 500 * time.Millisecond
)

// BatchAnalyticsWriter wraps AnalyticsRepo with an asynchronous buffered
// write channel, flushing up to 50 records every 500ms in a transaction.
type BatchAnalyticsWriter struct {
	repo *AnalyticsRepo
	ch   chan domain.QueryRecord
	db   *sql.DB
}

// NewBatchAnalyticsWriter creates a writer and starts the background flush loop.
func NewBatchAnalyticsWriter(ctx context.Context, repo *AnalyticsRepo, db *sql.DB) *BatchAnalyticsWriter {
	w := &BatchAnalyticsWriter{
		repo: repo,
		ch:   make(chan domain.QueryRecord, analyticsBufferSize),
		db:   db,
	}
	go w.flushLoop(ctx)
	return w
}

// Record enqueues an analytics event non-blockingly.
func (w *BatchAnalyticsWriter) Record(_ context.Context, rec domain.QueryRecord) error {
	select {
	case w.ch <- rec:
	default:
		slog.Warn("analytics batch channel full — dropping record", "query_hash", rec.QueryHash)
	}
	return nil
}

func (w *BatchAnalyticsWriter) UpdateFeedback(ctx context.Context, queryHash string, fb domain.Feedback) error {
	return w.repo.UpdateFeedback(ctx, queryHash, fb)
}

func (w *BatchAnalyticsWriter) Summary(ctx context.Context, days int) (*domain.AnalyticsSummary, error) {
	return w.repo.Summary(ctx, days)
}

func (w *BatchAnalyticsWriter) TopQueries(ctx context.Context, days, limit int) ([]domain.TopQuery, error) {
	return w.repo.TopQueries(ctx, days, limit)
}

func (w *BatchAnalyticsWriter) DailyStats(ctx context.Context, days int) ([]domain.DailyStat, error) {
	return w.repo.DailyStats(ctx, days)
}

func (w *BatchAnalyticsWriter) FeedbackStats(ctx context.Context, days int) (*domain.FeedbackStat, error) {
	return w.repo.FeedbackStats(ctx, days)
}

func (w *BatchAnalyticsWriter) RecentQueries(ctx context.Context, days, limit int) ([]domain.QueryRow, error) {
	return w.repo.RecentQueries(ctx, days, limit)
}

func (w *BatchAnalyticsWriter) flushLoop(ctx context.Context) {
	ticker := time.NewTicker(analyticsFlushInterval)
	defer ticker.Stop()

	buf := make([]domain.QueryRecord, 0, analyticsBatchSize)

	flush := func() {
		if len(buf) == 0 {
			return
		}
		if err := w.writeBatch(buf); err != nil {
			slog.Error("analytics batch write failed", "count", len(buf), "error", err)
		}
		buf = buf[:0]
	}

	for {
		select {
		case rec := <-w.ch:
			buf = append(buf, rec)
			if len(buf) >= analyticsBatchSize {
				flush()
			}

		case <-ticker.C:
			flush()

		case <-ctx.Done():
		drain:
			for {
				select {
				case rec := <-w.ch:
					buf = append(buf, rec)
				default:
					break drain
				}
			}
			flush()
			slog.Info("analytics batch writer stopped", "flushed_on_shutdown", len(buf))
			return
		}
	}
}

func (w *BatchAnalyticsWriter) writeBatch(records []domain.QueryRecord) error {
	if len(records) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO queries (query_hash, query_text, language, response_ms, sources_cnt, feedback, is_blocked)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, rec := range records {
		lang := string(rec.Language)
		if lang == "" {
			lang = string(domain.LangUk)
		}
		if _, err = stmt.ExecContext(ctx, rec.QueryHash, rec.QueryText, lang,
			rec.ResponseMs, rec.SourcesCnt, int(rec.Feedback), rec.IsBlocked); err != nil {
			return err
		}
	}

	return tx.Commit()
}

