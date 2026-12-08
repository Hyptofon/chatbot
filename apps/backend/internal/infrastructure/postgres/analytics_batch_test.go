package postgres

import (
	"context"
	"testing"

	"university-chatbot/backend/internal/domain"
)

func TestBatchAnalyticsWriter_RecordNonBlocking(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Fill channel manually without starting flushLoop to test non-blocking behavior
	w := &BatchAnalyticsWriter{
		ch: make(chan domain.QueryRecord, 2),
	}

	if err := w.Record(ctx, domain.QueryRecord{QueryHash: "h1"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := w.Record(ctx, domain.QueryRecord{QueryHash: "h2"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Third record exceeds buffer; must drop cleanly without blocking or returning error
	if err := w.Record(ctx, domain.QueryRecord{QueryHash: "h3"}); err != nil {
		t.Fatalf("unexpected error on full channel: %v", err)
	}
}

