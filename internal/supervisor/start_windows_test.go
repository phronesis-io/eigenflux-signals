package supervisor

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/phronesis-io/eigenflux-sdk/internal/update"
	"golang.org/x/sys/windows"
)

// A WRITE_DAC capability (with READ_CONTROL for DACL metadata) survives DACL tightening and does not conflict
// with FILE_SHARE_READ. Keep the verified data handle through process creation.
func TestStartPinsExecutableAgainstPreheldWriteDAC(t *testing.T) {
	data, err := os.ReadFile(worker(t, "0.1.1", "good"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	release := update.Release{Version: "0.1.1", SHA256: hex.EncodeToString(digest[:])}
	m := &update.Manager{Dir: t.TempDir(), BundledVersion: "0.1.0"}
	if err = m.Open(); err != nil {
		t.Fatal(err)
	}
	path := m.Path(release)
	if err = os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	broad, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	broadACL, _, err := broad.DACL()
	if err != nil {
		t.Fatal(err)
	}
	safe, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FA;;;SY)")
	if err != nil {
		t.Fatal(err)
	}
	safeACL, _, err := safe.DACL()
	if err != nil {
		t.Fatal(err)
	}
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags, nil, nil, broadACL, nil); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := windows.CreateFile(name, windows.WRITE_DAC|windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(stale)
	setSafe := func() {
		t.Helper()
		if e := windows.SetSecurityInfo(stale, windows.SE_FILE_OBJECT, flags, nil, nil, safeACL, nil); e != nil {
			t.Fatal(e)
		}
	}
	setSafe()
	if !m.Valid(release) {
		t.Fatal("safe cache with retained WRITE_DAC handle rejected")
	}
	cmd := exec.Command(path)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer func() {
		if cmd.Process != nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	err = startPinned(m, release, func() error {
		if e := windows.SetSecurityInfo(stale, windows.SE_FILE_OBJECT, flags, nil, nil, broadACL, nil); e != nil {
			return e
		}
		writer, e := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
		if e == nil {
			windows.CloseHandle(writer)
			return errors.New("data writer opened between verification and process creation")
		}
		if !errors.Is(e, windows.ERROR_SHARING_VIOLATION) {
			return e
		}
		return cmd.Start()
	})
	if err != nil {
		t.Fatal(err)
	}
	// Failed starts must also release the pin, allowing a later retry.
	setSafe()
	sentinel := errors.New("start failed")
	if err = startPinned(m, release, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	cmd.Process.Kill()
	cmd.Wait()
	cmd.Process = nil
	writer, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal("pin leaked after start", err)
	}
	windows.CloseHandle(writer)
	if err = os.WriteFile(path, []byte("tampered after selection"), 0700); err != nil {
		t.Fatal(err)
	}
	called := false
	if err = startPinned(m, release, func() error { called = true; return nil }); err == nil || called {
		t.Fatal("changed cache reached process creation")
	}
}
