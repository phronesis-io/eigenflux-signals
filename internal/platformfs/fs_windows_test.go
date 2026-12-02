package platformfs

import (
	"fmt"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

func TestWindowsStateDACLIsPrivateAndInherited(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "context.json")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, file} {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}

		acl, _, err := sd.DACL()
		if err != nil || acl == nil || acl.AceCount != 2 {
			t.Fatal("unexpected ACE count", acl, err)
		}
		allowedUser, allowedSystem := false, false
		for i := uint32(0); i < uint32(acl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err = windows.GetAce(acl, i, &ace); err != nil {
				t.Fatal(err)
			}
			if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
				t.Fatal("unexpected ACE type")
			}
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			switch {
			case sid.Equals(user.User.Sid):
				allowedUser = true
			case sid.IsWellKnown(windows.WinLocalSystemSid):
				allowedSystem = true
			default:
				t.Fatal("unexpected principal", sid.String())
			}
		}
		if !allowedUser || !allowedSystem {
			t.Fatal("missing private ACL principal")
		}

	}
}

func TestWindowsSharingViolationKeepsPreviousSnapshot(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "state.json")
	src := filepath.Join(dir, "next.json")
	os.WriteFile(dst, []byte("old"), 0600)
	os.WriteFile(src, []byte("new"), 0600)
	name, _ := windows.UTF16PtrFromString(dst)
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if handle != windows.InvalidHandle {
			windows.CloseHandle(handle)
		}
	}()
	if err = Replace(src, dst); err == nil {
		t.Fatal("replaced a delete-locked snapshot")
	}
	raw, _ := os.ReadFile(dst)
	if string(raw) != "old" {
		t.Fatal("previous snapshot lost")
	}
	windows.CloseHandle(handle)
	handle = windows.InvalidHandle
	if err = Replace(src, dst); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(dst)
	if string(raw) != "new" {
		t.Fatal("replacement missing")
	}
}

func TestExistingBroadFileACLIsRejectedAfterParentProtection(t *testing.T) {
	for _, protected := range []bool{false, true} {
		t.Run(fmt.Sprint(protected), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "restored")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "cached.runtime.exe")
			if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
				t.Fatal(err)
			}
			descriptor, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)")
			if err != nil {
				t.Fatal(err)
			}
			acl, _, err := descriptor.DACL()
			if err != nil {
				t.Fatal(err)
			}
			flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
			if protected {
				flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
			}
			if err = windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT, flags, nil, nil, acl, nil); err != nil {
				t.Fatal(err)
			}
			if err = PrivateDir(dir); err != nil {
				t.Fatal(err)
			}
			if f, err := OpenPrivate(file); err == nil {
				f.Close()
				t.Fatal("insecure restored file was trusted")
			}
			// A new managed file inherits the restricted parent and remains readable.
			fresh := filepath.Join(dir, "fresh.json")
			if err = os.WriteFile(fresh, []byte("safe"), 0600); err != nil {
				t.Fatal(err)
			}
			f, err := OpenPrivate(fresh)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			value, err := io.ReadAll(f)
			if err != nil || string(value) != "safe" {
				t.Fatal(string(value), err)
			}
		})
	}
}

func TestPrivateHandlePinsAgainstConcurrentWriters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := PrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "core.exe")
	if err := os.WriteFile(path, []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := OpenPrivate(path)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(path)
	writer, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err == nil {
		windows.CloseHandle(writer)
		file.Close()
		t.Fatal("writer opened while validated handle was pinned")
	}
	file.Close()
	writer, err = windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := OpenPrivate(path); err == nil {
		f.Close()
		windows.CloseHandle(writer)
		t.Fatal("pre-existing writer was not excluded")
	}
	windows.CloseHandle(writer)
}
