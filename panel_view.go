package devflow

import (
	"fmt"
	"strings"
	"unicode"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

type controlPanel struct {
	section, roleMessage          string
	footer, extraKey              string
	staged, locked, tooSmall      bool
	project, phase, current, info string
	goal, warning                 string
	pickerStep                    int
	pending                       bool
	completed, total              int
	theme                         sdk.UITheme
	height                        func() int
	tabs                          [tabCount][]panelItem
	empty                         [tabCount]string
	selected                      [tabCount]int
	tab, scroll, limit            int
	detail                        string
}

func (p *controlPanel) diagnostics() string {
	if p.info != "" {
		return p.info
	}
	return "暂无活动工作流\n" + p.current + "\n\n" + help
}

func (p *controlPanel) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	var result sdk.RemoteComponentResult
	key, _ := tui.ParseKey(data)
	if key == "escape" || key == "q" || key == "ctrl+c" {
		if p.detail != "" {
			p.detail = ""
			p.scroll = 0
		} else {
			result.Done = true
		}
		return result, nil
	}
	if p.tooSmall {
		return result, nil
	}
	if p.detail != "" {
		switch key {
		case "down", "j":
			p.scroll = min(p.limit, p.scroll+1)
		case "up", "k":
			p.scroll = max(0, p.scroll-1)
		case "home":
			p.scroll = 0
		case "end":
			p.scroll = p.limit
		}
		return result, nil
	}
	items := p.tabs[p.tab]
	cursor := &p.selected[p.tab]
	switch key {
	case "left", "shift+tab":
		p.tab = (p.tab + tabCount - 1) % tabCount
	case "right", "tab":
		p.tab = (p.tab + 1) % tabCount
	case "m", "s":
		if !p.locked && p.tab == rolesTab && len(items) > 0 && (key == "m" || p.staged) {
			return sdk.RemoteComponentResult{Done: true, Value: key}, nil
		}
	case "a":
		p.tab = actionsTab
	case "home":
		*cursor = 0
	case "end":
		*cursor = max(0, len(items)-1)
	case "up", "k":
		*cursor = max(0, *cursor-1)
	case "down", "j":
		*cursor = max(0, min(len(items)-1, *cursor+1))
	case "d", "enter":
		if len(items) > 0 {
			item := items[*cursor]
			if key == "enter" && item.action != "" {
				result = sdk.RemoteComponentResult{Done: true, Value: fmt.Sprintf("%d/%d", p.tab, *cursor)}
			} else {
				p.detail = item.detail
			}
		}
		if key == "d" && p.detail == "" {
			p.detail = p.diagnostics()
		}
	}
	return result, nil
}

// Keep file names and model output from injecting terminal styles into the panel.
func cleanLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return ' '
		}
		return r
	}, tui.StripTerminalSequences(s))
}
