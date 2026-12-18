package sol

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const Threshold = 10 << 10
const PageBytes = 16 << 10
const EvidenceEntry = "devflow.evidence.v1"

// A handle is a reference into this role's PiG session, never a file path.
// Context edits leave the raw source entry in that session untouched.
func Handle(session, entry, text string) string {
	sum := sha256.Sum256([]byte(session + "\x00" + entry + "\x00" + text))
	return fmt.Sprintf("obs_%s_%x", entry, sum[:12])
}

func (c Config) Eligible(name string) bool {
	switch name {
	case "", "codemode", "architect_codemode", "docs_codemode", "obs_recall", Direct:
		return false
	}
	return c.ObservationPack && !slices.Contains(c.Excluded, name)
}

func (c Config) Observation(m map[string]any) string {
	name, _ := m["toolName"].(string)
	if m["role"] != "toolResult" || m["isError"] == true || !c.Eligible(name) {
		return ""
	}
	parts, _ := m["content"].([]any)
	var text strings.Builder
	for i, part := range parts {
		block, _ := part.(map[string]any)
		value, ok := block["text"].(string)
		if !ok || block["type"] != "text" {
			return ""
		}
		if i != 0 {
			text.WriteByte('\n')
		}
		text.WriteString(value)
	}
	if text.Len() <= Threshold || strings.Contains(text.String(), ReceiptPrefix) {
		return ""
	}
	return text.String()
}

func Page(text string, offset int) (string, int, error) {
	if offset < 0 || offset >= len(text) || !utf8.RuneStart(text[offset]) {
		return "", 0, fmt.Errorf("需要有效的 UTF-8 字节偏移")
	}
	end := min(offset+PageBytes, len(text))
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[offset:end], end, nil
}

func Placeholder(handle, text string) string {
	end := min(len(text), 512)
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return fmt.Sprintf("[历史输出 %d bytes，按需调用 obs_recall，id=%s]\n%s", len(text), handle, text[:end])
}

const ReceiptPrefix = "devflow_evidence_v1"

// Replacing a message may invalidate the entire cached suffix on the next
// request. Charge for rebuilding it once, then amortize across expected uses.
func (c Config) PackWorthwhile(original, replacement, suffix, requests int) bool {
	return float64(original-replacement)*float64(requests) > float64(suffix+replacement)*max(0, c.RatioValue()-1)
}
