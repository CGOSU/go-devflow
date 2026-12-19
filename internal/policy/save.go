package policy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// SaveRoles commits role model/thinking and workflowMode edits atomically.
func SaveRoles(dir, fingerprint string, draft Config) error {
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer folder.Close()
	if err = syscall.Flock(int(folder.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(folder.Fd()), syscall.LOCK_UN)
	path := filepath.Join(dir, Filename)
	st, err := os.Lstat(path)
	create := errors.Is(err, os.ErrNotExist)
	if err != nil && !create {
		return err
	}
	current, err := Load(dir)
	if err != nil {
		return err
	}
	if current.Fingerprint() != fingerprint {
		return errors.New("项目配置已变化，请重新打开角色页")
	}
	current.Version = SchemaV2
	if draft.WorkflowMode != "" {
		current.WorkflowMode = draft.Mode()
	}
	for r, profile := range current.Roles {
		next, ok := draft.Roles[r]
		if !ok {
			return errors.New("缺少角色配置")
		}
		profile.Model, profile.Thinking = next.Model, next.Thinking
		current.Roles[r] = profile
	}
	b, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if len(b) > 64<<10 {
		return errors.New("项目配置不能超过 64 KiB")
	}
	if _, err = decode(b); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".devflow-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if !create {
		err = tmp.Chmod(st.Mode().Perm())
	}
	if err == nil {
		_, err = tmp.Write(b)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if create {
		return os.Link(tmp.Name(), path)
	}
	return os.Rename(tmp.Name(), path)
}
