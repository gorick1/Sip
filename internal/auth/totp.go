package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Two-step sign-in with an authenticator app (RFC 6238: SHA-1, 6 digits,
// 30-second steps), plus one-time recovery codes.

const totpStep = 30

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random 160-bit secret in base32.
func NewTOTPSecret() string {
	b := make([]byte, 20)
	rand.Read(b)
	return b32.EncodeToString(b)
}

// TOTPURI is what the QR code holds, for authenticator apps.
func TOTPURI(secret, account, issuer string) string {
	label := url.PathEscape(issuer + ":" + account)
	return "otpauth://totp/" + label + "?secret=" + secret + "&issuer=" + url.QueryEscape(issuer)
}

func totpAt(key []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000)
}

// TOTPCode returns the code for time t (tests and setup checks).
func TOTPCode(secret string, t time.Time) string {
	key, err := b32.DecodeString(strings.ToUpper(secret))
	if err != nil {
		return ""
	}
	return totpAt(key, t.Unix()/totpStep)
}

// VerifyTOTP checks code against the steps around t (±1, for clock drift).
// A step at or before lastStep is refused, so a code works only once.
// It returns the step that matched.
func VerifyTOTP(secret, code string, t time.Time, lastStep int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return 0, false
	}
	key, err := b32.DecodeString(strings.ToUpper(secret))
	if err != nil || len(key) < 10 {
		return 0, false
	}
	now := t.Unix() / totpStep
	var found int64
	ok := 0
	for d := int64(-1); d <= 1; d++ {
		s := now + d
		if subtle.ConstantTimeCompare([]byte(totpAt(key, s)), []byte(code)) == 1 && s > lastStep {
			found, ok = s, 1
		}
	}
	return found, ok == 1
}

const recoveryAlphabet = "abcdefghjkmnpqrstuvwxyz23456789" // no 0/o, 1/l/i

// NewRecoveryCodes returns n codes like "k7wq-m3rz" and their hashes.
func NewRecoveryCodes(n int) (codes, hashes []string) {
	for i := 0; i < n; i++ {
		b := make([]byte, 8)
		rand.Read(b)
		var s strings.Builder
		for j, x := range b {
			if j == 4 {
				s.WriteByte('-')
			}
			s.WriteByte(recoveryAlphabet[int(x)%len(recoveryAlphabet)])
		}
		codes = append(codes, s.String())
		hashes = append(hashes, HashRecovery(s.String()))
	}
	return
}

// HashRecovery normalises a typed recovery code and hashes it.
func HashRecovery(code string) string {
	c := strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code)))
	h := sha256.Sum256([]byte("sipdeck-recovery:" + c))
	return hex.EncodeToString(h[:])
}

// UseRecovery finds code among hashes and returns the remaining hashes.
func UseRecovery(hashes []string, code string) ([]string, bool) {
	want := HashRecovery(code)
	for i, h := range hashes {
		if ConstantEqual(h, want) {
			out := append(append([]string{}, hashes[:i]...), hashes[i+1:]...)
			return out, true
		}
	}
	return hashes, false
}
