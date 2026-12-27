package alerts

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"craftmatrix/internal/platform/httpapi"
)

// Push messages follow three standards: RFC 8030 for the request, RFC 8291 for
// the encryption and RFC 8292 for the signature, which push services call
// VAPID. The push services cannot read the messages.

// contact is where a push service can complain about a sender. Apple refuses
// messages without a real one.
const contact = "https://github.com/dustinlbarnett/craftmatrixv2"

var b64 = base64.RawURLEncoding

// device is what a browser returned when it was asked for a subscription.
type device struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"` // its public key
	Auth     string `json:"auth"`   // a secret of 16 bytes
}

func (s *Service) device(c channel) (d device, err error) {
	raw, err := s.Box.Unseal(channelPlace(c.ID), c.sealed)
	if err == nil {
		err = json.Unmarshal(raw, &d)
	}
	return d, err
}

// pushServices are those of Chrome and its relatives, Firefox, Safari and
// Edge. Any user can save an address, and the control plane then connects to
// it, so others are refused.
var pushServices = []string{"fcm.googleapis.com", "jmt17.google.com", ".push.services.mozilla.com", ".push.apple.com", ".notify.windows.com"}

func (d device) check() error {
	u, err := url.Parse(d.Endpoint)
	known := false
	if err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" {
		host := strings.ToLower(u.Host)
		for _, s := range pushServices {
			known = known || host == s || s[0] == '.' && strings.HasSuffix(host, s)
		}
	}
	if !known {
		return httpapi.Invalid("This browser uses a push service that CraftMatrix does not know")
	}
	if _, _, err := d.keys(); err != nil {
		return httpapi.Invalid("The keys of this browser are not valid")
	}
	return nil
}

func (d device) keys() (*ecdh.PublicKey, []byte, error) {
	raw, err := b64.DecodeString(d.P256dh)
	if err != nil {
		return nil, nil, err
	}
	key, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, nil, err
	}
	auth, err := b64.DecodeString(d.Auth)
	if err == nil && len(auth) != 16 {
		err = errors.New("the secret must have 16 bytes")
	}
	return key, auth, err
}

func (s *Service) sendPush(ctx context.Context, d device, m message) error {
	m.Title, m.Body = cut(m.Title, 300), cut(m.Body, 1500) // the whole message must stay under 4 KB
	plain, err := json.Marshal(m)
	if err != nil {
		return err
	}
	once, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	body, err := encrypt(plain, d, once, salt)
	if err != nil {
		return err
	}
	u, err := url.Parse(d.Endpoint)
	if err != nil {
		return &sendError{message: "The address of the device is not valid", final: true}
	}
	signed, err := s.token(u.Scheme + "://" + u.Host)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Endpoint, bytes.NewReader(body))
	if err != nil {
		return &sendError{message: "The address of the device is not valid", final: true}
	}
	req.Header.Set("Authorization", signed)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", "86400")
	req.Header.Set("Urgency", "high") // or a sleeping phone gets it much later
	if topic := strings.ReplaceAll(m.Tag, "-", ""); topic != "" && len(topic) <= 32 {
		req.Header.Set("Topic", topic) // a device that was off gets only the latest state
	}
	return s.post(req, "The push service")
}

// encrypt makes the body of RFC 8291, with one record.
func encrypt(plain []byte, d device, once *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	theirs, auth, err := d.keys()
	if err != nil {
		return nil, err
	}
	shared, err := once.ECDH(theirs)
	if err != nil {
		return nil, err
	}
	ours := once.PublicKey().Bytes()
	secret, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(theirs.Bytes())+string(ours), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, secret, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, secret, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := binary.BigEndian.AppendUint32(bytes.Clone(salt), 4096)
	out = append(append(out, byte(len(ours))), ours...)
	return gcm.Seal(out, nonce, append(bytes.Clone(plain), 2), nil), nil // 2 marks the last record
}

type token struct {
	value string
	made  time.Time
}

// token returns the signature for a push service. Apple wants the same one to
// be used for at least an hour, and none may last longer than a day.
func (s *Service) token(audience string) (string, error) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	if t := s.tokens[audience]; t.value != "" && time.Since(t.made) < 6*time.Hour {
		return t.value, nil
	}
	now := time.Now()
	value, err := vapid(s.key, audience, now)
	if err == nil {
		s.tokens[audience] = token{value, now}
	}
	return value, err
}

// vapid signs that the message comes from this control plane.
func vapid(key *ecdsa.PrivateKey, audience string, now time.Time) (string, error) {
	claims, err := json.Marshal(map[string]any{"aud": audience, "exp": now.Add(12 * time.Hour).Unix(), "sub": contact})
	if err != nil {
		return "", err
	}
	text := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	hash := sha256.Sum256([]byte(text))
	r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	public, err := key.PublicKey.Bytes()
	if err != nil {
		return "", err
	}
	return "vapid t=" + text + "." + b64.EncodeToString(signature) + ", k=" + b64.EncodeToString(public), nil
}
