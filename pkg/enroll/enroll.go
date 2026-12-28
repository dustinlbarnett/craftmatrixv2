// Package enroll implements the certificate and enrollment rules in
// contracts/agent-protocol.md for both the control plane and the agent.
package enroll

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

const (
	ControlPlaneURN = "urn:craftmatrix:control-plane"
	hostURNPrefix   = "urn:craftmatrix:host:"
	tokenPrefix     = "cme1."
	AgentCertLife   = 90 * 24 * time.Hour
)

// Token is the one-time enrollment token an admin copies to a host.
type Token struct {
	HostID   string `json:"h"`
	Secret   []byte `json:"s"`
	CASHA256 []byte `json:"c"`
}

func NewToken(hostID string, ca *x509.Certificate) Token {
	secret := make([]byte, 32)
	rand.Read(secret)
	sum := sha256.Sum256(ca.Raw)
	return Token{HostID: hostID, Secret: secret, CASHA256: sum[:]}
}

func (t Token) String() string {
	b, _ := json.Marshal(t)
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
}

func ParseToken(s string) (Token, error) {
	var t Token
	body, ok := strings.CutPrefix(strings.TrimSpace(s), tokenPrefix)
	if !ok {
		return t, errors.New("not an enrollment token")
	}
	b, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return t, fmt.Errorf("damaged enrollment token: %w", err)
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return t, fmt.Errorf("damaged enrollment token: %w", err)
	}
	if t.HostID == "" || len(t.Secret) != 32 || len(t.CASHA256) != 32 {
		return t, errors.New("incomplete enrollment token")
	}
	return t, nil
}

// Proof shows that the agent holds the token secret, and ties the answer to
// the temporary certificate the control plane saw.
func Proof(secret, nonce, csrDER, tempCertDER []byte, hostID string) []byte {
	csr, cert := sha256.Sum256(csrDER), sha256.Sum256(tempCertDER)
	m := hmac.New(sha256.New, secret)
	m.Write(nonce)
	m.Write(csr[:])
	m.Write(cert[:])
	m.Write([]byte(hostID))
	return m.Sum(nil)
}

// CA is the platform's certificate authority.
type CA struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

func newKey() (*ecdsa.PrivateKey, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) }

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	return n
}

func NewCA() (*CA, error) {
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "CraftMatrix CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return &CA{Cert: cert, Key: key}, err
}

func (ca *CA) issue(pub any, urn string, usage x509.ExtKeyUsage, life time.Duration) ([]byte, error) {
	id, err := url.Parse(urn)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	return x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: urn}, URIs: []*url.URL{id},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(life),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}, ca.Cert, pub, ca.Key)
}

// ControlPlaneCert issues the client certificate. The CA is part of the chain
// so that an agent that is still enrolling can compare it with its token.
func (ca *CA) ControlPlaneCert() (tls.Certificate, error) {
	key, err := newKey()
	if err != nil {
		return tls.Certificate{}, err
	}
	der, err := ca.issue(key.Public(), ControlPlaneURN, x509.ExtKeyUsageClientAuth, 365*24*time.Hour)
	return tls.Certificate{Certificate: [][]byte{der, ca.Cert.Raw}, PrivateKey: key}, err
}

// SignAgent signs a certificate request. Only the public key is taken from
// the request. The identity always comes from hostID.
func (ca *CA) SignAgent(csrDER []byte, hostID string) ([]byte, error) {
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		return nil, err
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, err
	}
	return ca.issue(csr.PublicKey, hostURNPrefix+hostID, x509.ExtKeyUsageServerAuth, AgentCertLife)
}

func verify(leaf, ca *x509.Certificate, urn string, usage x509.ExtKeyUsage) error {
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
		return err
	}
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != urn {
		return fmt.Errorf("certificate is not for %s", urn)
	}
	return nil
}

// ClientTLS is what the control plane uses to reach an enrolled agent.
func ClientTLS(ca *x509.Certificate, cert tls.Certificate, hostID string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		// Agents are identified by host id, not by address, so the name check
		// is replaced by the stricter check below.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			return verify(s.PeerCertificates[0], ca, hostURNPrefix+hostID, x509.ExtKeyUsageServerAuth)
		},
	}
}

type agentState struct {
	cert     tls.Certificate
	ca       *x509.Certificate // nil until enrolled
	enrolled bool
}

