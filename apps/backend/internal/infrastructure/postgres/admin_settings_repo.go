package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// AdminSettingsRepo provides key-value storage via the "admin_settings" table
// for JTI revocation and persistent admin state.
type AdminSettingsRepo struct {
	db *sql.DB
}

// NewAdminSettingsRepo creates an AdminSettingsRepo backed by PostgreSQL.
func NewAdminSettingsRepo(db *sql.DB) *AdminSettingsRepo {
	return &AdminSettingsRepo{db: db}
}

// Get retrieves a value from admin_settings by key. Returns "" when absent.
func (r *AdminSettingsRepo) Get(ctx context.Context, key string) (string, error) {
	var value string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM admin_settings WHERE key = $1`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return value, nil
}

// Set inserts or updates a key-value pair in admin_settings.
func (r *AdminSettingsRepo) Set(ctx context.Context, key, value string) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO admin_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`,
		key, value,
	)
	return err
}

// RevokeJTI marks a specific JWT token ID as revoked until exp.
func (r *AdminSettingsRepo) RevokeJTI(ctx context.Context, jti string, exp int64) error {
	return r.Set(ctx, "revoked_jti_"+jti, fmt.Sprintf("%d", exp))
}

// IsJTIRevoked returns true if the given JTI has been explicitly revoked.
func (r *AdminSettingsRepo) IsJTIRevoked(ctx context.Context, jti string) (bool, error) {
	if jti == "" {
		return false, nil
	}
	val, err := r.Get(ctx, "revoked_jti_"+jti)
	if err != nil {
		return false, err
	}
	return val != "", nil
}

// CleanupExpiredJTIs removes expired revoked JTI entries.
func (r *AdminSettingsRepo) CleanupExpiredJTIs(ctx context.Context) error {
	now := time.Now().Unix()
	_, err := r.db.ExecContext(ctx,
		`DELETE FROM admin_settings WHERE key LIKE 'revoked_jti_%' AND CAST(value AS BIGINT) < $1`,
		now,
	)
	return err
}

