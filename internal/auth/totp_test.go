package auth

import (
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1 secret "12345678901234567890".
func TestTOTPVectors(t *testing.T) {
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	for ts, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037"} {
		if got := TOTPCode(secret, time.Unix(ts, 0)); got != want {
			t.Errorf("t=%d got %s want %s", ts, got, want)
		}
	}
}

func TestVerifyTOTP(t *testing.T) {
	s := NewTOTPSecret()
	if len(s) != 32 {
		t.Fatal(len(s))
	}
	now := time.Unix(1_800_000_000, 0)
	code := TOTPCode(s, now)
	step, ok := VerifyTOTP(s, code, now, 0)
	if !ok {
		t.Fatal("current code refused")
	}
	if _, ok := VerifyTOTP(s, code, now, step); ok {
		t.Fatal("code accepted twice")
	}
	if _, ok := VerifyTOTP(s, TOTPCode(s, now.Add(-30*time.Second)), now, 0); !ok {
		t.Fatal("previous step refused")
	}
	if _, ok := VerifyTOTP(s, TOTPCode(s, now.Add(-90*time.Second)), now, 0); ok {
		t.Fatal("old code accepted")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", code + "0"} {
		if _, ok := VerifyTOTP(s, bad, now, 0); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, ok := VerifyTOTP(s, code[:3]+" "+code[3:], now, 0); !ok {
		t.Fatal("code with a space refused")
	}
	if u := TOTPURI(s, "sam smith", "SipDeck"); !strings.HasPrefix(u, "otpauth://totp/SipDeck:sam%20smith?secret="+s+"&issuer=SipDeck") {
		t.Fatal(u)
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, hashes := NewRecoveryCodes(10)
	if len(codes) != 10 || len(codes[0]) != 9 || codes[0][4] != '-' {
		t.Fatal(codes)
	}
	left, ok := UseRecovery(hashes, " "+strings.ToUpper(codes[3])+" ")
	if !ok || len(left) != 9 {
		t.Fatal("recovery code refused")
	}
	if _, ok := UseRecovery(left, codes[3]); ok {
		t.Fatal("recovery code used twice")
	}
	if _, ok := UseRecovery(left, strings.ReplaceAll(codes[4], "-", "")); !ok {
		t.Fatal("code without dash refused")
	}
}
