package enroll

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"net/netip"
)

// PanelAddress is the control plane's own address in the WireGuard network:
// the last one of the IPv4 range. Hosts get theirs from the start of it.
func PanelAddress(subnet netip.Prefix) netip.Addr {
	a := subnet.Masked().Addr().As4()
	for bit := subnet.Bits(); bit < 32; bit++ {
		a[bit/8] |= 1 << (7 - bit%8)
	}
	return netip.AddrFrom4(a).Prev() // not the broadcast address
}

// WireGuardProof shows that a public key comes from the host that has the
// token. The control plane needs the key of a host behind a firewall before the
// two can connect, so before the enrollment.
func WireGuardProof(secret []byte, hostID, publicKey string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("craftmatrix wireguard key\n" + hostID + "\n" + publicKey + "\n"))
	return m.Sum(nil)
}

// WireGuardKey is the control plane's private WireGuard key. It is derived from
// the key of the CA, so it is the same after a restore of any backup.
func (ca *CA) WireGuardKey() ([32]byte, error) {
	var out [32]byte
	secret, err := ca.Key.Bytes()
	if err != nil {
		return out, err
	}
	b, err := hkdf.Key(sha256.New, secret, nil, "craftmatrix control plane wireguard key", len(out))
	copy(out[:], b)
	return out, err
}
