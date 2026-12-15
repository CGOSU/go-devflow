package sol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var diagnostic = regexp.MustCompile(`(?i)(^|[;&|\s])(go (test|vet|build)|cargo (build|test|check)|pytest|python[3]? -m (pytest|unittest)|ctest|cmake --build|ninja|make|npm (run )?(test|build)|pnpm (test|build)|yarn (test|build)|tsc|gradle|mvn|bazel test)(\s|$)`)
var signal = regexp.MustCompile(`(?i)\b(error|fail(ed|ure|ures)?|fatal|exception|panic|timeout|assert(ion)?|undefined|mismatch|warning|not ok)\b|错误|失败`)
var secret = regexp.MustCompile(`(?i)(api[_-]?key|authorization|access[_-]?token|password|secret|private key|bearer\s+|sk-[a-z0-9]{12})`)

type Selector func(string) string

// Reduce selects line numbers only. Model text is never accepted as evidence;
// all quotations, including their line numbers, are rebuilt from the source.
func Reduce(command, source string, failed bool, selectLines Selector) (string, string) {
	if len(source) < 4096 || len(source) > 600000 || !diagnostic.MatchString(command) {
		return "", "ineligible"
	}
	if secret.MatchString(source) || secret.MatchString(command) {
		return "", "sensitive"
	}
	lines := strings.Split(strings.TrimSuffix(source, "\n"), "\n")
	var hits []int
	for i, line := range lines {
		if signal.MatchString(line) {
			hits = append(hits, i+1)
		}
	}
	if len(hits) == 0 && failed {
		return "", "no_evidence"
	}
	chosen := hits
	mode := "local"
	// Spend a model call only on a bounded list of competing diagnostics
	// smaller than the source itself. Never send the command or the full log.
	if len(hits) > 10 {
		chosen = append(slices.Clone(hits[:5]), hits[len(hits)-5:]...)
		if selectLines != nil && len(source) >= 16384 {
			var excerpt strings.Builder
			var candidates []int
			for _, n := range hits {
				if len(lines[n-1]) > 600 {
					continue
				}
				line := fmt.Sprintf("%d %s\n", n, lines[n-1])
				if excerpt.Len()+len(line) > 4096 {
					break
				}
				excerpt.WriteString(line)
				candidates = append(candidates, n)
			}
			if excerpt.Len() > 0 {
				var picked []int
				if err := json.Unmarshal([]byte(selectLines(excerpt.String())), &picked); err != nil || len(picked) == 0 || len(picked) > 8 {
					return "", "model_fallback"
				}
				for _, n := range picked {
					if !slices.Contains(candidates, n) {
						return "", "invalid_selection"
					}
				}
				chosen = append(picked, hits[0], hits[len(hits)-1])
				mode = "model"
			}
		}
	}
	chosen = append(slices.Clone(chosen), len(lines))
	if len(hits) == 0 && len(lines) > 1 {
		chosen = append(chosen, 1)
	}
	slices.Sort(chosen)
	var out strings.Builder
	for _, n := range slices.Compact(chosen) {
		line := lines[n-1]
		if len(line) > 600 {
			return "", "long_line"
		}
		if strings.TrimSpace(line) != "" {
			fmt.Fprintf(&out, "L%d %s\n", n, line)
		}
	}
	if out.Len() == 0 || (out.Len()+200)*2 >= len(source) {
		return "", "insufficient_savings"
	}
	return out.String(), mode
}
