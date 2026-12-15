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

func piDir() string {
	if path := os.Getenv("PI_CODING_AGENT_DIR"); filepath.IsAbs(path) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".pi", "agent")
}

type registration struct {
	Source string
	Skills []string
}
type settings struct {
	Packages []json.RawMessage
	Skills   []string
}

func registrations(dir string) ([]registration, bool) {
	if dir == "" {
		return nil, false
	}
	var cfg settings
	b, err := Read(dir, "settings.json", 512<<10)
	if os.IsNotExist(err) {
		return nil, true
	}
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		return nil, false
	}
	// A filter we cannot interpret is never a reason to re-enable a skill.
	for _, path := range cfg.Skills {
		if strings.HasPrefix(path, "!") || strings.HasPrefix(path, "-") {
			return nil, false
		}
	}
	var out []registration
	for _, raw := range cfg.Packages {
		var entry registration
		if json.Unmarshal(raw, &entry.Source) != nil && json.Unmarshal(raw, &entry) != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, true
}

func GuideDir() string {
	if dir, set := os.LookupEnv("DEVFLOW_SKILL_CONFIG"); set {
		if filepath.IsAbs(dir) {
			return dir
		}
		return ""
	}
	dir := piDir()
	entries, _ := registrations(dir)
	for _, e := range entries {
		if strings.TrimSuffix(e.Source, ".git") == "git:github.com/CGOSU/pi-skill-config" && (e.Skills == nil || slices.Contains(e.Skills, "SKILL.md") || slices.Contains(e.Skills, "./SKILL.md")) {
			return filepath.Join(dir, "git/github.com/CGOSU/pi-skill-config")
		}
	}
	return ""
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

var pinnedGit = regexp.MustCompile(`^git:(github\.com/[\w.-]+/[\w.-]+)@([0-9a-f]{40})$`)

func Discover(cwd string, host []Skill, enabled bool) Inventory {
	inv := Inventory{Project: Inspect(cwd)}
	if !enabled {
		inv.Problem = "已关闭技能"
		return inv
	}
	seen := map[string]bool{}
	add := func(s Skill) {
		if seen[s.Name] || s.Name == "pi-init-role-routing" || s.Name == "skill-config" || !skillName.MatchString(s.Name) {
			return
		}
		seen[s.Name] = true
		inv.Skills = append(inv.Skills, s)
	}
	for _, s := range host {
		add(s)
	}
	if !filtersKnown(cwd) {
		inv.Problem = "有无法确认的技能筛选，已跳过兼容入口"
		return inv
	}
	for _, s := range sharedProjectSkills(cwd) {
		add(s)
	}
	guide := GuideDir()
	if guide == "" {
		inv.Problem = "未发现用户级 skill-config"
	} else if s, ok := LocalSkill(guide, "SKILL.md", "用户"); !ok || s.Name != "skill-config" {
		inv.Problem = "用户级 skill-config 不可用"
	} else if c, err := LoadCatalog(guide); err != nil {
		inv.Problem = err.Error()
	} else {
		inv.Guide = s.Path
		inv.GuideHash = s.Hash
		inv.Catalog = c
	}
	// Only bridge explicit pinned Pi package entries listed by the user's catalog.
	projectEntries, ok := registrations(filepath.Join(cwd, ".pi"))
	if !ok {
		inv.Warnings = append(inv.Warnings, "Pi 项目筛选未能核实，跳过兼容入口")
	}
	for _, e := range projectEntries {
		parts := pinnedGit.FindStringSubmatch(e.Source)
		if parts == nil {
			continue
		}
		repo := strings.TrimSuffix(parts[1], ".git")
		if filepath.Clean(repo) != repo || strings.HasSuffix(repo, "/") {
			continue
		}
		if slices.ContainsFunc(e.Skills, func(pattern string) bool { return strings.HasPrefix(pattern, "!") || strings.HasPrefix(pattern, "-") }) {
			continue
		}
		base := filepath.Join(".pi/git", repo)
		head, err := Read(cwd, filepath.Join(base, ".git/HEAD"), 128)
		if err != nil || strings.TrimSpace(string(head)) != parts[2] {
			inv.Warnings = append(inv.Warnings, "Pi 包固定版本未匹配")
			continue
		}
		for _, r := range inv.Catalog.Resources {
			if r.Kind != "skill" || strings.TrimSuffix(r.Source, ".git") != "git:"+repo || !r.Matches(inv.Project) {
				continue
			}
			for _, path := range e.Skills {
				path = strings.TrimPrefix(path, "./")
				if !filepath.IsLocal(path) || filepath.Clean(path) != path || filepath.Base(path) != "SKILL.md" {
					continue
				}
				s, ok := LocalSkill(cwd, filepath.Join(base, path), "Pi 项目 · "+parts[2][:8])
				if ok && r.Contains(s.Name) {
					add(s)
				}
			}
		}
	}
	if _, ok := registrations(piDir()); ok && piDir() != "" {
		for _, res := range inv.Catalog.Resources {
			if res.Kind != "skill" || !res.Matches(inv.Project) {
				continue
			}
			for _, name := range res.Names {
				if !skillName.MatchString(name) {
					continue
				}
				if s, ok := LocalSkill(piDir(), filepath.Join("skills", name, "SKILL.md"), "Pi 用户"); ok && s.Name == name {
					add(s)
				}
			}
		}
	}
	slices.SortFunc(inv.Skills, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	return inv
}

func (inv Inventory) Allowed(s Skill, role roles.Role) bool {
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

// A fused Piglet may omit project .agents discovery. This compatibility
// path is opt-in, never executes a package and never overrides host filters.
func filtersKnown(root string) bool {
	pig := os.Getenv("PIG_CODING_AGENT_DIR")
	if pig == "" {
		home, _ := os.UserHomeDir()
		pig = filepath.Join(home, ".pig", "agent")
	}
	for _, dir := range []string{pig, filepath.Join(root, ".pig"), filepath.Join(root, ".pi"), piDir()} {
		if _, ok := registrations(dir); !ok {
			return false
		}
	}
	return true
}
func sharedProjectSkills(root string) []Skill {
	if os.Getenv("DEVFLOW_PROJECT_SKILLS") != "1" {
		return nil
	}
	for _, name := range []string{".agents", ".agents/skills"} {
		if st, err := os.Lstat(filepath.Join(root, name)); err != nil || !st.IsDir() {
			return nil
		}
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".agents/skills"))
	var out []Skill
	for _, e := range entries {
		if !e.IsDir() || !skillName.MatchString(e.Name()) {
			continue
		}
		s, ok := LocalSkill(root, filepath.Join(".agents/skills", e.Name(), "SKILL.md"), "项目共享")
		if ok && s.Name == e.Name() {
			out = append(out, s)
		}
		if len(out) >= 80 {
			break
		}
	}
	return out
}