// Identity is an enrolled agent's certificate and key, as kept on disk.
type Identity struct {
	HostID         string `json:"host_id"`
	CertificatePEM string `json:"certificate_pem"`
	KeyPEM         string `json:"key_pem"`
	CAPEM          string `json:"ca_pem"`
}

// Agent holds the agent's side: its token or its certificate.
type Agent struct {
	// Save, if set, stores a new certificate before the agent uses it. If it
	// fails, the agent keeps its old certificate or keeps waiting.
	Save func(Identity) error

	token   Token
	state   atomic.Pointer[agentState]
	pending atomic.Pointer[ecdsa.PrivateKey]
}

// LoadAgent restores an enrolled agent after a restart.
func LoadAgent(id Identity) (*Agent, error) {
	pair, err := tls.X509KeyPair([]byte(id.CertificatePEM), []byte(id.KeyPEM))
	if err != nil {
		return nil, err
	}
	ca, err := parsePEM([]byte(id.CAPEM))
	if err != nil {
		return nil, err
	}
	if id.HostID == "" {
		return nil, errors.New("the stored identity has no host id")
	}
	sum := sha256.Sum256(ca.Raw)
	a := &Agent{token: Token{HostID: id.HostID, CASHA256: sum[:]}}
	a.state.Store(&agentState{cert: pair, ca: ca, enrolled: true})
	return a, nil
}

// ExpiresAt is the end of the signed certificate, or false before enrollment.
func (a *Agent) ExpiresAt() (time.Time, bool) {
	st := a.state.Load()
	if !st.enrolled {
		return time.Time{}, false
	}
	leaf, err := x509.ParseCertificate(st.cert.Certificate[0])
	if err != nil {
		return time.Time{}, false
	}
	return leaf.NotAfter, true
}

// NewAgent prepares an agent that waits for enrollment.
func NewAgent(t Token) (*Agent, error) {
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "waiting for enrollment"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	a := &Agent{token: t}
	a.state.Store(&agentState{cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}})
	return a, nil
}

// CA is the certificate of the authority that enrolled the agent, or nil.
func (a *Agent) CA() *x509.Certificate { return a.state.Load().ca }

func (a *Agent) Enrolled() bool { return a.state.Load().enrolled }
func (a *Agent) HostID() string { return a.token.HostID }

// ServerTLS accepts only the control plane, before and after enrollment.
func (a *Agent) ServerTLS() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAnyClientCert,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &a.state.Load().cert, nil },
		VerifyConnection: func(s tls.ConnectionState) error {
			ca := a.state.Load().ca
			if ca == nil {
				for _, c := range s.PeerCertificates[1:] {
					if sum := sha256.Sum256(c.Raw); hmac.Equal(sum[:], a.token.CASHA256) {
						ca = c
					}
				}
				if ca == nil {
					return errors.New("control plane does not match the enrollment token")
				}
			}
			return verify(s.PeerCertificates[0], ca, ControlPlaneURN, x509.ExtKeyUsageClientAuth)
		},
	}
}

// Request creates a new key and certificate request, for enrollment or renewal.
func (a *Agent) Request() (csrDER []byte, err error) {
	key, err := newKey()
	if err != nil {
		return nil, err
	}
	csrDER, err = x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: hostURNPrefix + a.token.HostID}}, key)
	if err == nil {
		a.pending.Store(key)
	}
	return csrDER, err
}

func (a *Agent) Begin(nonce []byte) (csrDER, proof []byte, err error) {
	st := a.state.Load()
	if st.enrolled {
		return nil, nil, errors.New("already enrolled")
	}
	csrDER, err = a.Request()
	if err != nil {
		return nil, nil, err
	}
	return csrDER, Proof(a.token.Secret, nonce, csrDER, st.cert.Certificate[0], a.token.HostID), nil
}

