package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"university-chatbot/backend/internal/domain"
)

// ErrJobNotFound is returned when a job ID does not exist in upload_jobs.
var ErrJobNotFound = errors.New("job not found")

// JobRepository manages the "upload_jobs" table in PostgreSQL.
type JobRepository struct {
	db *sql.DB
}

// NewJobRepository creates a new JobRepository.
func NewJobRepository(db *sql.DB) *JobRepository {
	return &JobRepository{db: db}
}

// CreateJob inserts a new upload job.
func (r *JobRepository) CreateJob(ctx context.Context, job *domain.UploadJob) error {
	query := `INSERT INTO upload_jobs (id, filename, status, error, progress, current_step, chunks_count, created_at, updated_at)
	          VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

	now := time.Now().UTC()
	job.CreatedAt = now
	job.UpdatedAt = now

	_, err := r.db.ExecContext(ctx, query, job.ID, job.Filename, string(job.Status), job.Error,
		job.Progress, job.CurrentStep, job.ChunksCount, job.CreatedAt, job.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create job: %w", err)
	}
	return nil
}

// UpsertJob inserts or updates an upload job record.
func (r *JobRepository) UpsertJob(ctx context.Context, job *domain.UploadJob) error {
	query := `
		INSERT INTO upload_jobs (id, filename, status, error, progress, current_step, chunks_count, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO UPDATE SET
			filename     = EXCLUDED.filename,
			status       = EXCLUDED.status,
			error        = EXCLUDED.error,
			progress     = EXCLUDED.progress,
			current_step = EXCLUDED.current_step,
			chunks_count = EXCLUDED.chunks_count,
			updated_at   = EXCLUDED.updated_at
	`

	now := time.Now().UTC()
	job.CreatedAt = now
	job.UpdatedAt = now

	_, err := r.db.ExecContext(ctx, query, job.ID, job.Filename, string(job.Status), job.Error,
		job.Progress, job.CurrentStep, job.ChunksCount, job.CreatedAt, job.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert job: %w", err)
	}
	return nil
}

// UpdateJobStatus sets the job's status and optional error message.
func (r *JobRepository) UpdateJobStatus(ctx context.Context, id string, status domain.JobStatus, jobErr error) error {
	var errStr *string
	if jobErr != nil {
		s := jobErr.Error()
		errStr = &s
	}

	progress := 0
	if status == domain.JobStatusCompleted {
		progress = 100
	}

	query := `
		UPDATE upload_jobs
		SET status = $1,
		    error = $2,
		    progress = CASE WHEN $3 > 0 THEN $3 ELSE progress END,
		    updated_at = $4
		WHERE id = $5
	`
	now := time.Now().UTC()

	res, err := r.db.ExecContext(ctx, query, string(status), errStr, progress, now, id)
	if err != nil {
		return fmt.Errorf("update job: %w", err)
	}

	rows, _ := res.RowsAffected()
	if rows == 0 {
		return ErrJobNotFound
	}
	return nil
}

// UpdateProgress sets the progress percentage (0–100) and current_step description.
func (r *JobRepository) UpdateProgress(ctx context.Context, id string, progress int, step string) error {
	query := `UPDATE upload_jobs SET progress = $1, current_step = $2, updated_at = $3 WHERE id = $4`
	now := time.Now().UTC()

	res, err := r.db.ExecContext(ctx, query, progress, step, now, id)
	if err != nil {
		return fmt.Errorf("update progress: %w", err)
	}

	rows, _ := res.RowsAffected()
	if rows == 0 {
		return ErrJobNotFound
	}
	return nil
}

// UpdateChunksCount updates the chunks_count column for a job.
func (r *JobRepository) UpdateChunksCount(ctx context.Context, id string, count int) error {
	query := `UPDATE upload_jobs SET chunks_count = $1, updated_at = $2 WHERE id = $3`
	_, err := r.db.ExecContext(ctx, query, count, time.Now().UTC(), id)
	return err
}

// GetJob retrieves an upload job by ID.
func (r *JobRepository) GetJob(ctx context.Context, id string) (*domain.UploadJob, error) {
	query := `SELECT filename, status, error, progress, current_step, chunks_count, created_at, updated_at FROM upload_jobs WHERE id = $1`

	var job domain.UploadJob
	job.ID = id
	var statusStr string
	var errStr sql.NullString

	err := r.db.QueryRowContext(ctx, query, id).Scan(
		&job.Filename,
		&statusStr,
		&errStr,
		&job.Progress,
		&job.CurrentStep,
		&job.ChunksCount,
		&job.CreatedAt,
		&job.UpdatedAt,
	)

	if err == sql.ErrNoRows {
		return nil, ErrJobNotFound
	} else if err != nil {
		return nil, fmt.Errorf("get job: %w", err)
	}

	job.Status = domain.JobStatus(statusStr)
	if errStr.Valid {
		job.Error = errStr.String
	}

	return &job, nil
}

