// Package update verifies publisher-signed, protocol-compatible runtime releases.
package update

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const MaxBinary = 32 << 20

type Artifact struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type Manifest struct {
	Schema      int                 `json:"schema"`
	Version     string              `json:"version"`
	MinLauncher string              `json:"min_launcher"`
	IPC         int                 `json:"ipc"`
	StateSchema int                 `json:"state_schema"`
	IssuedAt    int64               `json:"issued_at"`
	ExpiresAt   int64               `json:"expires_at"`
	Artifacts   map[string]Artifact `json:"artifacts"`
}
type Envelope struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

func strict(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}
func Version(v string) ([3]uint64, error) {
	var out [3]uint64
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, errors.New("invalid version")
	}
	for i, p := range parts {
		if p == "" || len(p) > 9 || (len(p) > 1 && p[0] == '0') {
			return out, errors.New("invalid version")
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return out, errors.New("invalid version")
			}
		}
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return out, err
		}
		out[i] = n
	}
	return out, nil
}
func Compare(a, b string) (int, error) {
	av, err := Version(a)
	if err != nil {
		return 0, err
	}
	bv, err := Version(b)
	if err != nil {
		return 0, err
	}
	for i := range av {
		if av[i] < bv[i] {
			return -1, nil
		}
		if av[i] > bv[i] {
			return 1, nil
		}
	}
	return 0, nil
}
func ValidURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && u.User == nil && u.Fragment == "" && (u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")))
}
func Verify(raw []byte, key ed25519.PublicKey, now time.Time, launcher, target string) (Manifest, Artifact, error) {
	var e Envelope
	var m Manifest
	fail := func() (Manifest, Artifact, error) {
		return Manifest{}, Artifact{}, errors.New("UPDATE_MANIFEST_REJECTED")
	}
	if len(raw) > 64<<10 || len(key) != ed25519.PublicKeySize || strict(raw, &e) != nil {
		return fail()
	}
	payload, err := base64.StdEncoding.DecodeString(e.Payload)
	if err != nil {
		return fail()
	}
	sig, err := base64.StdEncoding.DecodeString(e.Signature)
	if err != nil || !ed25519.Verify(key, payload, sig) || strict(payload, &m) != nil {
		return fail()
	}
	if _, err := Version(m.Version); err != nil {
		return fail()
	}
	compatible, err := Compare(launcher, m.MinLauncher)
	if err != nil || compatible < 0 || m.Schema != 1 || m.IPC != 1 || m.StateSchema != 1 || m.IssuedAt > now.Add(5*time.Minute).Unix() || m.IssuedAt < 1 || m.ExpiresAt <= now.Unix() || m.ExpiresAt <= m.IssuedAt || m.ExpiresAt-m.IssuedAt > 31*86400 {
		return fail()
	}
	a, ok := m.Artifacts[target]
	digest, err := hex.DecodeString(a.SHA256)
	if !ok || err != nil || len(digest) != 32 || a.SHA256 != strings.ToLower(a.SHA256) || a.Size < 1 || a.Size > MaxBinary || !ValidURL(a.URL) {
		return fail()
	}
	return m, a, nil
}
func Sign(m Manifest, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("invalid signing key")
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Envelope{Payload: base64.StdEncoding.EncodeToString(raw), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))})
}
