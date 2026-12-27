package enroll

import (
	"net/url"
	"testing"
	"time"
)

func TestRelease(t *testing.T) {
	ca, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := NewCA()
	now := time.Now()
	r := Release{ID: "u1", Version: "0.2.0", Arch: "amd64", SHA256: "abc", IssuedAt: now.Unix()}
	sign := func(ca *CA, r Release) url.Values {
		q, err := ca.SignRelease(r)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	pin := Fingerprint(ca.Cert)
	if got, err := CheckRelease(sign(ca, r), ca.Cert.Raw, pin, now); err != nil || got != r {
		t.Fatal(got, err)
	}
	change := func(k, v string) url.Values { q := sign(ca, r); q.Set(k, v); return q }
	old := r
	old.IssuedAt -= 2 * 3600
	for name, c := range map[string]struct {
		q   url.Values
		ca  *CA
		pin string
	}{
		"another program":         {change("sha256", "abd"), ca, pin},
		"another version":         {change("version", "0.1.0"), ca, pin},
		"another id":              {change("id", "u2"), ca, pin},
		"another time":            {change("issued_at", "1"), ca, pin},
		"no signature":            {change("signature", ""), ca, pin},
		"a value with more lines": {change("version", "0.2.0\namd64"), ca, pin},
		"an old one":              {sign(ca, old), ca, pin},
		"another CA":              {sign(other, r), other, pin},
		"another CA's signature":  {sign(other, r), ca, pin},
		"no known CA":             {sign(ca, r), ca, ""},
	} {
		if _, err := CheckRelease(c.q, c.ca.Cert.Raw, c.pin, now); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
