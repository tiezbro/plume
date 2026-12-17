// settings_model.go 定义 native_settings 的视图模型解析、跨修订 UI 持久态、命令提取、脏态比对与模型目录识别。
package pluginsurface

import (
	"fmt"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"
)

// nativeSettingsUIState 保存单份 native_settings 文档的跨 Revision 本地交互态（当前标签页与模型搜索词）。
// 仅在 SetSurfaces 确认文档被移除时清理，避免插件推送状态刷新时丢失当前页签或筛选词。
type nativeSettingsUIState struct {
	activeTab  *ui.Signal[int]
	modelQuery *ui.Signal[string]
}

func newNativeSettingsUIState() *nativeSettingsUIState {
	return &nativeSettingsUIState{
		activeTab:  ui.NewSignal(0),
		modelQuery: ui.NewSignal(""),
	}
}

// settingsViewModel 是由 uischema.Document 纯解析得到的原生设置页布局模型。
type settingsViewModel struct {
	dashboard     bool
	kpis          []uischema.Node
	alerts        []uischema.Node
	headerActions []uischema.Node
	preambleOther []uischema.Node
	tabs          []settingsTab
	flatGroups    []settingsGroup
}

type settingsTab struct {
	label  string
	groups []settingsGroup
}

type settingsGroup struct {
	headerRow     *uischema.Node
	primarySubmit *uischema.Node
	nodes         []uischema.Node
}

func parseSettingsViewModel(doc uischema.Document) settingsViewModel {
	labeledDividers := 0
	for _, n := range doc.Nodes {
		if isLabeledDivider(n) {
			labeledDividers++
		}
	}
	if labeledDividers < 2 {
		return settingsViewModel{flatGroups: splitSettingsGroups(doc.Nodes)}
	}

	vm := settingsViewModel{dashboard: true}
	var preamble, curNodes []uischema.Node
	var curLabel string
	inTabs := false

	flushTab := func() {
		if !inTabs {
			return
		}
		vm.tabs = append(vm.tabs, settingsTab{label: curLabel, groups: splitSettingsGroups(curNodes)})
		curNodes = nil
	}

	for _, n := range doc.Nodes {
		if isLabeledDivider(n) {
			flushTab()
			inTabs = true
			curLabel = strings.TrimSpace(n.Label)
			continue
		}
		if !inTabs {
			preamble = append(preamble, n)
		} else {
			curNodes = append(curNodes, n)
		}
	}
	flushTab()
	classifyPreamble(preamble, &vm)
	return vm
}

func classifyPreamble(preamble []uischema.Node, vm *settingsViewModel) {
	if len(preamble) == 0 {
		return
	}
	kvCount := 0
	for _, n := range preamble {
		if n.Kind == uischema.NodeKV {
			kvCount++
		}
	}
	useKPIs := kvCount >= 2 && kvCount <= 3

	for _, n := range preamble {
		switch n.Kind {
		case uischema.NodeDivider:
			// 仪表盘顶部区块自带固定视觉间距，忽略前导无标签分割线。
		case uischema.NodeKV:
			if useKPIs {
				vm.kpis = append(vm.kpis, n)
			} else {
				vm.preambleOther = append(vm.preambleOther, n)
			}
		case uischema.NodeCallout:
			vm.alerts = append(vm.alerts, n)
		case uischema.NodeButton:
			vm.headerActions = append(vm.headerActions, n)
		case uischema.NodeRow:
			if isButtonOnlyRow(n) {
				vm.headerActions = append(vm.headerActions, n.Children...)
			} else {
				vm.preambleOther = append(vm.preambleOther, n)
			}
		default:
			vm.preambleOther = append(vm.preambleOther, n)
		}
	}
}

func splitSettingsGroups(nodes []uischema.Node) []settingsGroup {
	if len(nodes) == 0 {
		return nil
	}
	var groups []settingsGroup
	var cur []uischema.Node
	flush := func() {
		if len(cur) == 0 {
			return
		}
		if g := buildSettingsGroup(cur); g.headerRow != nil || g.primarySubmit != nil || len(g.nodes) > 0 {
			groups = append(groups, g)
		}
		cur = nil
	}
	for _, n := range nodes {
		if n.Kind == uischema.NodeDivider && strings.TrimSpace(n.Label) == "" {
			flush()
			continue
		}
		cur = append(cur, n)
	}
	flush()
	return groups
}

func buildSettingsGroup(chunk []uischema.Node) settingsGroup {
	var g settingsGroup
	rest := chunk
	if len(rest) > 0 && isGroupHeaderRow(rest[0]) {
		hd := rest[0]
		g.headerRow = &hd
		rest = rest[1:]
	}
	for _, n := range rest {
		if g.primarySubmit == nil {
			if n.Kind == uischema.NodeButton && n.Style == uischema.StylePrimary {
				btn := n
				g.primarySubmit = &btn
				continue
			}
			if n.Kind == uischema.NodeRow && len(n.Children) == 1 &&
				n.Children[0].Kind == uischema.NodeButton && n.Children[0].Style == uischema.StylePrimary {
				btn := n.Children[0]
				g.primarySubmit = &btn
				continue
			}
		}
		g.nodes = append(g.nodes, n)
	}
	return g
}

func isLabeledDivider(n uischema.Node) bool {
	return n.Kind == uischema.NodeDivider && strings.TrimSpace(n.Label) != ""
}

func isButtonOnlyRow(n uischema.Node) bool {
	if n.Kind != uischema.NodeRow || len(n.Children) == 0 {
		return false
	}
	for _, ch := range n.Children {
		if ch.Kind != uischema.NodeButton {
			return false
		}
	}
	return true
}

