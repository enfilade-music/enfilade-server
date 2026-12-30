package domain

import "time"

// User represents an account identity.
type User struct {
	ID           string
	Username     string
	DisplayName  string
	PasswordHash string
	Role         string // "admin" | "member"
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Device represents a registered client device belonging to a user.
type Device struct {
	ID            string     `json:"id"`
	UserID        string     `json:"user_id"`
	Name          string     `json:"name"`
	Platform      string     `json:"platform"`
	ClientName    string     `json:"client_name"`
	ClientVersion string     `json:"client_version,omitempty"`
	LastSeenAt    time.Time  `json:"last_seen_at"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
}

// AuthSession stores hashed short-lived access and rotating refresh tokens.
type AuthSession struct {
	ID               string
	UserID           string
	DeviceID         string
	AccessTokenHash  string
	AccessExpiresAt  time.Time
	RefreshTokenHash string
	RefreshExpiresAt time.Time
	CreatedAt        time.Time
	RevokedAt        *time.Time
}

// AuthIdentity is attached to authenticated HTTP request contexts.
type AuthIdentity struct {
	UserID    string
	Username  string
	Role      string
	DeviceID  string
	SessionID string
}
