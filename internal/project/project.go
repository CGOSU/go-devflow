// Package project inspects trusted checkouts without running project commands.
package project

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

func Digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Do not follow symlinks supplied by a project or a skill package.
func Read(root, name string, limit int64) ([]byte, error) {
	path, err := localFile(root, name, limit)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func localFile(root, name string, limit int64) (string, error) {
	if !filepath.IsLocal(name) || name != filepath.Clean(name) {
		return "", os.ErrInvalid
	}
	path := root
	for _, part := range strings.Split(name, string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", os.ErrInvalid
		}
		if path == filepath.Join(root, name) && (!info.Mode().IsRegular() || info.Size() > limit) {
			return "", os.ErrInvalid
		}
	}
	return path, nil
}

type Task struct {
	Hide    bool
	Dir     string
	Run     any
	Depends any
}
type Project struct {
	Languages               []string
	Modules                 map[string]string
	Dependencies            map[string]bool
	Tasks                   map[string]Task
	Manifests               map[string]string
	Rules, Memory, Warnings []string
}

var taskName = regexp.MustCompile(`^[a-zA-Z0-9_-]+(:[a-zA-Z0-9_-]+)*$`)

func MemoryFiles(root string) []string {
	var files []string
	for _, name := range []string{"current-state", "decisions", "pitfalls", "session-log"} {
		file := "docs/" + name + ".md"
		if _, err := localFile(root, file, 1<<20); err == nil {
			files = append(files, file)
		}
	}
	return files
}

func Inspect(root string) Project {
	p := Project{Manifests: map[string]string{}, Modules: map[string]string{}, Dependencies: map[string]bool{}, Tasks: map[string]Task{}}
	p.loadMise(root)
	for _, f := range []string{"AGENTS.md", "CLAUDE.md"} {
		if _, err := localFile(root, f, 512<<10); err == nil {
			p.Rules = append(p.Rules, f)
		}
	}
	p.Memory = MemoryFiles(root)
	// Inspect manifests only, at the root, member level and conventional workspace roots.
	dirs := []string{"."}
	for _, base := range []string{".", "apps", "packages", "services", "crates", "modules"} {
		path := filepath.Join(root, base)
		if st, err := os.Lstat(path); err != nil || !st.IsDir() {
			continue
		}
		entries, _ := os.ReadDir(path)
		for _, e := range entries {
			if len(dirs) >= 160 {
				break
			}
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !slices.Contains([]string{"node_modules", "vendor", "target", "dist", "out", "build"}, e.Name()) {
				dirs = append(dirs, filepath.Join(base, e.Name()))
			}
		}
	}
	for _, dir := range dirs {
		p.member(root, dir)
	}
	slices.Sort(p.Languages)
	return p
}
func (p *Project) member(root, dir string) {
	for _, manifest := range []string{"go.mod", "package.json", "Cargo.toml"} {
		name := filepath.Join(dir, manifest)
		b, err := Read(root, name, 512<<10)
		if err != nil {
			continue
		}
		language := ""
		switch manifest {
		case "go.mod":
			for line := range strings.SplitSeq(string(b), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 2 {
					continue
				}
				if fields[0] == "module" {
					language = "go"
				}
				if fields[0] == "require" {
					fields = fields[1:]
				}
				if len(fields) > 1 && strings.HasPrefix(fields[1], "v") && !strings.Contains(line, "// indirect") {
					p.Dependencies[fields[0]] = true
				}
			}
		case "package.json":
			var pkg struct {
				Dependencies, DevDependencies, Scripts map[string]string
				PackageManager                         string
			}
			if json.Unmarshal(b, &pkg) != nil || len(pkg.Dependencies)+len(pkg.DevDependencies)+len(pkg.Scripts) == 0 && pkg.PackageManager == "" {
				continue
			}
			language = "ts-js"
			for _, m := range []map[string]string{pkg.Dependencies, pkg.DevDependencies} {
				for dep := range m {
					p.Dependencies[dep] = true
				}
			}
		case "Cargo.toml":
			var pkg struct {
				Package      struct{ Name string }
				Dependencies map[string]any
			}
			if toml.Unmarshal(b, &pkg) != nil || pkg.Package.Name == "" {
				continue
			}
			language = "rust"
			for dep := range pkg.Dependencies {
				p.Dependencies[dep] = true
			}
		}
		if language != "" {
			p.Modules[name] = language
			p.Manifests[name] = Digest(b)
			if !slices.Contains(p.Languages, language) {
				p.Languages = append(p.Languages, language)
			}
		}
	}
}

func (p *Project) loadMise(root string) {
	for _, file := range []string{"mise.toml", ".mise.toml", ".config/mise/config.toml", "mise.local.toml", ".mise.local.toml"} {
		b, err := Read(root, file, 512<<10)
		if os.IsNotExist(err) {
			continue
		}
		var cfg struct {
			Tasks      map[string]any
			TaskConfig struct{ Includes []string } `toml:"task_config"`
		}
		if err != nil || toml.Unmarshal(b, &cfg) != nil {
			p.Warnings = append(p.Warnings, file+" 未能解析")
			continue
		}
		p.tasks(cfg.Tasks)
		for _, f := range cfg.TaskConfig.Includes {
			b, err := Read(root, f, 512<<10)
			var m map[string]any
			if err != nil || toml.Unmarshal(b, &m) != nil {
				p.Warnings = append(p.Warnings, "有未解析的 mise 包含项")
				continue
			}
			p.tasks(m)
		}
	}
	for _, dir := range []string{"mise-tasks", ".mise/tasks"} {
		path := filepath.Join(root, dir)
		if dir == ".mise/tasks" {
			if st, err := os.Lstat(filepath.Join(root, ".mise")); err != nil || !st.IsDir() {
				continue
			}
		}
		if st, err := os.Lstat(path); err != nil || !st.IsDir() {
			continue
		}
		entries, _ := os.ReadDir(path)
		for _, e := range entries {
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 && taskName.MatchString(e.Name()) {
				p.Tasks[e.Name()] = Task{Run: true}
			}
		}
	}
}

func (p *Project) tasks(m map[string]any) {
	for name, v := range m {
		if !taskName.MatchString(name) {
			continue
		}
		var t Task
		switch v := v.(type) {
		case map[string]any:
			t.Run = v["run"]
			t.Depends = v["depends"]
			t.Hide, _ = v["hide"].(bool)
			t.Dir, _ = v["dir"].(string)
		case string, []any:
			t.Run = v
		}
		if t.Run != nil || t.Depends != nil {
			p.Tasks[name] = t
		}
	}
}
func (p Project) TaskNames() []string { return slices.Sorted(maps.Keys(p.Tasks)) }
func (p Project) Summary() string {
	var lines []string
	if len(p.Languages) > 0 {
		lines = append(lines, "技术栈  "+strings.Join(p.Languages, " · "))
	}
	if len(p.Rules) > 0 {
		lines = append(lines, "项目约定  "+strings.Join(p.Rules, "、"))
	}
	if len(p.Memory) > 0 {
		lines = append(lines, "项目记忆  "+strings.Join(p.Memory, "、"))
	}
	for _, hidden := range []bool{false, true} {
		var names []string
		for _, name := range p.TaskNames() {
			if p.Tasks[name].Hide == hidden {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			label := "mise 入口"
			if hidden {
				label = "mise 隐藏任务"
			}
			lines = append(lines, label+"  "+strings.Join(names, "、"))
		}
	}
	return strings.Join(append(lines, p.Warnings...), "\n")
}
