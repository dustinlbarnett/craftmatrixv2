package identity

import (
	"testing"
	"time"
)

// The SHA-1 vectors of RFC 6238, appendix B, shortened to six digits.
func TestTOTPVectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130"} {
		if got := totpCode(secret, at/totpPeriod); got != want {
			t.Errorf("at %d: got %s, want %s", at, got, want)
		}
	}
}

func TestMatchTOTP(t *testing.T) {
	secret := newTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	step := now.Unix() / totpPeriod
	for _, c := range []struct {
		name       string
		step, last int64
		ok         bool
	}{
		{"now", step, 0, true},
		{"one step old", step - 1, 0, true},
		{"one step ahead", step + 1, 0, true},
		{"two steps old", step - 2, 0, false},
		{"two steps ahead", step + 2, 0, false},
		{"used before", step, step, false},
		{"older than the last one", step - 1, step, false},
	} {
		if got, ok := matchTOTP(secret, totpCode(secret, c.step), now, c.last); ok != c.ok || ok && got != c.step {
			t.Errorf("%s: got %d, %v", c.name, got, ok)
		}
	}
}
