package policy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func RemoteContains(prefix, name string) bool {
	prefix = path.Clean(prefix)
	return name == prefix || strings.HasPrefix(name, strings.TrimSuffix(prefix, "/")+"/")
}

func LocalContains(prefix, name string) bool {
	rel, err := filepath.Rel(prefix, name)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// CanonicalLocal also handles a destination that is about to be created. A
// dangling symlink is an error, not a missing destination.
func CanonicalLocal(name string) (string, error) {
	name, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(name)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if st, statErr := os.Lstat(name); statErr == nil && st.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("dangling symlink: %s", name)
		}
		parent := filepath.Dir(name)
		if parent == name {
			return "", err
		}
		missing = append(missing, filepath.Base(name))
		name = parent
	}
}

// LocalPath checks a requested path against the canonical transfer roots.
func LocalPath(name string, roots []string) (root, relative string, err error) {
	resolved, err := CanonicalLocal(name)
	if err != nil {
		return "", "", Fail("path_denied", "cannot resolve local path: %v", err)
	}
	for _, base := range roots {
		if LocalContains(base, resolved) {
			rel, err := filepath.Rel(base, resolved)
			return base, rel, err
		}
	}
	return "", "", Fail("path_denied", "local path outside allowed prefixes: %s", name)
}