// Install checks and switches to a signed certificate.
func (a *Agent) Install(certPEM, caPEM []byte) error {
	cert, err := parsePEM(certPEM)
	if err != nil {
		return err
	}
	ca, err := parsePEM(caPEM)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(ca.Raw); !hmac.Equal(sum[:], a.token.CASHA256) {
		return errors.New("CA does not match the one used at enrollment")
	}
	key := a.pending.Load()
	if key == nil || !key.PublicKey.Equal(cert.PublicKey) {
		return errors.New("certificate does not match the requested key")
	}
	if err := verify(cert, ca, hostURNPrefix+a.token.HostID, x509.ExtKeyUsageServerAuth); err != nil {
		return err
	}
	if a.Save != nil {
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return err
		}
		keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		if err := a.Save(Identity{HostID: a.token.HostID, CertificatePEM: CertPEM(cert.Raw), KeyPEM: keyPEM, CAPEM: CertPEM(ca.Raw)}); err != nil {
			return fmt.Errorf("could not store the certificate: %w", err)
		}
	}
	a.state.Store(&agentState{cert: tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key}, ca: ca, enrolled: true})
	a.pending.Store(nil)
	return nil
}

func parsePEM(b []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("not a PEM certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}

func CertPEM(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func CSRPEM(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

// ErrUnreachable means that nothing answers yet, so the caller should try again.
var ErrUnreachable = errors.New("the agent is not reachable yet")

// Enroll runs the control plane's side against an agent at addr (host:port).
// It returns the host's WireGuard public key, or "" on a shared network.
//
// signed is called with the new certificate and that key before the agent gets
// the certificate, so that the caller can store both first. An error from it
// stops the enrollment, and the agent keeps waiting. It is called again with a
// new certificate on every try, so an earlier one may never have been installed.
func Enroll(ctx context.Context, ca *CA, client tls.Certificate, addr string, t Token, signed func(certDER []byte, wireguardKey string) error) (string, error) {
	return EnrollThrough(ctx, (&net.Dialer{}).DialContext, ca, client, addr, t, signed)
}

// Dial opens a connection, like net.Dialer.DialContext. A failure is a
// net.OpError with the operation "dial".
type Dial = func(ctx context.Context, network, addr string) (net.Conn, error)

// EnrollThrough is Enroll with another way to connect.
func EnrollThrough(ctx context.Context, dial Dial, ca *CA, client tls.Certificate, addr string, t Token, signed func(certDER []byte, wireguardKey string) error) (string, error) {
	var seen []byte
	tr := &http.Transport{MaxConnsPerHost: 1, DialContext: dial, TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{client},
		// The agent has no signed certificate yet. The proof below covers the
		// exact certificate seen here instead.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if raw := s.PeerCertificates[0].Raw; seen == nil {
				seen = raw
			} else if !bytes.Equal(seen, raw) {
				return errors.New("agent certificate changed during enrollment")
			}
			return nil
		},
	}}
	defer tr.CloseIdleConnections()
	hc := &http.Client{Transport: tr, Timeout: 30 * time.Second}
	post := func(path string, in, out any) error {
		b, _ := json.Marshal(in)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+addr+"/v1/enrollment/"+path, bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := hc.Do(req)
		if op := (*net.OpError)(nil); errors.As(err, &op) && op.Op == "dial" {
			return fmt.Errorf("%w: %w", ErrUnreachable, err)
		}
		if err != nil {
			return err
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if err != nil {
			return err
		}
		if res.StatusCode >= 300 {
			return fmt.Errorf("agent answered %s: %s", res.Status, body)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(body, out)
	}

	nonce := make([]byte, 32)
	rand.Read(nonce)
	var offer struct {
		CSR   string `json:"csr_pem"`
		Proof []byte `json:"proof"`
		Key   string `json:"wireguard_public_key"`
	}
	if err := post("begin", map[string]any{"host_id": t.HostID, "nonce": nonce}, &offer); err != nil {
		return "", err
	}
	block, _ := pem.Decode([]byte(offer.CSR))
	if block == nil {
		return "", errors.New("agent sent no certificate request")
	}
	if !hmac.Equal(offer.Proof, Proof(t.Secret, nonce, block.Bytes, seen, t.HostID)) {
		return "", errors.New("the agent's proof is wrong, so this is not the host that has the token")
	}
	der, err := ca.SignAgent(block.Bytes, t.HostID)
	if err != nil {
		return "", err
	}
	if err := signed(der, offer.Key); err != nil {
		return "", fmt.Errorf("storing the signed certificate: %w", err)
	}
	return offer.Key, post("complete", map[string]any{"certificate_pem": CertPEM(der), "ca_pem": CertPEM(ca.Cert.Raw)}, nil)
}
