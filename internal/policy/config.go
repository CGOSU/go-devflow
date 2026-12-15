// Package policy narrows the active PiG model and tool selection per role.
package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/roles"
	"devflow/internal/sol"
)

const Filename = ".devflow.json"

type Profile struct {
	Model    string   `json:"model,omitempty"`
	Thinking string   `json:"thinking,omitempty"`
	Tools    []string `json:"tools"`
}

type Config struct {
	RoutingModel string                 `json:"routingModel,omitempty"`
	Sol          *sol.Config            `json:"sol,omitempty"`
	Version      int                    `json:"version"`
	Model        string                 `json:"model,omitempty"`
	Persist      bool                   `json:"persist"`
	Roles        map[roles.Role]Profile `json:"roles"`
}

func Defaults() Config {
	r := []string{"read", "grep", "find", "ls"}
	return Config{Version: 1, Roles: map[roles.Role]Profile{
		roles.Architect: {Tools: slices.Clone(r)},
		roles.Developer: {Tools: slices.Clone(r)},
		roles.Docs:      {Tools: slices.Clone(r)},
	}}
}

// Init creates a project configuration without overwriting existing permissions.
func Init(dir string) error {
	c := Defaults()
	c.Persist = true
	c.Sol = sol.Defaults()
	for key, p := range c.Roles {
		p.Thinking = "auto"
		p.Tools = append(p.Tools, "codemode")
		if key != roles.Architect {
			p.Tools = append(p.Tools, "edit", "write", "bash")
		}
		c.Roles[key] = p
	}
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
	var c Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, err
	}
	if dec.Decode(&struct{}{}) != io.EOF || c.Version != 1 || len(c.Roles) != 3 {
		return c, errors.New("需要版本 1 的配置和三个角色")
	}
	if c.Sol != nil {
		if err := c.Sol.Validate(); err != nil {
			return c, err
		}
	}
	for r, p := range c.Roles {
		if r.Instruction() == "" {
			return c, fmt.Errorf("未知角色 %q", r)
		}
		if !slices.Contains([]string{"", "auto", "off", "minimal", "low", "medium", "high", "xhigh", "max"}, p.Thinking) {
			return c, fmt.Errorf("无效推理等级 %q", p.Thinking)
		}
		for _, tool := range p.Tools {
			if !Allowed(r, tool) {
				return c, fmt.Errorf("%s 不允许工具 %s", r, tool)
			}
		}
	}
	models := []string{c.Model, c.Roles[roles.Developer].Model, c.Roles[roles.Docs].Model, c.Roles[roles.Architect].Model}
	if c.RoutingModel != "off" {
		models = append(models, c.RoutingModel)
	}
	for _, model := range models {
		if model == "" {
			continue
		}
		provider, id, _ := strings.Cut(model, "/")
		if provider == "" || id == "" {
			return c, fmt.Errorf("模型应为 provider/model，收到 %q", model)
		}
	}
	return c, nil
}

// Keep the version-1 fingerprint of existing projects. Non-persistent
// sessions without explicit settings retain the original read-only surface.
func (c Config) Efficiency() sol.Config {
	if c.Sol != nil {
		return *c.Sol
	}
	if c.Persist {
		return *sol.Defaults()
	}
	return sol.Config{}
}

func (c Config) Fingerprint() string {
	b, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func Allowed(r roles.Role, t string) bool {
	if r.Instruction() == "" {
		return false
	}
	switch t {
	case "read", "grep", "find", "ls":
		return true
	case "edit", "write", "bash":
		return r != roles.Architect
	case "codemode":
		return true
	default:
		return r == roles.Developer && strings.HasPrefix(t, "mcp__") && !strings.ContainsAny(t, "*?, ") && len(strings.Split(t, "__")) == 3
	}
}

func (c Config) Resolve(r roles.Role, active []string, provider, model, level string) Profile {
	p := c.Roles[r]
	p.Tools = slices.DeleteFunc(slices.Clone(p.Tools), func(tool string) bool { return !Allowed(r, tool) || !slices.Contains(active, tool) })
	slices.Sort(p.Tools)
	p.Tools = slices.Compact(p.Tools)
	if c.Model != "" {
		p.Model = c.Model
	}
	if p.Model == "" {
		p.Model = provider + "/" + model
	}
	if p.Thinking == "" {
		p.Thinking = level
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
