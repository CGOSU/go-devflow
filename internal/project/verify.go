package project

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var miseCheck = regexp.MustCompile(`^(check|test|build|lint|typecheck)(:[a-z0-9_-]+)*$`)
var literalArg = regexp.MustCompile(`^[a-zA-Z0-9_.@/+:,-]+$`)

// Only direct invocations of locally declared tasks can issue receipts.
// The task name and successful exit are evidence, not a coverage guarantee.
func MiseCheck(root, cmd string) (func(string) bool, bool) {
	fields := strings.Fields(cmd)
	if len(fields) < 3 || fields[0] != "mise" || fields[1] != "run" || !miseCheck.MatchString(fields[2]) || strings.ContainsAny(cmd, "\r\n") {
		return nil, false
	}
	name := fields[2]
	for _, arg := range fields[3:] {
		if !literalArg.MatchString(arg) || strings.HasPrefix(arg, "-") || strings.Contains(arg, "::") || !filepath.IsLocal(arg) {
			return nil, false
		}
	}
	if strings.Contains(name, ":preview") || strings.Contains(name, ":dry-run") || strings.Contains(name, ":fix") || len(fields) > 3 && name == "check:changed" {
		return nil, false
	}
	p := Project{Tasks: map[string]Task{}}
	p.loadMise(root)
	t, ok := p.Tasks[name]
	if !ok || len(p.Warnings) > 0 {
		return nil, false
	}
	if t.Dir != "" && !filepath.IsLocal(t.Dir) {
		return nil, false
	}
	return func(file string) bool {
		if t.Dir != "" && t.Dir != "." {
			rel, err := filepath.Rel(t.Dir, file)
			if err != nil || !filepath.IsLocal(rel) {
				return false
			}
			file = rel
		}
		if len(fields) == 3 {
			return true
		}
		return slices.ContainsFunc(fields[3:], func(arg string) bool {
			prefix := filepath.Clean(strings.TrimSuffix(arg, "/..."))
			return prefix == "." || file == prefix || strings.HasPrefix(file, prefix+"/")
		})
	}, true
}
