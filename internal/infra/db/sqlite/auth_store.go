package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

func (d *DB) CountUsers(ctx context.Context) (int, error) {
	var n int
	if err := d.SQL.QueryRowContext(ctx, "SELECT COUNT(1) FROM users").Scan(&n); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return n, nil
}

func (d *DB) CreateUser(ctx context.Context, u domain.User) error {
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO users (id, username, display_name, password_hash, role, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.DisplayName, u.PasswordHash, u.Role,
		u.CreatedAt.UTC().Format(time.RFC3339Nano),
		u.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

func (d *DB) GetUserByUsername(ctx context.Context, username string) (domain.User, error) {
	return d.scanUser(d.SQL.QueryRowContext(ctx,
		`SELECT id, username, display_name, password_hash, role, created_at, updated_at
		 FROM users WHERE username = ?`, username))
}

func (d *DB) GetUserByID(ctx context.Context, id string) (domain.User, error) {
	return d.scanUser(d.SQL.QueryRowContext(ctx,
		`SELECT id, username, display_name, password_hash, role, created_at, updated_at
		 FROM users WHERE id = ?`, id))
}

func (d *DB) scanUser(row *sql.Row) (domain.User, error) {
	var u domain.User
	var created, updated string
	if err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, domain.ErrNotFound
		}
		return domain.User{}, fmt.Errorf("scan user: %w", err)
	}
	u.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	u.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return u, nil
}

func (d *DB) CreateDevice(ctx context.Context, dev domain.Device) error {
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO devices (id, user_id, name, platform, client_name, client_version, last_seen_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		dev.ID, dev.UserID, dev.Name, dev.Platform, dev.ClientName, dev.ClientVersion,
		dev.LastSeenAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("create device: %w", err)
	}
	return nil
}

func (d *DB) ListDevicesByUser(ctx context.Context, userID string) ([]domain.Device, error) {
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT id, user_id, name, platform, client_name, client_version, last_seen_at, revoked_at
		 FROM devices WHERE user_id = ? ORDER BY last_seen_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []domain.Device
	for rows.Next() {
		var dev domain.Device
		var lastSeen string
		var revoked sql.NullString
		if err := rows.Scan(&dev.ID, &dev.UserID, &dev.Name, &dev.Platform, &dev.ClientName, &dev.ClientVersion, &lastSeen, &revoked); err != nil {
			return nil, fmt.Errorf("scan device: %w", err)
		}
		dev.LastSeenAt, _ = time.Parse(time.RFC3339Nano, lastSeen)
		if revoked.Valid {
			t, _ := time.Parse(time.RFC3339Nano, revoked.String)
			dev.RevokedAt = &t
		}
		out = append(out, dev)
	}
	return out, rows.Err()
}

func (d *DB) RevokeDevice(ctx context.Context, userID, deviceID string, now time.Time) error {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx,
		`UPDATE devices SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL`,
		ts, deviceID, userID)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("revoke device: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		_ = tx.Rollback()
		return domain.ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE auth_sessions SET revoked_at = ? WHERE device_id = ? AND revoked_at IS NULL`,
		ts, deviceID); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("revoke device sessions: %w", err)
	}
	return tx.Commit()
}

func (d *DB) TouchDevice(ctx context.Context, deviceID string, now time.Time) error {
	_, err := d.SQL.ExecContext(ctx,
		`UPDATE devices SET last_seen_at = ? WHERE id = ?`,
		now.UTC().Format(time.RFC3339Nano), deviceID)
	return err
}

func (d *DB) CreateSession(ctx context.Context, s domain.AuthSession) error {
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO auth_sessions
		 (id, user_id, device_id, access_token_hash, access_expires_at, refresh_token_hash, refresh_expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.DeviceID, s.AccessTokenHash,
		s.AccessExpiresAt.UTC().Format(time.RFC3339Nano),
		s.RefreshTokenHash,
		s.RefreshExpiresAt.UTC().Format(time.RFC3339Nano),
		s.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (d *DB) GetSessionByAccessHash(ctx context.Context, hash string) (domain.AuthSession, error) {
	return d.scanSession(d.SQL.QueryRowContext(ctx,
		`SELECT id, user_id, device_id, access_token_hash, access_expires_at, refresh_token_hash, refresh_expires_at, created_at, revoked_at
		 FROM auth_sessions WHERE access_token_hash = ?`, hash))
}

func (d *DB) GetSessionByRefreshHash(ctx context.Context, hash string) (domain.AuthSession, error) {
	return d.scanSession(d.SQL.QueryRowContext(ctx,
		`SELECT id, user_id, device_id, access_token_hash, access_expires_at, refresh_token_hash, refresh_expires_at, created_at, revoked_at
		 FROM auth_sessions WHERE refresh_token_hash = ?`, hash))
}

func (d *DB) scanSession(row *sql.Row) (domain.AuthSession, error) {
	var s domain.AuthSession
	var accessExp, refreshExp, created string
	var revoked sql.NullString
	if err := row.Scan(&s.ID, &s.UserID, &s.DeviceID, &s.AccessTokenHash, &accessExp, &s.RefreshTokenHash, &refreshExp, &created, &revoked); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.AuthSession{}, domain.ErrNotFound
		}
		return domain.AuthSession{}, fmt.Errorf("scan session: %w", err)
	}
	s.AccessExpiresAt, _ = time.Parse(time.RFC3339Nano, accessExp)
	s.RefreshExpiresAt, _ = time.Parse(time.RFC3339Nano, refreshExp)
	s.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if revoked.Valid {
		t, _ := time.Parse(time.RFC3339Nano, revoked.String)
		s.RevokedAt = &t
	}
	return s, nil
}

func (d *DB) RotateSession(ctx context.Context, sessionID, newAccessHash string, accessExp time.Time, newRefreshHash string, refreshExp time.Time) error {
	res, err := d.SQL.ExecContext(ctx,
		`UPDATE auth_sessions
		 SET access_token_hash = ?, access_expires_at = ?, refresh_token_hash = ?, refresh_expires_at = ?
		 WHERE id = ? AND revoked_at IS NULL`,
		newAccessHash, accessExp.UTC().Format(time.RFC3339Nano),
		newRefreshHash, refreshExp.UTC().Format(time.RFC3339Nano),
		sessionID,
	)
	if err != nil {
		return fmt.Errorf("rotate session: %w", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return domain.ErrUnauthorized
	}
	return nil
}

func (d *DB) RevokeSession(ctx context.Context, sessionID string, now time.Time) error {
	_, err := d.SQL.ExecContext(ctx,
		`UPDATE auth_sessions SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		now.UTC().Format(time.RFC3339Nano), sessionID)
	return err
}
