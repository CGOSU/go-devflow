// Package policy manages DevFlow project configuration and single-session role boundaries.
package policy

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/roles"
)

const (
	Filename     = ".devflow.json"
	SchemaV2     = 2
	WorkflowAuto = "auto"
	WorkflowOn   = "on"
	WorkflowOff  = "off"
)

type Profile struct {
	Model    string `json:"model,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}

type Config struct {
	Version         int                    `json:"version"`
	WorkflowMode    string                 `json:"workflowMode,omitempty"`
	Model           string                 `json:"model,omitempty"`
	ObservationPack *bool                  `json:"observationPack,omitempty"`
	Roles           map[roles.Role]Profile `json:"roles"`
}

func Defaults() Config {
	pack := true
	return Config{
		Version:         SchemaV2,
		WorkflowMode:    WorkflowAuto,
		ObservationPack: &pack,
		Roles: map[roles.Role]Profile{
			roles.Architect: {Thinking: "auto"},
			roles.Developer: {Thinking: "auto"},
			roles.Docs:      {Thinking: "auto"},
		},
	}
}

func (c Config) Mode() string {
	switch c.WorkflowMode {
	case WorkflowOn, WorkflowOff, WorkflowAuto:
		return c.WorkflowMode
	default:
		return WorkflowAuto
	}
}

func (c Config) PreviewEnabled() bool {
	if c.ObservationPack == nil {
		return true
	}
	return *c.ObservationPack
}

// Init creates a version 2 .devflow.json without overwriting an existing file.
func Init(dir string) error {
	c := Defaults()
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, Filename), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func Load(dir string) (Config, error) {
	path := filepath.Join(dir, Filename)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), nil
	}
	if err != nil {
		return Config{}, err
	}
	if !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return Config{}, errors.New("配置须为不超过 64 KiB 的普通文件")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return decode(b)
}

func decode(b []byte) (Config, error) {
	var raw struct {
		Version         int    `json:"version"`
		WorkflowMode    string `json:"workflowMode"`
		Model           string `json:"model"`
		ObservationPack *bool  `json:"observationPack"`
		Sol             *struct {
			ObservationPack *bool `json:"observationPack"`
		} `json:"sol"`
		Roles map[string]struct {
			Model    string `json:"model"`
			Thinking string `json:"thinking"`
		} `json:"roles"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return Config{}, err
	}
	if raw.Version != 1 && raw.Version != SchemaV2 {
		return Config{}, fmt.Errorf("不支持的配置版本 %d（需要 1 或 2）", raw.Version)
	}
	c := Defaults()
	if raw.WorkflowMode != "" {
		if !slices.Contains([]string{WorkflowAuto, WorkflowOn, WorkflowOff}, raw.WorkflowMode) {
			return Config{}, fmt.Errorf("无效工作流策略 %q", raw.WorkflowMode)
		}
		c.WorkflowMode = raw.WorkflowMode
	}
	if raw.ObservationPack != nil {
		v := *raw.ObservationPack
		c.ObservationPack = &v
	} else if raw.Sol != nil && raw.Sol.ObservationPack != nil {
		v := *raw.Sol.ObservationPack
		c.ObservationPack = &v
	}
	c.Model = strings.TrimSpace(raw.Model)
	if c.Model != "" {
		if err := validateModelSpec(c.Model); err != nil {
			return Config{}, err
		}
	}
	for name, p := range raw.Roles {
		r, ok := roles.Parse(name)
		if !ok {
			return Config{}, fmt.Errorf("未知角色 %q", name)
		}
		if p.Model != "" {
			if err := validateModelSpec(p.Model); err != nil {
				return Config{}, err
			}
		}
		if !slices.Contains([]string{"", "auto", "off", "minimal", "low", "medium", "high", "xhigh", "max"}, p.Thinking) {
			return Config{}, fmt.Errorf("无效推理等级 %q", p.Thinking)
		}
		c.Roles[r] = Profile{Model: p.Model, Thinking: p.Thinking}
	}
	return c, nil
}

func validateModelSpec(spec string) error {
	provider, id, ok := strings.Cut(spec, "/")
	if !ok || provider == "" || id == "" {
		return fmt.Errorf("模型应为 provider/model，收到 %q", spec)
	}
	return nil
}

func (c Config) Fingerprint() string {
	b, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (c Config) Resolve(r roles.Role, hostProvider, hostModel, hostThinking string) Profile {
	p := c.Roles[r]
	if c.Model != "" {
		p.Model = c.Model
	}
	if p.Model == "" && hostProvider != "" && hostModel != "" {
		p.Model = hostProvider + "/" + hostModel
	}
	if p.Thinking == "" {
		p.Thinking = hostThinking
	}
	return p
}

func Effort(r roles.Role, setting, task string) string {
	if setting != "auto" {
		return setting
	}
	switch r {
	case roles.Architect:
		return "high"
	case roles.Docs:
		return "low"
	}
	if FastPath(task) {
		return "low"
	}
	t := strings.ToLower(task)
	if strings.Contains(t, "重构") || strings.Contains(t, "refactor") || strings.Contains(t, "并发") || len([]rune(t)) > 400 {
		return "high"
	}
	return "medium"
}

func FastPath(task string) bool {
	if len([]rune(task)) > 100 || strings.ContainsAny(task, "\r\n") {
		return false
	}
	for _, s := range []string{"行为", "测试", "交互", "布局", "视觉", "样式", "接口", "重构", "权限", "数据库", "校验", "逻辑", "配置", "无障碍", "流程"} {
		if strings.Contains(task, s) {
			return false
		}
	}
	for _, s := range []string{"文案", "错别字", "拼写", "展示常量", "机械改名"} {
		if strings.Contains(task, s) {
			return true
		}
	}
	return false
}
