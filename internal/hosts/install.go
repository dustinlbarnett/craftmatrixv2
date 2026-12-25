package hosts

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/httpapi"
)

const installScript = "install.sh"

// installFiles are the names that downloadInstallFile accepts.
var installFiles = []string{installScript, "craftmatrix-agent-linux-amd64", "craftmatrix-agent-linux-arm64", bundle("amd64"), bundle("arm64")}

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

func (s *Service) installCommand(mode string, subnet netip.Prefix) obj {
	network := mode
	if mode == "wireguard" {
		network += " --subnet " + subnet.String()
	}
	bundles := []obj{}
	for _, arch := range []string{"amd64", "arm64"} {
		bundles = append(bundles, obj{"arch": arch, "file": bundle(arch), "sha256": s.install[bundle(arch)]})
	}
	return obj{"bundles": bundles, "command": fmt.Sprintf(
		`curl -fsSLO %[1]s/api/v1/install/install.sh && echo "%[2]s  install.sh" | sha256sum -c && sudo sh install.sh --from %[1]s --network %[3]s`,
		s.PublicURL, s.install[installScript], network)}
}

func (s *Service) commandFor(q *httpapi.Request, tx db.Querier, hostID string) (obj, error) {
	var mode string
	var subnet netip.Prefix
	err := tx.QueryRow(q.Context(), `SELECT network_mode, subnet FROM hosts, wireguard_settings WHERE id = $1 AND removed_at IS NULL`, hostID).Scan(&mode, &subnet)
	if db.NotFound(err) {
		return nil, httpapi.NotFound("host")
	}
	return s.installCommand(mode, subnet), err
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
