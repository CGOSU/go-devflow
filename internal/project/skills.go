package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"devflow/internal/roles"
)

type Resource struct {
	ID, Kind, Language, Dependency, Source string
	Names                                  []string
	Required                               bool
}
type Catalog struct {
	Version   int
	Resources []Resource
}
type Skill struct{ Name, Description, Path, Source, Hash string }
type Inventory struct {
	Project
	Skills    []Skill
	Guide     string
	GuideHash string
	Catalog   Catalog
	Problem   string
}

func (r Resource) Matches(p Project) bool {
	return (r.Language == "" || slices.Contains(p.Languages, r.Language)) && (r.Dependency == "" || p.Dependencies[r.Dependency])
}
func (r Resource) Contains(name string) bool {
	for _, pat := range r.Names {
		if name == pat || strings.HasSuffix(pat, "*") && strings.HasPrefix(name, strings.TrimSuffix(pat, "*")) {
			return true
		}
	}
	return false
}

var skillName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,119}$`)

func LoadCatalog(dir string) (Catalog, error) {
	var c Catalog
	b, err := Read(dir, "references/catalog.json", 512<<10)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Version != 1 || len(c.Resources) == 0 || len(c.Resources) > 512 {
		return Catalog{}, errors.New("skill-config 清单缺失或格式错误")
	}
	ids := map[string]bool{}
	for _, r := range c.Resources {
		if !skillName.MatchString(r.ID) || ids[r.ID] || !slices.Contains([]string{"skill", "extension"}, r.Kind) || !slices.Contains([]string{"", "go", "ts-js", "rust"}, r.Language) || (!strings.HasPrefix(r.Source, "git:") && !strings.HasPrefix(r.Source, "npm:")) || strings.ContainsAny(r.Source, "\n\r\t ") || r.Kind == "skill" && len(r.Names) == 0 {
			return Catalog{}, errors.New("skill-config 清单条目无效或重复")
		}
		for _, name := range r.Names {
			if !skillName.MatchString(strings.TrimSuffix(name, "*")) {
				return Catalog{}, errors.New("无效 Skill 名称")
			}
		}
		ids[r.ID] = true
	}
	return c, nil
}

func LocalSkill(root, file, source string) (Skill, bool) {
	b, err := Read(root, file, 256<<10)
	if err != nil {
		return Skill{}, false
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	header, ok := strings.CutPrefix(text, "---\n")
	header, _, end := strings.Cut(header, "\n---")
	if !ok || !end {
		return Skill{}, false
	}
	s := Skill{Path: filepath.Join(root, file), Source: source, Hash: Digest(b)}
	for line := range strings.SplitSeq(header, "\n") {
		key, val, _ := strings.Cut(line, ":")
		val = strings.Trim(strings.TrimSpace(val), "'\"")
		switch key {
		case "name":
			s.Name = val
		case "description":
			s.Description = val
		case "disable-model-invocation":
			if val != "false" {
				return Skill{}, false
			}
		}
	}
	if len(s.Description) > 200 {
		s.Description = string([]rune(s.Description)[:min(100, len([]rune(s.Description)))]) + "…"
	}
	return s, skillName.MatchString(s.Name)
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)

func Discover(cwd string, host []Skill, enabled bool) Inventory {
	inv := Inventory{Project: Inspect(cwd)}
	if !enabled {
		inv.Problem = "已关闭技能"
		return inv
	}
	seen := map[string]int{}
	var configs []settings
	add := func(s Skill) {
		if s.Name == "pi-init-role-routing" || !skillName.MatchString(s.Name) || !skillEnabled(s.Path, configs) {
			return
		}
		if i, ok := seen[s.Name]; ok {
			// Preserve the actual package label when PiG has registered our file.
			if inv.Skills[i].Path == s.Path && inv.Skills[i].Source == "PiG" {
				inv.Skills[i].Source = s.Source
			}
			return
		}
		seen[s.Name] = len(inv.Skills)
		inv.Skills = append(inv.Skills, s)
	}
	for _, s := range host {
		add(s)
	}
	users := userDirs()
	for _, dir := range append(users, filepath.Join(cwd, ".pig"), filepath.Join(cwd, ".pi")) {
		cfg, ok := readSettings(dir)
		if !ok {
			inv.Problem = "有无法确认的技能筛选，已跳过兼容入口"
			return inv
		}
		configs = append(configs, cfg)
	}

	guide := findGuide(configs[:len(users)])
	if guide.Name != "skill-config" || !skillEnabled(guide.Path, configs) {
		inv.Problem = "未发现可用的用户级 skill-config"
	} else if c, err := LoadCatalog(filepath.Dir(guide.Path)); err != nil {
		inv.Problem = err.Error()
	} else {
		inv.Guide = guide.Path
		inv.GuideHash = guide.Hash
		inv.Catalog = c
		add(guide)
	}
	if os.Getenv("DEVFLOW_PROJECT_SKILLS") == "1" {
		directorySkills(subdir(cwd, filepath.Join(".agents", "skills")), "项目共享", add)
	}
	for _, cfg := range configs[len(users):] {
		inv.projectPackages(cfg, add)
	}
	for _, cfg := range configs[:len(users)] {
		cfg.localSkills(add)
		inv.userPackages(cfg, add)
	}
	sharedUserSkills(add)
	slices.SortFunc(inv.Skills, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	return inv
}

func (inv Inventory) Allowed(s Skill, role roles.Role) bool {
	if !skillName.MatchString(s.Name) || s.Name == "pi-init-role-routing" {
		return false
	}
	if role == roles.Docs && !containsAny(s.Name, "doc", "commit", "changelog") {
		return false
	}
	for _, r := range inv.Catalog.Resources {
		if r.Contains(s.Name) && !r.Matches(inv.Project) {
			return false
		}
	}
	if strings.HasPrefix(s.Name, "golang-") && !slices.Contains(inv.Languages, "go") {
		return false
	}
	if strings.HasPrefix(s.Name, "rust-") && !slices.Contains(inv.Languages, "rust") {
		return false
	}
	if s.Name == "ts-lint" && (!slices.Contains(inv.Languages, "ts-js") || role == roles.Architect) {
		return false
	}
	return true
}

func (inv Inventory) Entries() map[string]string {
	entries := map[string]string{"guide/skill-config": inv.GuideHash}
	for _, s := range inv.Skills {
		entries["skill/"+s.Name] = s.Source + " " + Digest([]byte(s.Path+s.Hash))
	}
	for _, r := range inv.Catalog.Resources {
		b, _ := json.Marshal(r)
		entries["catalog/"+r.ID] = fmt.Sprintf("%s %s 适用=%t", r.Source, Digest(b), r.Matches(inv.Project))
	}
	b, _ := json.Marshal([]any{inv.Manifests, inv.Dependencies})
	entries["project/modules"] = Digest(b)
	return entries
}

// Prefer explicit names, then project skills matching the requested member.
// Do not fill the context window with unrelated global skills.
func (inv Inventory) Select(role roles.Role, task string) []Skill {
	text := strings.ToLower(task)
	var specific, other []Skill
	goTask := len(inv.Languages) == 1 && inv.Languages[0] == "go" || containsAny(text, "golang", ".go", "go ", "go语言", "后端", "服务端", "api/", "接口", "后台服务")
	for _, s := range inv.Skills {
		if !inv.Allowed(s, role) {
			continue
		}
		switch {
		case strings.Contains(text, strings.ToLower(s.Name)):
			specific = append(specific, s)
		case strings.HasPrefix(s.Name, "golang-"):
			if goTask && (s.Name == "golang-code-style" || s.Name == "golang-testing" && containsAny(text, "测试", "test", "验证", "回归", "修复")) {
				other = append(other, s)
			}
		case s.Name == "ts-lint":
			if containsAny(text, "lint", "typescript", "tsconfig", "类型检查", "代码风格") {
				other = append(other, s)
			}
		case strings.Contains(s.Name, "postgres"):
			if containsAny(text, "postgres", "sql", "数据库", "索引", "迁移", "表结构") {
				other = append(other, s)
			}
		case strings.HasPrefix(s.Name, "rust-"):
			if s.Name == "rust-router" && containsAny(text, "rust", "cargo", ".rs") {
				other = append(other, s)
			}
		default:
			for _, part := range strings.Split(strings.ToLower(s.Name), "-") {
				if len(part) >= 4 && strings.Contains(text, part) {
					other = append(other, s)
					break
				}
			}
		}
	}
	all := append(specific, other...)
	return all[:min(5, len(all))]
}
func containsAny(s string, words ...string) bool {
	for _, word := range words {
		if strings.Contains(s, word) {
			return true
		}
	}
	return false
}
