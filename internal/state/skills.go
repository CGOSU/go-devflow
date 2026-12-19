// Package state persists per-project local skill review baselines.
package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type SkillBaseline struct {
	Version int               `json:"version"`
	Entries map[string]string `json:"entries"`
}

func stateDir(cwd string) (string, error) {
	base := os.Getenv("DEVFLOW_STATE_DIR")
	if base != "" {
		if !filepath.IsAbs(base) {
			return "", errors.New("DEVFLOW_STATE_DIR 须为绝对路径")
		}
	} else {
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(dir, "devflow", "state")
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(base, hex.EncodeToString(sum[:12])), nil
}

func PreviousSkills(cwd string) (map[string]string, error) {
	dir, err := stateDir(cwd)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "skills.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var data SkillBaseline
	if json.Unmarshal(b, &data) != nil || data.Version != 1 || data.Entries == nil {
		return nil, errors.New("技能基准不可读，请先核对已有记录")
	}
	return data.Entries, nil
}

func SaveSkills(cwd string, items map[string]string) error {
	dir, err := stateDir(cwd)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".skills-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(SkillBaseline{Version: 1, Entries: items})
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, "skills.json"))
}
