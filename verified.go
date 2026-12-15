package devflow

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"devflow/internal/project"
	"devflow/internal/roles"
	"devflow/internal/state"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Temporary evidence belongs to one developer step. Only accepted steps
// can publish it to the persistent workflow record.
type fileEvidence struct {
	mu                         sync.Mutex
	verified                   bool
	record                     *state.Record
	changed, checked, reviewed map[string]state.Proof
}

func (f *fileEvidence) reset() {
	f.verified = false
	f.changed = map[string]state.Proof{}
	f.checked = map[string]state.Proof{}
	f.reviewed = map[string]state.Proof{}
}

func proof(ctx sdk.Context, name string) (state.Proof, bool) {
	digest, err := fileDigest(ctx.Cwd(), name)
	if err != nil {
		return state.Proof{}, false
	}
	index, err := gitRead(ctx, "ls-files", "-v", "--stage", "--", name)
	if err != nil || !strings.HasPrefix(index, "H 100") || strings.Count(index, "\n") != 1 {
		return state.Proof{}, false
	}
	staged, err := gitRead(ctx, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--quiet", "--", name)
	if err != nil || staged != "" {
		return state.Proof{}, false
	}
	st, err := os.Lstat(filepath.Join(ctx.Cwd(), name))
	if err != nil || !st.Mode().IsRegular() {
		return state.Proof{}, false
	}
	return state.Proof{Index: index, Digest: fmt.Sprintf("%o-%x", st.Mode().Perm(), digest)}, true
}

// Serialize CodeMode writes with shell verification. A failed provenance
// check never prevents an otherwise permitted edit.
func (f *fileEvidence) before(ctx sdk.Context, path string) func(bool) {
	f.mu.Lock()
	name, err := filepath.Rel(ctx.Cwd(), path)
	before, ok := proof(ctx, name)
	if prior, exists := f.changed[name]; exists {
		ok = ok && before == prior
	} else if prior, exists := f.record.Verified[name]; exists && prior == before {
		ok = true
	} else if ok {
		_, err = gitRead(ctx, "diff", "--no-ext-diff", "--no-textconv", "--quiet", "--", name)
	}
	return func(success bool) {
		defer f.mu.Unlock()
		if !success {
			return
		}
		delete(f.record.Verified, name)
		delete(f.changed, name)
		clear(f.checked)
		f.verified = false
		if !ok || err != nil {
			return
		}
		after, valid := proof(ctx, name)
		if valid && after.Index == before.Index && after != before {
			f.changed[name] = after
		}
	}
}

var verification = regexp.MustCompile(`^(go (test|build|vet)|cargo (test|build|check)|python3? -m (pytest|unittest)|pytest|npm (run )?(test|build)|pnpm (run )?(test|build|typecheck)|yarn (test|build)|tsc|mvn (test|verify)|gradle (test|build)|make (test|check))(\s|$)`)

func directCheck(command string) bool {
	if !verification.MatchString(command) || strings.ContainsAny(command, ";&|\n\r`$<>") {
		return false
	}
	for _, arg := range strings.Fields(command) {
		arg, _, _ = strings.Cut(arg, "=")
		switch arg {
		case "--help", "--dry-run", "-h", "-n", "-list", "--version", "--preview", "--collect-only":
			return false
		}
	}
	return true
}

func (f *fileEvidence) validate(ctx sdk.Context, command string) {
	if f == nil {
		return
	}
	command = strings.TrimSpace(command)
	covers, mise := project.MiseCheck(ctx.Cwd(), command)
	if !mise && !directCheck(command) {
		return
	}
	f.verified = true
	for name, p := range f.changed {
		if mise && !covers(name) {
			continue
		}
		if got, ok := proof(ctx, name); ok && got == p {
			f.checked[name] = p
		}
	}
}

func (f *fileEvidence) accept(ctx sdk.Context) {
	if f.record.Verified == nil {
		f.record.Verified = map[string]state.Proof{}
	}
	for name, p := range f.checked {
		if got, ok := proof(ctx, name); ok && got == p {
			f.record.Verified[name] = p
		}
	}
}

func (f *fileEvidence) matching(ctx sdk.Context, paths []string) map[string]state.Proof {
	matches := map[string]state.Proof{}
	for _, name := range paths {
		if got, ok := proof(ctx, name); ok && got == f.record.Verified[name] {
			matches[name] = got
		}
	}
	return matches
}

func (f *fileEvidence) markReviewed(ctx sdk.Context, review map[string]state.Proof) {
	for name, p := range review {
		if got, ok := proof(ctx, name); ok && got == p {
			f.reviewed[name] = p
		}
	}
}

func (f *fileEvidence) ready(ctx sdk.Context, names []string) bool {
	for _, name := range names {
		got, ok := proof(ctx, name)
		if !ok || got != f.record.Verified[name] || got != f.reviewed[name] {
			return false
		}
	}
	return true
}

func (f *fileEvidence) developerStep() bool {
	task := f.record.Plan.Current()
	return task != nil && task.Role == roles.Developer && task.Check != ""
}
