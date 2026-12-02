package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/phronesis-io/eigenflux-sdk/internal/platformfs"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Release struct {
	ExpiresAt int64  `json:"expires_at"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
}
type State struct {
	KeyID    string   `json:"key_id"`
	Schema   int      `json:"schema"`
	Highest  string   `json:"highest"`
	Active   *Release `json:"active,omitempty"`
	Previous *Release `json:"previous,omitempty"`
	Trial    *Release `json:"trial,omitempty"`
	Rejected string   `json:"rejected,omitempty"`
}
type Manager struct {
	Dir, ManifestURL, BundledVersion, LauncherVersion, Target string
	Key                                                       ed25519.PublicKey
	State                                                     State
	HTTP                                                      *http.Client
}

func (m *Manager) Save() error {
	return m.persist(m.State)
}
func (m *Manager) transition(next State) error {
	if err := m.persist(next); err != nil {
		return err
	}
	m.State = next
	return nil
}
func (m *Manager) persist(next State) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(m.Dir, ".pointer-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = platformfs.Replace(name, filepath.Join(m.Dir, "active.json")); err != nil {
		return err
	}
	return platformfs.SyncDir(m.Dir)
}
func (m *Manager) Open() error {
	if err := platformfs.PrivateDir(m.Dir); err != nil {
		return err
	}
	m.State = State{Schema: 1, Highest: m.BundledVersion}
	file, err := platformfs.OpenPrivate(filepath.Join(m.Dir, "active.json"))
	if err == nil {
		raw, readErr := io.ReadAll(io.LimitReader(file, 8193))
		closeErr := file.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if len(raw) > 8192 || strict(raw, &m.State) != nil || m.State.Schema != 1 {
			return errors.New("invalid update state")
		}
		if _, err := Version(m.State.Highest); err != nil {
			return errors.New("invalid update version")
		}
		for _, r := range []*Release{m.State.Active, m.State.Previous, m.State.Trial} {
			if r != nil && !validRelease(*r) {
				return errors.New("invalid update pointer")
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	keyID := ""
	if len(m.Key) == ed25519.PublicKeySize {
		h := sha256.Sum256(m.Key)
		keyID = hex.EncodeToString(h[:])
	}
	if m.State.KeyID != keyID {
		m.State = State{Schema: 1, Highest: m.BundledVersion, KeyID: keyID}
	}
	// A process death before trial health never commits a candidate on restart.
	orphan := m.State.Trial
	if m.State.Trial != nil {
		m.State.Rejected = m.State.Trial.Version
		m.State.Trial = nil
	}
	if n, err := Compare(m.BundledVersion, m.State.Highest); err == nil && n > 0 {
		m.State.Highest = m.BundledVersion
	}
	if m.HTTP == nil {
		m.HTTP = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !ValidURL(req.URL.String()) || (via[0].URL.Scheme == "https" && req.URL.Scheme != "https") {
				return errors.New("update redirect rejected")
			}
			return nil
		}}
	}
	if err := m.Save(); err != nil {
		return err
	}
	m.removeObsolete(orphan)
	entries, _ := os.ReadDir(m.Dir)
	for _, entry := range entries {
		if !entry.IsDir() && (strings.HasPrefix(entry.Name(), ".download-") || strings.HasPrefix(entry.Name(), ".pointer-")) {
			_ = os.Remove(filepath.Join(m.Dir, entry.Name()))
		}
	}
	return nil
}
func validRelease(r Release) bool {
	_, err := Version(r.Version)
	digest, e := hex.DecodeString(r.SHA256)
	return err == nil && e == nil && len(digest) == 32 && r.SHA256 == hex.EncodeToString(digest)
}
func (m *Manager) Path(r Release) string {
	suffix := ".runtime"
	if runtime.GOOS == "windows" {
		suffix += ".exe"
	}
	return filepath.Join(m.Dir, r.SHA256+suffix)
}
func (m *Manager) Valid(r Release) bool {
	file, err := m.Pin(r)
	if err != nil {
		return false
	}
	file.Close()
	return true
}

// Pin returns the same trusted file handle used to verify the digest. Callers
// executing a cached core must retain it until process creation has succeeded.
func (m *Manager) Pin(r Release) (*os.File, error) {
	if !validRelease(r) {
		return nil, errors.New("UPDATE_CANDIDATE_REJECTED")
	}
	path := m.Path(r)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxBinary || info.Size() < 1 {
		return nil, errors.New("UPDATE_CANDIDATE_REJECTED")
	}
	f, err := platformfs.OpenPrivate(path)
	if err != nil {
		return nil, err
	}
	fail := func() (*os.File, error) { f.Close(); return nil, errors.New("UPDATE_CANDIDATE_REJECTED") }
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxBinary || info.Size() < 1 {
		return fail()
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, MaxBinary+1)); err != nil {
		return fail()
	}
	if hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		return fail()
	}
	return f, nil
}
func (m *Manager) Current(bundled string) (string, string) {
	if r := m.State.Active; r != nil && m.Valid(*r) {
		if n, err := Compare(r.Version, m.BundledVersion); err == nil && n > 0 && platformfs.PrepareExecutable(m.Path(*r)) == nil {
			return m.Path(*r), r.Version
		}
	}
	return bundled, m.BundledVersion
}
func (m *Manager) get(ctx context.Context, url string, max int64) ([]byte, error) {
	if !ValidURL(url) {
		return nil, errors.New("UPDATE_URL_REJECTED")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	// Public release requests deliberately carry no integration credentials.
	res, err := m.HTTP.Do(req)
	if err != nil {
		return nil, errors.New("UPDATE_DOWNLOAD_FAILED")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("UPDATE_DOWNLOAD_FAILED")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(raw)) > max {
		return nil, errors.New("UPDATE_SIZE_REJECTED")
	}
	return raw, nil
}
func (m *Manager) Check(ctx context.Context) (*Release, error) {
	raw, err := m.get(ctx, m.ManifestURL, 64<<10)
	if err != nil {
		return nil, err
	}
	manifest, a, err := Verify(raw, m.Key, time.Now(), m.LauncherVersion, m.Target)
	if err != nil {
		return nil, err
	}
	if n, err := Compare(manifest.Version, m.State.Highest); err != nil || n <= 0 || manifest.Version == m.State.Rejected {
		return nil, nil
	}
	r := Release{Version: manifest.Version, SHA256: a.SHA256, ExpiresAt: manifest.ExpiresAt}
	// Content-addressed executables are immutable, including while running on Windows.
	if m.Valid(r) {
		if info, err := os.Stat(m.Path(r)); err == nil && info.Size() == a.Size {
			if err := platformfs.PrepareExecutable(m.Path(r)); err != nil {
				return nil, err
			}
			return &r, nil
		}
	}
	raw, err = m.get(ctx, a.URL, a.Size)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256(raw)
	if int64(len(raw)) != a.Size || hex.EncodeToString(h[:]) != a.SHA256 {
		return nil, errors.New("UPDATE_HASH_REJECTED")
	}
	f, err := os.CreateTemp(m.Dir, ".download-*")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0700); err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err = platformfs.Replace(name, m.Path(r)); err != nil {
		return nil, err
	}
	if err = platformfs.SyncDir(m.Dir); err != nil {
		return nil, err
	}
	return &r, nil
}
func (m *Manager) Begin(r Release) error {
	newer, err := Compare(r.Version, m.State.Highest)
	if err != nil || newer <= 0 {
		return errors.New("UPDATE_VERSION_REJECTED")
	}
	if !m.Valid(r) || r.ExpiresAt <= time.Now().Unix() {
		return errors.New("UPDATE_CANDIDATE_REJECTED")
	}
	next := m.State
	next.Trial = &r
	next.Highest = r.Version
	return m.transition(next)
}
func (m *Manager) Commit() error {
	if m.State.Trial == nil {
		return errors.New("missing trial")
	}
	obsolete := m.State.Previous
	next := m.State
	next.Previous = m.State.Active
	next.Active = m.State.Trial
	next.Trial = nil
	if err := m.transition(next); err != nil {
		return err
	}
	m.removeObsolete(obsolete)
	return nil
}
func (m *Manager) Reject() error {
	obsolete := m.State.Trial
	if obsolete == nil {
		obsolete = m.State.Active
	}
	next := m.State
	if m.State.Trial != nil {
		next.Rejected = m.State.Trial.Version
		next.Trial = nil
	} else if m.State.Active != nil {
		next.Rejected = m.State.Active.Version
		next.Active = m.State.Previous
		next.Previous = nil
	}
	if err := m.transition(next); err != nil {
		return err
	}
	m.removeObsolete(obsolete)
	return nil
}
func (m *Manager) removeObsolete(r *Release) {
	if r == nil || !validRelease(*r) {
		return
	}
	for _, keep := range []*Release{m.State.Active, m.State.Previous, m.State.Trial} {
		if keep != nil && keep.SHA256 == r.SHA256 {
			return
		}
	}
	_ = os.Remove(m.Path(*r))
}
