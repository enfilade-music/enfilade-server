package port

import (
	"context"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

// PasswordHasher hashes and verifies user passwords using a memory-hard KDF.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, encodedHash string) (bool, error)
}

// AuthStore persists users, devices, and revocable auth sessions.
type AuthStore interface {
	CountUsers(ctx context.Context) (int, error)
	CreateUser(ctx context.Context, user domain.User) error
	GetUserByUsername(ctx context.Context, username string) (domain.User, error)
	GetUserByID(ctx context.Context, id string) (domain.User, error)

	CreateDevice(ctx context.Context, dev domain.Device) error
	ListDevicesByUser(ctx context.Context, userID string) ([]domain.Device, error)
	RevokeDevice(ctx context.Context, userID, deviceID string, now time.Time) error
	TouchDevice(ctx context.Context, deviceID string, now time.Time) error

	CreateSession(ctx context.Context, s domain.AuthSession) error
	GetSessionByAccessHash(ctx context.Context, hash string) (domain.AuthSession, error)
	GetSessionByRefreshHash(ctx context.Context, hash string) (domain.AuthSession, error)
	RotateSession(ctx context.Context, sessionID, newAccessHash string, accessExp time.Time, newRefreshHash string, refreshExp time.Time) error
	RevokeSession(ctx context.Context, sessionID string, now time.Time) error
}
