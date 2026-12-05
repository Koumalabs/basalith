package system_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/basalith/basalith/internal/system"
)

func noTmp(t *testing.T, dir string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temporary file left behind: %s", e.Name())
		}
	}
}

func TestFiles_WriteAtomicAndPerm(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/etc/x", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Write("/etc/x/a.conf", []byte("one"), 0o640, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Write("/etc/x/a.conf", []byte("two"), 0o640, "", ""); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(root, "etc/x/a.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o640 {
		t.Errorf("permissions = %o", st.Mode().Perm())
	}
	b, _ := f.Read("/etc/x/a.conf")
	if string(b) != "two" {
		t.Errorf("content = %q", b)
	}
	noTmp(t, filepath.Join(root, "etc/x"))

	// Read-only folder: failure, nothing remains.
	ro := filepath.Join(root, "etc/ro")
	if err := f.MkdirAll("/etc/ro", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if os.Geteuid() != 0 {
		if err := f.Write("/etc/ro/b.conf", []byte("x"), 0o640, "", ""); err == nil {
			t.Error("error expected on a read-only folder")
		}
	}
	noTmp(t, ro)
	if _, err := os.Stat(filepath.Join(ro, "b.conf")); err == nil {
		t.Error("the target file must not exist")
	}
}

func TestFiles_RelativePathRejectedWithRoot(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	if err := f.Write("relative/a", nil, 0o600, "", ""); err == nil {
		t.Error("relative path accepted")
	}
}

func TestFiles_UnknownOwnerWithoutRoot(t *testing.T) {
	dir := t.TempDir()
	err := system.Files{}.Write(filepath.Join(dir, "a"), []byte("x"), 0o600, "nonexistent-basalith-xyz", "")
	if err == nil || !strings.Contains(err.Error(), "nonexistent-basalith-xyz") {
		t.Errorf("error naming the user expected: %v", err)
	}
	noTmp(t, dir)
}

func TestFiles_RemoveMissingOK(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	if err := f.Remove("/absent"); err != nil {
		t.Error(err)
	}
}

func TestFiles_RenameUnderRoot(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := os.MkdirAll(filepath.Join(root, "a/b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a/x"), []byte("v"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.Rename("/a/x", "/a/b/y"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "a/b/y")); err != nil || string(got) != "v" {
		t.Fatalf("content %q, error %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(root, "a/x")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the old name must disappear: %v", err)
	}
	if err := f.Rename("a/b/y", "/a/z"); err == nil {
		t.Fatal("relative path refused with Root")
	}
}

func TestFiles_Readlink(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "proc/7"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/sbin/sshd", filepath.Join(root, "proc/7/exe")); err != nil {
		t.Fatal(err)
	}
	got, err := system.Files{Root: root}.Readlink("/proc/7/exe")
	if err != nil || got != "/usr/sbin/sshd" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := (system.Files{Root: root}).Readlink("/proc/8/exe"); err == nil {
		t.Error("error expected")
	}
}

func TestFiles_LinkTarget(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := os.MkdirAll(filepath.Join(root, "etc/a"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"etc/a/abs": filepath.Join(root, "srv/x"), // absolute under Root
		"etc/a/rel": "../b/y",                     // relative to the link's folder
		"etc/a/out": "/outside/root",              // outside Root
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	for p, want := range map[string]string{"/etc/a/abs": "/srv/x", "/etc/a/rel": "/etc/b/y"} {
		if got, err := f.LinkTarget(p); err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", p, got, err, want)
		}
	}
	if _, err := f.LinkTarget("/etc/a/out"); err == nil {
		t.Error("error expected outside Root")
	}
}

func TestFiles_MkdirAllKeepsSetgid(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/etc/a/aliases", 0o755|os.ModeSetgid, "", ""); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(root, "etc/a/aliases"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode()&os.ModeSetgid == 0 || st.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, setgid and 0755 expected", st.Mode())
	}
	// A second call (existing folder, umask 022) keeps the bit.
	if err := f.MkdirAll("/etc/a/aliases", 0o775|os.ModeSetgid, "", ""); err != nil {
		t.Fatal(err)
	}
	st, _ = os.Stat(filepath.Join(root, "etc/a/aliases"))
	if st.Mode()&os.ModeSetgid == 0 || st.Mode().Perm() != 0o775 {
		t.Errorf("mode = %v, setgid and 0775 expected", st.Mode())
	}
}

func TestFiles_CreateExclusive(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/var/b", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	w, err := f.Create("/var/b/x.partial", 0o640, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.WriteString("ok"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(root, "var/b/x.partial"))
	if err != nil {
		t.Fatalf("the file must be under Root: %v", err)
	}
	if st.Mode().Perm() != 0o640 {
		t.Errorf("permissions = %o", st.Mode().Perm())
	}
	if _, err := f.Create("/var/b/x.partial", 0o640, "", ""); !errors.Is(err, fs.ErrExist) {
		t.Errorf("fs.ErrExist expected, got %v", err)
	}
}

