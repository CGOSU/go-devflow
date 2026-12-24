package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Pi-in-Go/PiG/coding/packagecontent"
	"github.com/Pi-in-Go/PiG/coding/source"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

type registration struct {
	Autoload           *bool
	Source             string
	Skills, Extensions []string
}

type settings struct {
	dir                string
	Packages           []registration
	Skills, Extensions []string
}

func userDirs() []string {
	home, _ := os.UserHomeDir()
	dir := func(env, name string) string {
		if path := os.Getenv(env); filepath.IsAbs(path) {
			return path
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, name, "agent")
	}
	pig, _ := sdk.AgentDir()
	if !filepath.IsAbs(pig) {
		pig = dir("PIG_CODING_AGENT_DIR", ".pig")
	}
	return slices.Compact([]string{pig, dir("PI_CODING_AGENT_DIR", ".pi")})
}

func readSettings(dir string) (settings, bool) {
	cfg := settings{dir: dir}
	if dir == "" {
		return cfg, false
	}
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return cfg, false
	}
	b, err := Read(dir, "settings.json", 512<<10)
	if os.IsNotExist(err) {
		return cfg, true
	}
	var raw struct {
		Packages           []json.RawMessage
		Skills, Extensions []string
	}
	if err != nil || json.Unmarshal(b, &raw) != nil {
		return cfg, false
	}
	cfg.Skills, cfg.Extensions = raw.Skills, raw.Extensions
	for _, item := range raw.Packages {
		var e registration
		if json.Unmarshal(item, &e.Source) != nil && json.Unmarshal(item, &e) != nil {
			continue
		}
		// Registrations commonly use ./SKILL.md for the package root.
		for _, filter := range [][]string{e.Skills, e.Extensions} {
			for i, pattern := range filter {
				prefix := ""
				if len(pattern) > 0 && strings.ContainsAny(pattern[:1], "!+-") {
					prefix, pattern = pattern[:1], pattern[1:]
				}
				filter[i] = prefix + strings.TrimPrefix(pattern, "./")
			}
		}
		cfg.Packages = append(cfg.Packages, e)
	}
	return cfg, true
}

// Check intermediate directories too, before using a subdirectory as a new
// root for Read. Never follow a symlink inside an agent's package cache.
func subdir(root, name string) string {
	if root == "" || !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return ""
	}
	for _, part := range strings.Split(name, string(filepath.Separator)) {
		root = filepath.Join(root, part)
		if st, err := os.Lstat(root); err != nil || !st.IsDir() {
			return ""
		}
	}
	return root
}

func gitRepo(raw string) (repo, revision string) {
	ref, err := source.Parse(raw, source.Options{})
	if err != nil || ref.Kind != source.KindGit || ref.GitHost != "github.com" || ref.GitSubdir != "" {
		return "", ""
	}
	return ref.GitPath, ref.GitRef
}

// Only consider registered user packages, never a project-provided location
// or an unregistered checkout left behind in a package cache.
func (cfg settings) packageRoot(e registration, repo string) string {
	if filepath.IsAbs(e.Source) {
		return e.Source
	}
	if name, _ := gitRepo(e.Source); name != repo {
		return ""
	}
	return subdir(cfg.dir, filepath.Join("git", "github.com", repo))
}

func (e registration) enabled(root, path string, kind packagecontent.Kind) bool {
	filter := e.Skills
	if kind == packagecontent.Extensions {
		filter = e.Extensions
	}
	if e.Autoload != nil && !*e.Autoload {
		states, err := packagecontent.ApplyAutoloadDisabledPatterns([]string{filepath.Join(root, path)}, filter, root, kind)
		return err == nil && len(states) == 1 && states[0].Enabled
	}
	ok, err := packagecontent.MemberEnabled(root, path, filter)
	return err == nil && ok
}

// KnowledgeCandidates returns possible locations only. The caller checks
// the checkout's origin before using it, including for local registrations.
func KnowledgeCandidates() []string {
	const index = "extensions/knowledge-index.ts"
	var roots []string
	for _, dir := range userDirs() {
		cfg, ok := readSettings(dir)
		if !ok {
			continue
		}
		for _, e := range cfg.Packages {
			root := cfg.packageRoot(e, "CGOSU/knowledge")
			if root == "" || !e.enabled(root, index, packagecontent.Extensions) {
				continue
			}
			manifest, valid := packageManifest(root)
			if !valid || manifest.Extensions != nil && !slices.ContainsFunc(manifest.Extensions, func(file string) bool {
				return strings.TrimPrefix(file, "./") == index
			}) {
				continue
			}
			enabled, err := packagecontent.EnabledByOverrides(filepath.Join(root, index), cfg.Extensions, dir, packagecontent.Extensions)
			if err == nil && enabled {
				roots = append(roots, root)
			}
		}
	}
	return roots
}

// Check both the settings-relative path and the skill under its own
// directory. In particular, ** does not cross hidden .pi/.agents directories.
func skillEnabled(path string, configs []settings) bool {
	for _, cfg := range configs {
		if len(cfg.Skills) == 0 {
			continue
		}
		for _, base := range []string{cfg.dir, filepath.Dir(filepath.Dir(path))} {
			enabled, err := packagecontent.EnabledByOverrides(path, cfg.Skills, base, packagecontent.Skills)
			if err != nil || !enabled {
				return false
			}
		}
	}
	return true
}

