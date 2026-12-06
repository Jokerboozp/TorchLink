package idgen

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
)

var errInvalidUUID = errors.New("invalid UUID")

// NewString returns a random RFC 4122 version 4 UUID string.
func NewString() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}

// Parse validates standard 36-byte hyphenated or 32-byte hex UUID strings.
func Parse(s string) error {
	switch len(s) {
	case 36:
		if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
			return errInvalidUUID
		}
		for i := 0; i < 36; i++ {
			if i == 8 || i == 13 || i == 18 || i == 23 {
				continue
			}
			if !isHex(s[i]) {
				return errInvalidUUID
			}
		}
		return nil
	case 32:
		for i := 0; i < 32; i++ {
			if !isHex(s[i]) {
				return errInvalidUUID
			}
		}
		return nil
	default:
		return errInvalidUUID
	}
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
