package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return string(h.Sum(nil)), err
}

func installedDigest(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("拒绝覆盖 %s", path)
	}
	return digest(path)
}

func sameFile(a, b string) bool {
	x, err := digest(a)
	if err != nil {
		return false
	}
	y, err := digest(b)
	return err == nil && x == y
}

// Include worktree changes without copying the user's PiG settings or Git data.
func snapshot(root, work string) error {
	if err := os.Mkdir(work, 0700); err != nil {
		return err
	}
	files, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range files {
		name := entry.Name()
		src, dest := filepath.Join(root, name), filepath.Join(work, name)
		switch name {
		case "internal", "integration", "packaging":
			if err := os.CopyFS(dest, os.DirFS(src)); err != nil {
				return err
			}
		case "go.mod", "go.sum", "README.md", "mise.toml":
			if err := copyFile(src, dest); err != nil {
				return err
			}
		default:
			if strings.HasSuffix(name, ".go") {
				if err := copyFile(src, dest); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Stage renames on the destination filesystem. The global installer runs last
// and already backs up the executable before its own atomic replacement.
func publish(root, work string, install func() error) (err error) {
	release, err := os.ReadDir(filepath.Join(work, "dist"))
	if err != nil {
		return err
	}
	dist := filepath.Join(root, "dist")
	if err := os.Mkdir(dist, 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if stat, e := os.Lstat(dist); e != nil || !stat.IsDir() {
		return fmt.Errorf("dist 必须是普通目录")
	}
	tmp, err := os.MkdirTemp(root, ".devflow-publish-*")
	if err != nil {
		return err
	}
	type change struct{ path, original string }
	var changed []change
	defer func() {
		var failed error
		if err != nil {
			for i := len(changed) - 1; i >= 0; i-- {
				file := changed[i]
				if file.original != "" {
					failed = errors.Join(failed, os.Rename(file.original, file.path))
				} else {
					failed = errors.Join(failed, os.Remove(file.path))
				}
			}
		}
		if failed != nil {
			err = errors.Join(err, fmt.Errorf("部分文件回滚失败，已保留 %s：%w", tmp, failed))
			return
		}
		os.RemoveAll(tmp)
	}()
	names := []string{"go.mod", "go.sum"}
	for _, entry := range release {
		names = append(names, filepath.Join("dist", entry.Name()))
	}
	for _, name := range names {
		src, dest := filepath.Join(work, name), filepath.Join(root, name)
		item := change{path: dest}
		if info, e := os.Lstat(dest); e == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("拒绝覆盖 %s", dest)
			}
			if sameFile(src, dest) {
				continue
			}
			item.original = filepath.Join(tmp, filepath.Base(name)+".bak")
			if err := os.Link(dest, item.original); err != nil {
				return err
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		next := filepath.Join(tmp, filepath.Base(name))
		if err := copyFile(src, next); err != nil {
			return err
		}
		if err := os.Rename(next, dest); err != nil {
			return err
		}
		changed = append(changed, item)
	}
	return install()
}
