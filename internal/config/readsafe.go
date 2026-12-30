package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ReadSafe reads a file of at most max bytes that only the user (or root) can have written: links
// are followed first, then the owner and the permissions of the file and of its folder are checked,
// on the file that is read. An absent file is os.ErrNotExist.
func ReadSafe(path string, max int64, what string) ([]byte, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{filepath.Dir(path), filepath.Dir(real)} { // a link's, and its target's
		dst, err := os.Stat(dir)
		if err != nil {
			return nil, err
		}
		if err := ownedSafe(dir, dst, "the folder of "+what); err != nil {
			return nil, err
		}
	}
	lst, err := os.Lstat(real) // before opening it: a pipe would block
	if err != nil {
		return nil, err
	}
	if !lst.Mode().IsRegular() {
		return nil, fmt.Errorf("%s %s is not a regular file: refused", what, path)
	}
	f, err := os.Open(real)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(st, lst) {
		return nil, fmt.Errorf("%s %s changed while it was checked: refused", what, path)
	}
	if err := ownedSafe(real, st, what); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s %s is larger than %d bytes: refused", what, path, max)
	}
	return data, nil
}
