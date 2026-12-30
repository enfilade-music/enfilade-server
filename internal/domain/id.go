package domain

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"time"
)

// NewID generates a random UUIDv7 string (RFC 9562), suitable for time-ordered
// opaque primary keys that never depend on filesystem paths or object keys.
func NewID() (string, error) {
	var b [16]byte
	ms := uint64(time.Now().UnixMilli())
	// 48-bit Unix epoch timestamp in milliseconds (big-endian).
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)

	if _, err := rand.Read(b[6:]); err != nil {
		return "", fmt.Errorf("generate random id bytes: %w", err)
	}

	// Set version 7 (0b0111) in the high nibble of byte 6.
	b[6] = (b[6] & 0x0f) | 0x70
	// Set RFC 4122/9562 variant (0b10) in the top two bits of byte 8.
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		binary.BigEndian.Uint32(b[0:4]),
		binary.BigEndian.Uint16(b[4:6]),
		binary.BigEndian.Uint16(b[6:8]),
		binary.BigEndian.Uint16(b[8:10]),
		b[10:16],
	), nil
}