func isGroupHeaderRow(n uischema.Node) bool {
	if n.Kind != uischema.NodeRow || len(n.Children) < 2 {
		return false
	}
	hasLabel, hasBtn := false, false
	for _, ch := range n.Children {
		switch ch.Kind {
		case uischema.NodeBadge, uischema.NodeText:
			hasLabel = true
		case uischema.NodeButton:
			if ch.Style == uischema.StylePrimary {
				return false
			}
			hasBtn = true
		case uischema.NodeInput, uischema.NodeToggle, uischema.NodeSelect, uischema.NodeShortcut:
			return false
		}
	}
	return hasLabel && hasBtn
}

// extractInlineCommand 从提示文案中提取首个单行反引号命令（长度 3..80 字符），优先命中含空格的命令行。
func extractInlineCommand(text string) string {
	if !strings.ContainsRune(text, '`') {
		return ""
	}
	var fallback string
	for i := 0; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		ticks := 0
		for i+ticks < len(text) && text[i+ticks] == '`' {
			ticks++
		}
		if ticks > 1 {
			i += ticks
			continue
		}
		start := i + 1
		end := strings.IndexByte(text[start:], '`')
		if end < 0 {
			break
		}
		raw := text[start : start+end]
		i = start + end + 1
		if strings.ContainsAny(raw, "\r\n") {
			continue
		}
		cand := strings.TrimSpace(raw)
		n := utf8.RuneCountInString(cand)
		if n < 3 || n > 80 {
			continue
		}
		if strings.ContainsAny(cand, " \t") {
			return cand
		}
		if fallback == "" {
			fallback = cand
		}
	}
	return fallback
}

type settingsBodyItem struct {
	key          string
	progressRun  []uischema.Node
	singleNode   uischema.Node
	isProgressGp bool
}

func buildSettingsBodyItems(nodes []uischema.Node) []settingsBodyItem {
	if len(nodes) == 0 {
		return nil
	}
	var out []settingsBodyItem
	counts := make(map[string]int, len(nodes))
	for i := 0; i < len(nodes); {
		if nodes[i].Kind == uischema.NodeProgress {
			j := i + 1
			for j < len(nodes) && nodes[j].Kind == uischema.NodeProgress {
				j++
			}
			base := fmt.Sprintf("pg:%d", i)
			counts[base]++
			key := base
			if counts[base] > 1 {
				key = fmt.Sprintf("%s#%d", base, counts[base])
			}
			out = append(out, settingsBodyItem{key: key, progressRun: nodes[i:j], isProgressGp: true})
			i = j
			continue
		}
		base := nodeStructuralKey(nodes[i], i)
		counts[base]++
		key := base
		if counts[base] > 1 {
			key = fmt.Sprintf("%s#%d", base, counts[base])
		}
		out = append(out, settingsBodyItem{key: key, singleNode: nodes[i]})
		i++
	}
	return out
}

func settingsBodyItemsEqual(a, b []settingsBodyItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].key != b[i].key || a[i].isProgressGp != b[i].isProgressGp ||
			!reflect.DeepEqual(a[i].singleNode, b[i].singleNode) ||
			!reflect.DeepEqual(a[i].progressRun, b[i].progressRun) {
			return false
		}
	}
	return true
}

func findSettingsBodyItem(items []settingsBodyItem, key string) (settingsBodyItem, bool) {
	for i := range items {
		if items[i].key == key {
			return items[i], true
		}
	}
	return settingsBodyItem{}, false
}

// splitModelKV 识别结构化模型目录 KV 条目（如 "gpt-5-codex · 200k · 思考: low/medium/high"），
// 返回等宽模型 ID 与右侧元数据标签胶囊列表。
func splitModelKV(n uischema.Node) (modelID string, tags []string, isModel bool) {
	if n.Kind != uischema.NodeKV {
		return "", nil, false
	}
	val, ok := n.StringValue()
	if !ok {
		return "", nil, false
	}
	parts := strings.Split(val, " · ")
	if len(parts) < 2 {
		return "", nil, false
	}
	id := strings.TrimSpace(parts[0])
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return "", nil, false
	}
	for _, raw := range parts[1:] {
		if tag := strings.TrimSpace(raw); tag != "" {
			tags = append(tags, tag)
		}
	}
	if len(tags) == 0 {
		return "", nil, false
	}
	return id, tags, true
}

func countModelKVs(nodes []uischema.Node) int {
	n := 0
	for _, node := range nodes {
		if _, _, ok := splitModelKV(node); ok {
			n++
		}
	}
	return n
}

func matchesModelQuery(n uischema.Node, modelID, query string) bool {
	if query == "" {
		return true
	}
	val, _ := n.StringValue()
	return strings.Contains(strings.ToLower(n.Key), query) ||
		strings.Contains(strings.ToLower(modelID), query) ||
		strings.Contains(strings.ToLower(val), query)
}

func progressRatio(n uischema.Node) float32 {
	val, _ := n.NumberValue()
	maxV := n.EffectiveMax()
	if math.IsNaN(val) || math.IsInf(val, 0) || maxV <= 0 {
		return 0
	}
	return float32(min(1, max(0, val/maxV)))
}

func shouldUseSegmentedSelect(n uischema.Node) bool {
	if len(n.Options) < 2 || len(n.Options) > 5 {
		return false
	}
	for _, opt := range n.Options {
		if utf8.RuneCountInString(strings.TrimSpace(opt.Label)) > 8 {
			return false
		}
	}
	return true
}