func findGuide(users []settings) Skill {
	if dir, set := os.LookupEnv("DEVFLOW_SKILL_CONFIG"); set {
		if filepath.IsAbs(dir) {
			s, _ := LocalSkill(dir, "SKILL.md", "用户")
			return s
		}
		return Skill{}
	}
	for _, cfg := range users {
		for _, e := range cfg.Packages {
			root := cfg.packageRoot(e, "CGOSU/pi-skill-config")
			if root == "" || !e.enabled(root, "SKILL.md", packagecontent.Skills) {
				continue
			}
			if s, ok := LocalSkill(root, "SKILL.md", "用户"); ok && s.Name == "skill-config" {
				return s
			}
		}
	}
	return Skill{}
}

// User-managed directories use the host's discovery, including ignore
// rules and linked skill directories. Project and package paths go through
// the more restrictive subdir and Read checks below.
func userSkills(paths []string, label string, add func(Skill)) {
	for _, path := range paths[:min(len(paths), 256)] {
		file := packagecontent.SkillFile(path)
		if s, ok := LocalSkill(filepath.Dir(file), filepath.Base(file), label); ok {
			add(s)
		}
	}
}

func (cfg settings) localSkills(add func(Skill)) {
	userSkills(packagecontent.ResolveConfigured(cfg.Skills, cfg.dir, packagecontent.Skills), "用户配置", add)
	userSkills(packagecontent.DiscoverSkillDirs(filepath.Join(cfg.dir, "skills")), "用户", add)
}

func sharedUserSkills(add func(Skill)) {
	if home, err := os.UserHomeDir(); err == nil {
		userSkills(packagecontent.DiscoverAgentSkillDirs(filepath.Join(home, ".agents", "skills")), "用户共享", add)
	}
}

func directorySkills(dir, label string, add func(Skill)) {
	if dir == "" {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries[:min(len(entries), 256)] {
		if !e.IsDir() || !skillName.MatchString(e.Name()) {
			continue
		}
		if s, ok := LocalSkill(dir, filepath.Join(e.Name(), "SKILL.md"), label); ok && s.Name == e.Name() {
			add(s)
		}
	}
}

// A project may only select individual files from a pinned package in
// the user's catalog. A wildcard in the catalog is not a request to load it all.
func (inv *Inventory) projectPackages(cfg settings, add func(Skill)) {
	for _, e := range cfg.Packages {
		repo, rev := gitRepo(e.Source)
		if !commitID.MatchString(rev) || len(e.Skills) == 0 {
			continue
		}
		root := cfg.packageRoot(e, repo)
		if root == "" {
			continue
		}
		head, err := Read(root, filepath.Join(".git", "HEAD"), 128)
		if err != nil || strings.TrimSpace(string(head)) != rev {
			inv.Warnings = append(inv.Warnings, "Pi 包固定版本未匹配")
			continue
		}
		for _, r := range inv.Catalog.Resources {
			name, pin := gitRepo(r.Source)
			if r.Kind != "skill" || name != repo || pin != "" && pin != rev || !r.Matches(inv.Project) {
				continue
			}
			for _, path := range e.Skills {
				if strings.HasPrefix(path, "!") || strings.HasPrefix(path, "-") {
					continue
				}
				path = strings.TrimPrefix(path, "+")
				if filepath.Base(path) != "SKILL.md" || !filepath.IsLocal(path) || !e.enabled(root, path, packagecontent.Skills) {
					continue
				}
				if s, ok := LocalSkill(root, path, "Pi 项目 · "+rev[:8]); ok && r.Contains(s.Name) {
					add(s)
				}
			}
		}
	}
}

// A user package may include both an extension and skills. Inspect only the
// skill paths published by the package and named in the user's catalog.
func (inv Inventory) userPackages(cfg settings, add func(Skill)) {
	for _, e := range cfg.Packages {
		repo, rev := gitRepo(e.Source)
		if repo == "" || repo == "CGOSU/knowledge" || repo == "CGOSU/pi-skill-config" {
			continue
		}
		for _, r := range inv.Catalog.Resources {
			name, pin := gitRepo(r.Source)
			if name != repo || pin != "" && pin != rev || !r.Matches(inv.Project) || len(r.Names) == 0 {
				continue
			}
			root := cfg.packageRoot(e, repo)
			if root == "" {
				continue
			}
			if commitID.MatchString(rev) {
				head, err := Read(root, filepath.Join(".git", "HEAD"), 128)
				if err != nil || strings.TrimSpace(string(head)) != rev {
					continue
				}
			}
			manifest, ok := packageManifest(root)
			if !ok {
				continue
			}
			accept := func(s Skill) {
				path, err := filepath.Rel(root, s.Path)
				if err == nil && r.Contains(s.Name) && e.enabled(root, path, packagecontent.Skills) {
					add(s)
				}
			}
			for _, file := range manifest.Skills {
				file = strings.TrimPrefix(file, "./")
				if filepath.Base(file) == "SKILL.md" {
					if s, ok := LocalSkill(root, file, "Pi 用户包"); ok {
						accept(s)
					}
				} else if dir := subdir(root, file); dir != "" {
					if s, ok := LocalSkill(dir, "SKILL.md", "Pi 用户包"); ok {
						accept(s)
					} else {
						directorySkills(dir, "Pi 用户包", accept)
					}
				}
			}
		}
	}
}

// A package without a resource manifest uses the conventional skills/
// directory. An explicit pi.skills: [] must never trigger this fallback.
func packageManifest(root string) (packagecontent.PiManifest, bool) {
	var pkg struct{ Pi packagecontent.PiManifest }
	data, err := Read(root, "package.json", 512<<10)
	if !os.IsNotExist(err) && (err != nil || json.Unmarshal(data, &pkg) != nil) {
		return packagecontent.PiManifest{}, false
	}
	m := pkg.Pi
	if m.Skills == nil && m.Extensions == nil && m.Prompts == nil && m.Themes == nil {
		m.Skills = []string{"skills"}
	}
	return m, true
}
