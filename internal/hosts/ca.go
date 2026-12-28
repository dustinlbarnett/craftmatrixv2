package hosts

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"craftmatrix/internal/hosts/agentapi"
	"craftmatrix/internal/hosts/tunnel"
	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/internal/platform/secrets"
	"craftmatrix/pkg/enroll"
)

// OpenCA reads the certificate authority and creates it on the first start.
// The file holds its key. Without it, every host must be enrolled again.
func OpenCA(path string) (*enroll.CA, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		ca, err := enroll.NewCA()
		if err != nil {
			return nil, err
		}
		key, err := x509.MarshalPKCS8PrivateKey(ca.Key)
		if err != nil {
			return nil, err
		}
		b := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
		return ca, secrets.WriteNew(path, append(b, enroll.CertPEM(ca.Cert.Raw)...))
	}
	if err != nil {
		return nil, err
	}
	ca := &enroll.CA{}
	for block, rest := pem.Decode(b); block != nil; block, rest = pem.Decode(rest) {
		switch block.Type {
		case "PRIVATE KEY":
			key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			ca.Key, _ = key.(*ecdsa.PrivateKey)
		case "CERTIFICATE":
			if ca.Cert, err = x509.ParseCertificate(block.Bytes); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
		}
	}
	if ca.Key == nil || ca.Cert == nil || !ca.Key.PublicKey.Equal(ca.Cert.PublicKey) {
		return nil, fmt.Errorf("%s must hold the CA certificate and its key", path)
	}
	return ca, nil
}

// connections keeps one client for each host.
type connections struct {
	pool db.Querier
	ca   *enroll.CA

	tunnel *tunnel.Tunnel // to hosts behind a firewall

	mu      sync.Mutex
	cert    tls.Certificate // the control plane's own
	issued  time.Time
	clients map[string]*connection
}

type connection struct {
	*agentapi.Client
	addr    string
	through bool // the tunnel
	mu      sync.Mutex
	leaf    *x509.Certificate // the agent's certificate, once connected
}

func (c *connection) peer() *x509.Certificate {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.leaf
}

// ownCert returns the control plane's certificate. It lives in memory only and
// is replaced long before it expires.
func (c *connections) ownCert() (tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.issued) < 30*24*time.Hour {
		return c.cert, nil
	}
	cert, err := c.ca.ControlPlaneCert()
	if err == nil {
		c.cert, c.issued = cert, time.Now()
	}
	return cert, err
}

// agentAt is where the control plane connects to a host h.
const agentAt = `CASE WHEN h.behind_firewall THEN host(h.private_address) ELSE h.agent_address END`

// dialer connects directly, or through the connection that a host behind a
// firewall made to us.
func (c *connections) dialer(firewalled bool) enroll.Dial {
	if !firewalled {
		return agentapi.Direct
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, agentapi.DialTimeout)
		defer cancel()
		return c.tunnel.DialContext(ctx, network, addr)
	}
}

// get returns the client for a host at its current address.
func (c *connections) get(ctx context.Context, hostID string) (*connection, error) {
	var address string
	var port int
	var firewalled bool
	err := c.pool.QueryRow(ctx, `SELECT `+agentAt+`, h.agent_port, h.behind_firewall FROM hosts h WHERE h.id = $1 AND h.removed_at IS NULL`, hostID).Scan(&address, &port, &firewalled)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("host")
	}
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(address, strconv.Itoa(port))
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.clients[hostID]
	if old != nil && old.addr == addr && old.through == firewalled {
		return old, nil
	}
	if old != nil {
		old.Close()
	}
	n := &connection{addr: addr, through: firewalled}
	cfg := enroll.ClientTLS(c.ca.Cert, tls.Certificate{}, hostID)
	cfg.Certificates = nil
	cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		cert, err := c.ownCert()
		return &cert, err
	}
	identity := cfg.VerifyConnection
	cfg.VerifyConnection = func(s tls.ConnectionState) error {
		if err := identity(s); err != nil {
			return err
		}
		leaf := s.PeerCertificates[0]
		if err := c.known(hostID, leaf); err != nil {
			return err
		}
		n.mu.Lock()
		n.leaf = leaf
		n.mu.Unlock()
		return nil
	}
	n.Client = agentapi.NewThrough(c.dialer(firewalled), addr, cfg)
	c.clients[hostID] = n
	return n, nil
}

// known refuses revoked certificates and any that we never recorded.
func (c *connections) known(hostID string, leaf *x509.Certificate) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sum := sha256.Sum256(leaf.Raw)
	var ok bool
	if err := c.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM agent_certificates WHERE host_id = $1 AND sha256 = $2 AND revoked_at IS NULL)`,
		hostID, sum[:]).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("the agent's certificate was revoked")
	}
	return nil
}

// forget makes the next request connect again and check the certificate.
func (c *connections) forget(hostID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := c.clients[hostID]; n != nil {
		n.Close()
		delete(c.clients, hostID)
	}
}

// record stores a certificate before the agent gets it.
func record(ctx context.Context, tx db.Querier, hostID string, der []byte) error {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(der)
	_, err = tx.Exec(ctx, `INSERT INTO agent_certificates (serial, host_id, sha256, not_before, not_after) VALUES ($1, $2, $3, $4, $5)`,
		cert.SerialNumber.Text(16), hostID, sum[:], cert.NotBefore, cert.NotAfter)
	return err
}

// revokeOthers leaves only one valid certificate for a host.
func revokeOthers(ctx context.Context, tx db.Querier, hostID string, keep *x509.Certificate) error {
	_, err := tx.Exec(ctx, `UPDATE agent_certificates SET revoked_at = now() WHERE host_id = $1 AND serial <> $2 AND revoked_at IS NULL`,
		hostID, keep.SerialNumber.Text(16))
	return err
}
