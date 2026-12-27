package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"

	"craftmatrix/pkg/enroll"
)

// Version is set when the agent is built.
var Version = "0.0.0-dev"

// Paths that the installer, the agent and the root helper agree on.
const (
	ConfigPath   = "/etc/craftmatrix/agent.json"
	HelperSocket = "/run/craftmatrix-net/helper.sock"
)

const (
	NetworkWireGuard = "wireguard"
	NetworkShared    = "shared"
)

// Config is what the installer decides. The agent only reads it.
type Config struct {
	Listen         string `json:"listen"`
	StateDir       string `json:"state_dir"`
	ImportDir      string `json:"import_dir"`
	EngineSocket   string `json:"engine_socket"`
	EngineName     string `json:"engine_name"` // docker or podman
	Network        string `json:"network"`     // wireguard or shared
	Subnet         string `json:"subnet"`
	PrivateAddress string `json:"private_address,omitempty"` // shared network only
	PublicKey      string `json:"wireguard_public_key,omitempty"`
	BackendPortMin int    `json:"backend_port_min"`
	BackendPortMax int    `json:"backend_port_max"`
	// ControlPlane limits who can reach the agent port. Empty means anyone, and
	// the certificates still keep everyone else out.
	ControlPlane []string `json:"control_plane,omitempty"`
	HelperSocket string   `json:"helper_socket,omitempty"`
	// ControlPlaneCA is the SHA-256 of the certificate whose key signs updates.
	// Without it, the root helper installs none.
	ControlPlaneCA string `json:"control_plane_ca,omitempty"`
}

func LoadConfig(path string) (Config, error) {
	var c Config
	if err := ReadJSONFile(path, &c); err != nil {
		return c, fmt.Errorf("agent configuration %s: %w", path, err)
	}
	return c, c.Validate()
}

func (c Config) Validate() error {
	switch {
	case c.Listen == "" || c.StateDir == "" || c.EngineSocket == "":
		return errors.New("the agent configuration is incomplete. Run the installer again")
	case c.EngineName != "docker" && c.EngineName != "podman":
		return fmt.Errorf("unknown container engine %q", c.EngineName)
	case c.Network != NetworkWireGuard && c.Network != NetworkShared:
		return fmt.Errorf("unknown network mode %q", c.Network)
	case c.BackendPortMin < 1024 || c.BackendPortMax < c.BackendPortMin || c.BackendPortMax > 65535:
		return fmt.Errorf("bad backend port range %d-%d", c.BackendPortMin, c.BackendPortMax)
	}
	if c.Network == NetworkShared {
		if _, err := netip.ParseAddr(c.PrivateAddress); err != nil {
			return fmt.Errorf("private address: %w", err)
		}
	}
	return nil
}

func tokenPath(dir string) string    { return filepath.Join(dir, "enrollment-token") }
func identityPath(dir string) string { return filepath.Join(dir, "identity.json") }

// Enrolled reports whether an agent with this state folder has a certificate.
func Enrolled(stateDir string) bool {
	_, err := os.Stat(identityPath(stateDir))
	return err == nil
}

// SaveToken prepares a state folder for enrollment.
func SaveToken(stateDir, token string) error {
	if _, err := enroll.ParseToken(token); err != nil {
		return err
	}
	if Enrolled(stateDir) {
		return errors.New("this agent is already enrolled")
	}
	return WriteFile(tokenPath(stateDir), []byte(token), 0o600)
}

// ErrNoIdentity means that the agent has neither a token nor a certificate.
var ErrNoIdentity = errors.New("this agent has no enrollment token yet. Run the installer to give it one")

// openIdentity loads the certificate, or the token of an agent that still waits.
func openIdentity(dir string) (*enroll.Agent, error) {
	var id enroll.Identity
	err := ReadJSONFile(identityPath(dir), &id)
	var a *enroll.Agent
	switch {
	case err == nil:
		if a, err = enroll.LoadAgent(id); err != nil {
			return nil, fmt.Errorf("stored certificate: %w", err)
		}
		os.Remove(tokenPath(dir)) // left over if the agent stopped right after enrollment
	case errors.Is(err, fs.ErrNotExist):
		b, err := os.ReadFile(tokenPath(dir))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNoIdentity
		} else if err != nil {
			return nil, err
		}
		t, err := enroll.ParseToken(string(b))
		if err != nil {
			return nil, err
		}
		if a, err = enroll.NewAgent(t); err != nil {
			return nil, err
		}
	default:
		var bad *json.SyntaxError
		if errors.As(err, &bad) {
			return nil, fmt.Errorf("stored certificate is damaged: %w", err)
		}
		return nil, err
	}
	a.Save = func(id enroll.Identity) error {
		if err := WriteJSONFile(identityPath(dir), id); err != nil {
			return err
		}
		os.Remove(tokenPath(dir))
		return nil
	}
	return a, nil
}

// DropIdentity makes an agent forget its certificate, so it can enroll again.
func DropIdentity(stateDir string) error {
	for _, p := range []string{identityPath(stateDir), tokenPath(stateDir)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
