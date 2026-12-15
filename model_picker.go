package devflow

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"devflow/internal/policy"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

type modelOption struct {
	id, name string
	levels   []string
}

func availableModels(ctx sdk.Context, fixed string) ([]modelOption, error) {
	models, err := roleModels(ctx, "")
	if err != nil {
		return nil, err
	}
	options := modelOptions(models)
	if fixed != "" {
		idx := slices.IndexFunc(options, func(m modelOption) bool { return m.id == fixed })
		if idx < 0 {
			return nil, errors.New("项目固定模型不在当前 PiG 可用范围内")
		}
		levels := slices.Clone(options[idx].levels)
		for i := range options {
			options[i].levels = slices.DeleteFunc(options[i].levels, func(level string) bool { return !slices.Contains(levels, level) })
		}
	}
	return options, nil
}

func modelOptions(models []map[string]any) []modelOption {
	seen := map[string]bool{}
	var out []modelOption
	for _, m := range models {
		provider, _ := m["provider"].(string)
		id, _ := m["id"].(string)
		name, _ := m["name"].(string)
		key := provider + "/" + id
		if provider == "" || id == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, modelOption{key, name, sdk.GetSupportedThinkingLevels(m)})
	}
	slices.SortFunc(out, func(a, b modelOption) int { return strings.Compare(a.id, b.id) })
	return out
}

const (
	modelStep = iota
	levelStep
	applyStep
)

type modelPicker struct {
	view                                controlPanel
	models, filtered                    []modelOption
	role, query                         string
	original                            policy.Profile
	fixed                               string
	step, index, modelIndex, levelIndex int
	levels                              []string
	chosen                              modelOption
}

func newPicker(p *controlPanel, role string, models []modelOption, profile policy.Profile, host, fixed string) (*modelPicker, error) {
	if len(models) == 0 {
		return nil, errors.New("没有可用模型，请先在 PiG 配置凭据或调整模型范围")
	}
	m := &modelPicker{view: controlPanel{height: p.height, theme: p.theme}, role: role, original: profile, fixed: fixed}
	for _, opt := range models {
		if opt.id == host {
			m.models = append(m.models, modelOption{"", "跟随宿主 · " + host, opt.levels})
		}
	}
	m.models = append(m.models, models...)
	m.filter()
	for i, opt := range m.filtered {
		if opt.id == profile.Model {
			m.index = i
		}
	}
	return m, nil
}

func (m *modelPicker) filter() {
	m.index = 0
	m.filtered = nil
	terms := strings.Fields(strings.ToLower(m.query))
	for _, opt := range m.models {
		text := strings.ToLower(opt.id + " " + opt.name)
		if !slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(text, term) }) {
			m.filtered = append(m.filtered, opt)
		}
	}
}

func (m *modelPicker) chooseModel() {
	m.modelIndex = m.index
	m.chosen = m.filtered[m.index]
	m.step = levelStep
	m.index = 0
	m.levels = []string{"", "auto"}
	m.levels = append(m.levels, m.chosen.levels...)
	if i := slices.Index(m.levels, m.original.Thinking); i >= 0 {
		m.index = i
	}
}

func (m *modelPicker) selection() policy.Profile {
	profile := m.original
	profile.Model = m.chosen.id
	profile.Thinking = m.levels[m.levelIndex]
	return profile
}

func (m *modelPicker) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	var result sdk.RemoteComponentResult
	key, _ := tui.ParseKey(data)
	if m.view.tooSmall && key != "escape" && key != "ctrl+c" {
		return result, nil
	}
	if key == "ctrl+c" {
		result.Done = true
		return result, nil
	}
	n := len(m.filtered)
	if m.step == levelStep {
		n = len(m.levels)
	} else if m.step == applyStep {
		n = 2
	}
	switch key {
	case "escape":
		switch m.step {
		case modelStep:
			result.Done = true
		case levelStep:
			m.step, m.index = modelStep, m.modelIndex
		case applyStep:
			m.step, m.index = levelStep, m.levelIndex
		}
	case "up":
		m.index = max(0, m.index-1)
	case "down":
		m.index = max(0, min(m.index+1, n-1))
	case "home":
		m.index = 0
	case "end":
		m.index = max(0, n-1)
	case "ctrl+s", "enter":
		if n == 0 {
			return result, nil
		}
		switch m.step {
		case modelStep:
			if key == "enter" && len(m.filtered[m.index].levels) > 0 {
				m.chooseModel()
			}
		case levelStep:
			m.levelIndex = m.index
			if key == "ctrl+s" {
				return sdk.RemoteComponentResult{Done: true, Value: "save"}, nil
			}
			m.index, m.step = 0, applyStep
		case applyStep:
			result = sdk.RemoteComponentResult{Done: true, Value: "session"}
			if m.index == 1 || key == "ctrl+s" {
				result.Value = "save"
			}
		}
	default:
		if m.step != modelStep {
			return result, nil
		}
		switch key {
		case "backspace":
			_, size := utf8.DecodeLastRuneInString(m.query)
			m.query = m.query[:len(m.query)-size]
		case "ctrl+u":
			m.query = ""
		default:
			text := strings.TrimSuffix(strings.TrimPrefix(data, "\x1b[200~"), "\x1b[201~")
			if len(m.query)+len(text) > 256 || strings.IndexFunc(text, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
				return result, nil
			}
			m.query += text
		}
		m.filter()
	}
	return result, nil
}