func TestFiles_MkdirAllRefusesSymlinkFinal(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "var"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "var/b")); err != nil {
		t.Fatal(err)
	}
	f := system.Files{Root: root}
	if err := f.MkdirAll("/var/b", 0o2770, "", ""); err == nil {
		t.Fatal("error expected: the last element is a symbolic link")
	}
	st, _ := os.Stat(outside)
	if st.Mode().Perm() != 0o700 || st.Mode()&os.ModeSetgid != 0 {
		t.Errorf("the link target was modified: %v", st.Mode())
	}
}

func TestFiles_CreateRefusesSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "p")); err != nil {
		t.Fatal(err)
	}
	if _, err := (system.Files{Root: root}).Create("/p", 0o640, "", ""); err == nil {
		t.Fatal("error expected")
	}
	st, _ := os.Stat(outside)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("target modified: %v", st.Mode())
	}
}

// No chown/chmod by path must remain in Files: only a
// descriptor opened without following links is safe against a link slipped between
// the creation and the call.
func TestFiles_NoPathBasedChownChmod(t *testing.T) {
	src, err := os.ReadFile("files.go")
	if err != nil {
		t.Fatal(err)
	}
	if re := regexp.MustCompile(`\bos\.(Chown|Chmod|Lchown)\(`); re.Match(src) {
		t.Errorf("files.go contains a %s by path", re.Find(src))
	}
}

func TestFiles_OpenLock(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	a, err := f.OpenLock("/l", 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := f.OpenLock("/l", 0o600)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
}

func TestFiles_EnsureFile(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/var/x", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "var/x/a.log")
	if err := f.EnsureFile("/var/x/a.log", 0o660, "", ""); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() != 0 || st.Mode().Perm() != 0o660 {
		t.Fatalf("empty file created with 0660 expected: %v %v", st, err)
	}
	// Existing: content kept, permissions reset.
	if err := os.WriteFile(p, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.EnsureFile("/var/x/a.log", 0o660, "", ""); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	st, _ = os.Stat(p)
	if string(b) != "kept" || st.Mode().Perm() != 0o660 {
		t.Fatalf("content kept and permissions reset expected: %q %v", b, st.Mode())
	}
	noTmp(t, filepath.Dir(p))
}

func TestFiles_EnsureFileRefusesSymlinkAndNonRegular(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/var/x", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "var/x/l.log")); err != nil {
		t.Fatal(err)
	}
	if err := f.EnsureFile("/var/x/l.log", 0o660, "", ""); err == nil {
		t.Fatal("a symbolic link must be refused")
	}
	if st, _ := os.Stat(target); st.Mode().Perm() != 0o600 {
		t.Fatal("the link target must not be modified")
	}
	if err := os.Mkdir(filepath.Join(root, "var/x/d.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.EnsureFile("/var/x/d.log", 0o660, "", ""); err == nil {
		t.Fatal("a folder must be refused")
	}
}

func TestFiles_EnsureFileRefusesHardLink(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/var/x", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(root, "other")
	if err := os.WriteFile(other, []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, filepath.Join(root, "var/x/h.log")); err != nil {
		t.Fatal(err)
	}
	if err := f.EnsureFile("/var/x/h.log", 0o660, "", ""); err == nil {
		t.Fatal("a file with several hard links must be refused")
	}
	if st, _ := os.Stat(other); st.Mode().Perm() != 0o600 {
		t.Fatal("the permissions must not be changed")
	}
}

func TestFiles_RemoveAllReadDirSize(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/var/d/sub", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Write("/var/d/sub/a", []byte("12345"), 0o600, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Write("/var/d/b", []byte("123"), 0o600, "", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := f.Size("/var/d"); err != nil || n != 8 {
		t.Errorf("Size = %d, %v", n, err)
	}
	if names, err := f.ReadDir("/var/d"); err != nil || len(names) != 2 {
		t.Errorf("ReadDir = %v, %v", names, err)
	}
	if err := f.RemoveAll("/var/d"); err != nil {
		t.Fatal(err)
	}
	if err := f.RemoveAll("/var/d"); err != nil {
		t.Errorf("RemoveAll of a missing path: %v", err)
	}
	if names, err := f.ReadDir("/var/d"); err != nil || len(names) != 0 {
		t.Errorf("ReadDir absent = %v, %v", names, err)
	}
	if n, err := f.Size("/var/d"); err != nil || n != 0 {
		t.Errorf("Size absent = %d, %v", n, err)
	}
}

func TestFiles_ReadTrusted(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := os.MkdirAll(filepath.Join(root, "v"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "v/ok")
	if err := os.WriteFile(p, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := f.ReadTrusted("/v/ok", 0o600); err != nil || string(b) != "secret" {
		t.Errorf("correct file: %q, %v", b, err)
	}
	if _, err := f.ReadTrusted("/v/absent", 0o600); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("absent: %v", err)
	}
	if err := os.Symlink(p, filepath.Join(root, "v/link")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadTrusted("/v/link", 0o600); err == nil {
		t.Error("symbolic link accepted")
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadTrusted("/v/ok", 0o600); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Errorf("too wide permissions accepted: %v", err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p, filepath.Join(root, "v/hard")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ReadTrusted("/v/ok", 0o600); err == nil || !strings.Contains(err.Error(), "hard links") {
		t.Errorf("hard link accepted: %v", err)
	}
}
