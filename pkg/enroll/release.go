package enroll

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// releaseLife is how long a signed release can be installed, so that nobody
// can bring back an old version with one that was signed long ago. It leaves
// room for a slow connection and for clocks that differ.
const releaseLife = time.Hour

// Release names an agent program that a host may install as root.
type Release struct {
	ID       string // of this update
	Version  string
	Arch     string
	SHA256   string // hexadecimal
	IssuedAt int64  // Unix time in seconds
}

// digest cannot be confused with that of a certificate, which starts with
// other bytes. No value contains a line break, or its check fails before.
func (r Release) digest() []byte {
	sum := sha256.Sum256(fmt.Appendf(nil, "craftmatrix agent release\n%s\n%s\n%s\n%s\n%d\n", r.ID, r.Version, r.Arch, r.SHA256, r.IssuedAt))
	return sum[:]
}

// SignRelease returns the query of updateAgent.
func (ca *CA) SignRelease(r Release) (url.Values, error) {
	sig, err := ecdsa.SignASN1(rand.Reader, ca.Key, r.digest())
	if err != nil {
		return nil, err
	}
	return url.Values{"id": {r.ID}, "version": {r.Version}, "arch": {r.Arch}, "sha256": {r.SHA256},
		"issued_at": {strconv.FormatInt(r.IssuedAt, 10)}, "signature": {base64.RawURLEncoding.EncodeToString(sig)}}, nil
}

// Fingerprint is how an installer names the CA that it trusts.
func Fingerprint(ca *x509.Certificate) string {
	sum := sha256.Sum256(ca.Raw)
	return hex.EncodeToString(sum[:])
}

// CheckRelease reads the query of updateAgent. ca comes from whoever passes
// the release on, so it must match the fingerprint that the installer stored.
func CheckRelease(q url.Values, caDER []byte, fingerprint string, now time.Time) (Release, error) {
	r := Release{ID: q.Get("id"), Version: q.Get("version"), Arch: q.Get("arch"), SHA256: q.Get("sha256")}
	for _, s := range []string{r.ID, r.Version, r.Arch, r.SHA256} {
		if s == "" || len(s) > 64 {
			return r, errors.New("the release is incomplete")
		}
		for _, c := range s {
			if c <= ' ' || c > '~' {
				return r, errors.New("the release has a value that is not allowed")
			}
		}
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		return r, err
	}
	if fingerprint == "" || Fingerprint(ca) != fingerprint {
		return r, errors.New("the release is from another control plane than the one that this host was installed for")
	}
	key, ok := ca.PublicKey.(*ecdsa.PublicKey)
	sig, err := base64.RawURLEncoding.DecodeString(q.Get("signature"))
	if err != nil || !ok {
		return r, errors.New("the release has no valid signature")
	}
	if r.IssuedAt, err = strconv.ParseInt(q.Get("issued_at"), 10, 64); err != nil {
		return r, errors.New("the release has no time")
	}
	if !ecdsa.VerifyASN1(key, r.digest(), sig) {
		return r, errors.New("the release was not signed by the control plane")
	}
	if age := now.Sub(time.Unix(r.IssuedAt, 0)); age > releaseLife || age < -releaseLife {
		return r, errors.New("the release was signed at another time. Check the clocks of this host and of the control plane")
	}
	return r, nil
}
