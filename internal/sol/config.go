// Package sol implements role-local efficiency decisions without owning an
// agent loop. PiG owns the transcript, context edits and compaction.
package sol

import (
	"errors"
	"strings"
)

type Config struct {
	ObservationPack bool     `json:"observationPack"`
	Excluded        []string `json:"observationPackExcludedTools,omitempty"`
	ActionFusion    bool     `json:"actionFusion"`
	Reducer         bool     `json:"evidencePreservingReducer"`
	ReducerModel    string   `json:"reducerModel,omitempty"`
	Compact         bool     `json:"onlineContextCompact"`
	Ratio           *float64 `json:"cacheWriteReadRatio,omitempty"`
}

func Defaults() *Config {
	return &Config{ObservationPack: true, ActionFusion: true, Reducer: true, Compact: true}
}

func (c Config) Validate() error {
	if c.Ratio != nil && *c.Ratio < 0 {
		return errors.New("cacheWriteReadRatio 不能为负")
	}
	if c.ReducerModel != "" {
		provider, id, _ := strings.Cut(c.ReducerModel, "/")
		if strings.TrimSpace(provider) == "" || strings.TrimSpace(id) == "" {
			return errors.New("reducerModel 应为 provider/model")
		}
	}
	for _, name := range c.Excluded {
		if strings.TrimSpace(name) == "" {
			return errors.New("排除工具名不能为空")
		}
	}
	return nil
}

func (c Config) RatioValue() float64 {
	if c.Ratio == nil {
		return 12.5
	}
	return *c.Ratio
}
