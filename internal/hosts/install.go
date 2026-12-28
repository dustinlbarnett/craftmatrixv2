package hosts

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"strings"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
	"craftmatrix/pkg/enroll"
)

const installScript = "install.sh"

// installFiles are the names that downloadInstallFile accepts.
var installFiles = []string{installScript, program("amd64"), program("arm64"), bundle("amd64"), bundle("arm64")}

func program(arch string) string { return "craftmatrix-agent-linux-" + arch }

func bundle(arch string) string { return "craftmatrix-install-" + arch + ".tar.gz" }

// hashInstallFiles runs at the start, so that a package without the installer
// is noticed before somebody tries to add a host.
func hashInstallFiles(files fs.FS) (map[string]string, error) {
	sums := map[string]string{}
	for _, name := range installFiles {
		f, err := files.Open(name)
		if err != nil {
			return nil, fmt.Errorf("the installer for game hosts is incomplete: %w", err)
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		sums[name] = hex.EncodeToString(h.Sum(nil))
	}
	return sums, nil
}

// commandFor passes on what the console knows about the host, so that the
// person at the terminal does not have to enter it again.
func (s *Service) commandFor(q *httpapi.Request, tx db.Querier, hostID string) (obj, error) {
	var mode string
	var firewalled bool
	var endpoint *string
	var subnet netip.Prefix
	var private *netip.Addr
	var port, first, last int
	err := tx.QueryRow(q.Context(), `SELECT network_mode, behind_firewall, panel_endpoint, subnet, private_address, agent_port, backend_port_min, backend_port_max
		FROM hosts, wireguard_settings WHERE id = $1 AND removed_at IS NULL`, hostID).Scan(&mode, &firewalled, &endpoint, &subnet, &private, &port, &first, &last)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("host")
	}
	if err != nil {
		return nil, err
	}
	options := "--control-plane-ca " + enroll.Fingerprint(s.CA.Cert) + " --network " + mode
	if mode == "wireguard" {
		options += " --subnet " + subnet.String()
		if firewalled {
			to := s.panelEndpoint(endpoint)
			if strings.Contains(to, "[") {
				to = "'" + to + "'" // a pattern to some shells
			}
			options += fmt.Sprintf(" --address %s --control-plane-wireguard %s --control-plane-wireguard-key %s", private, to, s.tunnel.PublicKey())
		}
	} else if private != nil {
		options += " --address " + private.String()
	}
	if port != 9443 {
		options += fmt.Sprintf(" --port %d", port)
	}
	if first != 25600 || last != 25699 {
		options += fmt.Sprintf(" --backend-ports %d-%d", first, last)
	}
	bundles := []obj{}
	for _, arch := range []string{"amd64", "arm64"} {
		bundles = append(bundles, obj{"arch": arch, "file": bundle(arch), "sha256": s.install[bundle(arch)]})
	}
	return obj{"bundles": bundles, "command": fmt.Sprintf(
		`curl -fsSLO %[1]s/api/v1/install/install.sh && echo "%[2]s  install.sh" | sha256sum -c && sudo sh install.sh --from %[1]s %[3]s`,
		s.PublicURL, s.install[installScript], options)}, nil
}

func (s *Service) getInstallCommand(q *httpapi.Request) (any, error) {
	return s.commandFor(q, s.Pool, q.ID())
}

func (s *Service) downloadInstallFile(q *httpapi.Request) error {
	name := q.PathValue("file") // one of installFiles, or the contract check fails
	f, err := s.Install.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	q.W.Header().Set("Content-Type", "application/octet-stream")
	q.W.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if info, err := f.Stat(); err == nil {
		q.W.Header().Set("Content-Length", fmt.Sprint(info.Size()))
	}
	q.W.WriteHeader(http.StatusOK)
	_, err = io.Copy(q.W, f)
	return err
}
