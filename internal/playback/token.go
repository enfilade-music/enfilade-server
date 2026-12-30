package playback

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// StreamTokenSigner issues and validates short-lived, single-track signed tokens
// for browser <audio src="..."> elements that cannot set Authorization headers.
type StreamTokenSigner struct {
	secret []byte
}

type streamTokenPayload struct {
	UserID   string `json:"u"`
	DeviceID string `json:"d,omitempty"`
	TrackID  string `json:"t"`
	Exp      int64  `json:"e"`
}

// NewStreamTokenSigner creates a signer with secret (or a random ephemeral 32-byte key if empty).
func NewStreamTokenSigner(secret []byte) (*StreamTokenSigner, error) {
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
	}
	return &StreamTokenSigner{secret: append([]byte(nil), secret...)}, nil
}

// Issue creates a signed token scoped to a single track and TTL.
func (s *StreamTokenSigner) Issue(userID, deviceID, trackID string, ttl time.Duration, now time.Time) (string, time.Time, error) {
	exp := now.UTC().Add(ttl)
	payloadBytes, err := json.Marshal(streamTokenPayload{
		UserID:   userID,
		DeviceID: deviceID,
		TrackID:  trackID,
		Exp:      exp.Unix(),
	})
	if err != nil {
		return "", time.Time{}, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := s.sign(encoded)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(sig), exp, nil
}

// Verify checks signature, expiration, and trackID scope. Returns (userID, deviceID, error).
func (s *StreamTokenSigner) Verify(token, expectedTrackID string, now time.Time) (string, string, error) {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return "", "", errors.New("malformed stream token")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", errors.New("invalid stream token signature")
	}
	wantSig := s.sign(parts[0])
	if !hmac.Equal(sig, wantSig) {
		return "", "", errors.New("stream token signature mismatch")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", errors.New("invalid stream token payload")
	}
	var p streamTokenPayload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		return "", "", errors.New("invalid stream token json")
	}
	if p.TrackID != expectedTrackID {
		return "", "", errors.New("stream token track mismatch")
	}
	if now.UTC().Unix() > p.Exp {
		return "", "", errors.New("stream token expired")
	}
	return p.UserID, p.DeviceID, nil
}

func (s *StreamTokenSigner) sign(encoded string) []byte {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(encoded))
	return mac.Sum(nil)
}
