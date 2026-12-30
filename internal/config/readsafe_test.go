//go:build !windows

package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestReadSafe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	path := filepath.Join(dir, "f")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(dir, 0o700))
	refused := func(path, why string) {
		t.Helper()
		if _, err := ReadSafe(path, 4, "the file"); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("got %v, want %q", err, why)
		}
	}
	if _, err := ReadSafe(path, 4, "the file"); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	must(os.WriteFile(path, []byte("1234"), 0o600))
	links := filepath.Join(t.TempDir(), "links")
	must(os.Mkdir(links, 0o700))
	link := filepath.Join(links, "link")
	must(os.Symlink(path, link))
	for _, p := range []string{path, link} {
		if data, err := ReadSafe(p, 4, "the file"); err != nil || string(data) != "1234" {
			t.Errorf("%s: %q %v", p, data, err)
		}
	}
	must(os.Chmod(path, 0o620))
	refused(path, "written by other users")
	must(os.Chmod(path, 0o600))
	must(os.Chmod(dir, 0o770))
	refused(path, "the folder of the file")
	refused(link, "the folder of the file") // the folder of what the link names
	must(os.Chmod(dir, 0o700))
	must(os.Chmod(links, 0o777))
	refused(link, "the folder of the file") // a link that others can change
	sub := filepath.Join(dir, "sub")
	must(os.Mkdir(sub, 0o700))
	refused(sub, "not a regular file")
	must(os.WriteFile(path, []byte("12345"), 0o600))
	refused(path, "larger")
	pipe := filepath.Join(dir, "pipe")
	must(syscall.Mkfifo(pipe, 0o600))
	refused(pipe, "not a regular file")

	old := fileOwner
	defer func() { fileOwner = old }()
	fileOwner = func(st os.FileInfo) int {
		if st.IsDir() {
			return os.Geteuid()
		}
		return os.Geteuid() + 1
	}
	refused(path, "belongs to another user")
}