func thinkingLabel(level string) string {
	switch level {
	case "":
		return "跟随宿主"
	case "auto":
		return "auto · 按任务自动调整"
	}
	return level
}

func (m *modelPicker) Render(width int) []string {
	v := &m.view
	v.tabs[0] = nil
	v.phase = m.role
	v.selected[0] = m.index
	v.pickerStep = m.step + 1
	v.footer, v.extraKey = "下一步", ""
	add := func(label, hint string, current bool) {
		meta := ""
		if current {
			meta = "当前"
		}
		v.add(0, panelItem{label: label, hint: hint, meta: meta})
	}
	switch m.step {
	case modelStep:
		v.current = "输入名称或模型 ID 搜索"
		if m.fixed != "" {
			v.current = "项目固定模型优先 · " + m.fixed + "，角色映射仅保留"
		}
		v.section = "选择模型"
		if m.query != "" {
			v.extraKey = "Ctrl+U 清空"
			query := cleanLine(m.query)
			if w := tui.VisibleWidth(query); w > width-13 {
				query = "…" + tui.SliceByColumn(query, max(0, w-width+14), max(0, width-14), true)
			}
			v.section = "搜索  " + query + "▏"
		}
		if len(m.filtered) > 0 && len(m.filtered[m.index].levels) == 0 {
			v.footer = ""
		}
		v.empty[0] = "没有匹配的模型"
		for _, opt := range m.filtered {
			label := opt.id
			if label == "" {
				label = opt.name
			}
			hint := strings.Join(opt.levels, " · ")
			if hint == "off" {
				hint = "仅支持关闭推理"
			} else if hint != "" {
				hint = "支持  " + hint
			}
			if hint == "" {
				hint = "此模型没有可用的推理等级"
			}
			add(label, hint, m.original.Model == opt.id)
		}
	case levelStep:
		v.current = m.chosen.id
		if v.current == "" {
			v.current = m.chosen.name
		}
		v.section = "推理等级"
		if m.fixed != "" {
			v.section += " · 与项目固定模型共同支持"
		}
		v.footer, v.extraKey = "继续", "Ctrl+S 保存"
		for _, level := range m.levels {
			hint := "固定使用该等级"
			switch level {
			case "":
				hint = "沿用宿主推理等级，按模型能力调整"
			case "auto":
				hint = "按角色和任务自动选择等级"
			case "off":
				hint = "关闭推理"
			case "max":
				hint = "最高推理等级，耗时和成本可能增加"
			}
			label := level
			if label == "" {
				label = "跟随宿主"
			} else if label == "auto" {
				label = "auto  自动"
			}
			add(label, hint, m.original.Thinking == level)
		}
	case applyStep:
		v.current = m.chosen.id
		if v.current == "" {
			v.current = m.chosen.name
		}
		v.section = "推理  ·  " + thinkingLabel(m.levels[m.levelIndex])
		v.footer = "暂存"
		if m.index == 1 {
			v.footer = "确认保存"
		}
		add("仅当前会话", "立即暂存，切换会话后失效", false)
		add("保存到项目", "写入 .devflow.json，包含其他暂存的角色设置", false)
	}
	return v.Render(width)
}

func validateChoice(models []modelOption, profile policy.Profile, host string) error {
	id := profile.Model
	if id == "" {
		id = host
	}
	for _, m := range models {
		if m.id != id {
			continue
		}
		if len(m.levels) == 0 || (profile.Thinking != "" && profile.Thinking != "auto" && !slices.Contains(m.levels, profile.Thinking)) {
			return fmt.Errorf("模型 %s 不支持所选推理等级", id)
		}
		return nil
	}
	return fmt.Errorf("模型 %s 已不在可用范围内", id)
}
