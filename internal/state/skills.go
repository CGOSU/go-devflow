package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type SkillBaseline struct {
	Version int
	Entries map[string]string
}

func PreviousSkills(cwd string) (map[string]string, error) {
	s, err := location(cwd)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(s.Dir, "skills.json"))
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
	s, err := Open(cwd)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.Dir, ".skills-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(SkillBaseline{1, items})
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(s.Dir, "skills.json"))
}
