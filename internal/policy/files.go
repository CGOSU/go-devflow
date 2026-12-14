package policy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"devflow/internal/roles"
)

var ErrPath = errors.New("路径超出角色的写入范围")

// Validate the exact path passed to PiG, including every existing parent.
// This is a role boundary for trusted projects, not an OS sandbox.
func Target(cwd string, r roles.Role, name string) (string, error) {
	if r != roles.Developer && r != roles.Docs {
		return "", ErrPath
	}
	if filepath.IsAbs(name) {
		var err error
		name, err = filepath.Rel(cwd, name)
		if err != nil {
			return "", ErrPath
		}
	}
	if !filepath.IsLocal(name) || name != filepath.Clean(name) || strings.ContainsAny(name, "\x00\r\n") || strings.HasPrefix(name, "~") || strings.HasPrefix(name, "@") {
		return "", ErrPath
	}
	if r == roles.Docs {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".md", ".mdx", ".rst", ".txt", ".adoc":
		default:
			return "", ErrPath
		}
	}
	path := cwd
	parts := strings.Split(name, string(filepath.Separator))
	for i, part := range parts {
		if strings.HasPrefix(part, ".") || strings.EqualFold(part, "AGENTS.md") || strings.EqualFold(part, "CLAUDE.md") {
			return "", ErrPath
		}
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && info.Mode().IsRegular() && st.Nlink > 1 {
			return "", ErrPath
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", ErrPath
		}
		if i < len(parts)-1 && !info.IsDir() || i == len(parts)-1 && !info.Mode().IsRegular() {
			return "", ErrPath
		}
	}
	return path, nil
}
