// ext_chat_memory_modal.go 渲染上下文用量弹层中点击「记忆文件」打开的只读查看抽屉/弹窗：
// 展示记忆类型徽标、完整文件路径、最后进入提示词时间、字符数统计与只读 Markdown/文本正文。
package extensions

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

const (
	maxMemoryPreviewLines = 800
	maxMemoryPreviewBytes = 128 * 1024
)

// MemoryModalHost 向记忆文件只读预览弹窗注入外部打开与复制回调（零 *state.App 耦合）。
type MemoryModalHost struct {
	Revision   *ui.Signal[uint64]
	Icons      Icons
	OnOpenPath func(path string) error
	OnCopyText func(text string)
}

type bridgeKey[K comparable] struct {
	ctx *ui.Context
	key K
}

type stateBridge[K comparable, V any] struct {
	m sync.Map // map[bridgeKey[K]]*bridgeEntry[V]（零互斥锁，按 ui.Context 与状态指针隔离）
}

type bridgeEntry[V any] struct {
	val  V
	refs int
}

func (b *stateBridge[K, V]) acquire(key K, initFn func() V) V {
	bk := bridgeKey[K]{ctx: ui.Current(), key: key}
	var ent *bridgeEntry[V]
	if raw, ok := b.m.Load(bk); ok {
		ent = raw.(*bridgeEntry[V])
	} else {
		cand := &bridgeEntry[V]{val: initFn()}
		actual, _ := b.m.LoadOrStore(bk, cand)
		ent = actual.(*bridgeEntry[V])
	}
	ent.refs++
	ui.OnCleanup(func() {
		ent.refs--
		if ent.refs <= 0 {
			b.m.CompareAndDelete(bk, ent)
		}
	})
	return ent.val
}

func (b *stateBridge[K, V]) forEach(key K, fn func(V)) {
	var list []V
	b.m.Range(func(k, v any) bool {
		if k.(bridgeKey[K]).key == key {
			list = append(list, v.(*bridgeEntry[V]).val)
		}
		return true
	})
	for _, v := range list {
		fn(v)
	}
}

type memoryModalSignals struct {
	st   *stateext.MemoryPreviewState
	open *ui.Signal[bool]
	rev  *ui.Signal[uint64]
}

var memModalBridge stateBridge[*stateext.MemoryPreviewState, *memoryModalSignals]

func acquireMemoryModalSignals(st *stateext.MemoryPreviewState) *memoryModalSignals {
	return memModalBridge.acquire(st, func() *memoryModalSignals {
		return &memoryModalSignals{st: st, open: ui.NewSignal(st.Open), rev: ui.NewSignal[uint64](0)}
	})
}

func (m *memoryModalSignals) sync() {
	if m == nil || m.st == nil {
		return
	}
	m.open.Set(m.st.Open)
	m.rev.Update(func(v uint64) uint64 { return v + 1 })
}

// SyncMemoryPreviewState 在外部宿主打开、关闭或更新 MemoryPreviewState 后同步推送至只读预览弹窗。
func SyncMemoryPreviewState(st *stateext.MemoryPreviewState) {
	if st != nil {
		memModalBridge.forEach(st, func(sig *memoryModalSignals) { sig.sync() })
	}
}

// BuildMemoryFileModal 渲染只读记忆文件查看弹窗（零 PressedOutside 冲突）。
func BuildMemoryFileModal(st *stateext.MemoryPreviewState, host MemoryModalHost) {
	if st == nil {
		return
	}
	lc := extmarket.NewLiveColors()
	r := lc.R
	sig := acquireMemoryModalSignals(st)
	extmarket.WatchExternalRevision(host.Revision, sig.sync)
	ic := host.Icons.Resolve()
	closeModal := extmarket.WithSync(st.Close, sig.sync)

	titleFn := extmarket.OnRev(sig.rev, func() string { return st.Title })
	kindFn := extmarket.OnRev(sig.rev, func() string { return st.Kind })
	hasPathFn := extmarket.OnRev(sig.rev, func() bool { return st.Path != "" })
	pathLineFn := extmarket.OnRev(sig.rev, func() string { return "文件路径：" + st.Path })
	hasCharsFn := extmarket.OnRev(sig.rev, func() bool { return st.Chars > 0 })
	charsLineFn := extmarket.OnRev(sig.rev, func() string { return fmt.Sprintf("内容规模：%d 字符", st.Chars) })
	loadErrFn := extmarket.OnRev(sig.rev, func() string { return st.LoadError })
	contentFn := extmarket.OnRev(sig.rev, func() string { return st.Content })
	canCopyFn := extmarket.OnRev(sig.rev, func() bool { return host.OnCopyText != nil && st.Content != "" })
	canOpenFn := extmarket.OnRev(sig.rev, func() bool { return host.OnOpenPath != nil && st.Path != "" })

	ui.Show(sig.open, func() {
		overlay.ModalDialog(overlay.ModalDialogSpec{
			BackdropKey: "ext-mem-modal-backdrop",
			DialogKey:   "ext-mem-modal-dialog",
			Label:       func() string { return st.Title },
			Width:       stateext.MemoryModalWidth,
			OnClose:     closeModal,
			Body: func() {
				ui.Column().Key("ext-mem-modal-shell").Style(
					s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(theme.Space20), s.Gap(theme.Space12),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Icon(ic.Brain).Style(s.Width(16), s.Height(16), s.TextColor(lc.Accent), s.NoShrink(true))
						ui.Text(titleFn).Style(
							s.FontSize(theme.FontH2), s.FontWeight(s.Weight(theme.WeightSemibold)),
							s.TextColor(lc.Ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						ui.DynamicOn(kindFn, func(kind string) {
							display.Badge(display.BadgeSpec{
								Text: func() string { return memoryKindLabel(kind) },
								Tone: display.BadgeInfo,
							})
						})
						display.Badge(display.BadgeSpec{
							Text:     locales.ExtMemoryReadOnly,
							Tone:     display.BadgeNeutral,
							Outlined: true,
						})
						action.IconButton(action.IconSpec{
							Key:      "ext-mem-modal-x",
							Icon:     ic.Close,
							Label:    locales.ExtClose,
							Size:     theme.HeightMD,
							IconSize: 14,
							OnClick:  closeModal,
						})
					})

					ui.Column().Key("ext-mem-meta").Style(
						s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space4), s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						ui.Show(hasPathFn, func() {
							ui.Text(pathLineFn).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(lc.InkMuted))
						})
						ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space12), s.Align(s.Center)).Children(func() {
							ui.Text(func() string {
								_ = sig.rev.Get()
								if ts := st.LastPromptedTime(); !ts.IsZero() {
									return "最后进入提示词时间：" + formatTimestamp(ts)
								}
								return "最后进入提示词时间：" + locales.ExtMemoryNeverPrompt()
							}).Style(s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(lc.Ink))
							ui.Show(hasCharsFn, func() {
								ui.Text(charsLineFn).Style(
									s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(lc.InkFaint),
								)
							})
						})
					})

					ui.DynamicOn(loadErrFn, func(errMsg string) {
						if errMsg != "" {
							feedback.Banner(feedback.BannerSpec{
								Key:    "ext-mem-err",
								Tone:   feedback.BannerDanger,
								Icon:   ic.Alert,
								Detail: func() string { return errMsg },
							})
						}
					})

					layout.NativeScroll("ext-mem-scroll", st.ScrollState(), layout.NativeScrollOptions{
						MinHeight: 180, MaxHeight: 380, Grow: true, TopInset: 4, BottomInset: func() float32 { return 4 },
					}, func() {
						ui.Column().Key("ext-mem-content").Style(s.Width(s.Fill), s.Padding(theme.Space12), s.Gap(theme.Space6)).Children(func() {
							ui.DynamicOn(contentFn, func(content string) {
								if strings.TrimSpace(content) == "" {
									ui.Text("该记忆文件当前为空。").Style(s.FontSize(theme.FontSmall), s.TextColor(lc.InkFaint))
									return
								}
								lines, truncated := sliceMemoryPreviewLines(content, maxMemoryPreviewLines, maxMemoryPreviewBytes)
								for i, line := range lines {
									buildMemoryReadOnlyLine(lc, i, line)
								}
								if truncated {
									feedback.Banner(feedback.BannerSpec{
										Key:  "ext-mem-truncated",
										Tone: feedback.BannerInfo,
										Icon: ic.Alert,
										Detail: func() string {
											return fmt.Sprintf("内容较长，仅预览前 %d 行（上限 %d KiB）；请点击下方「%s」查看完整文件。", len(lines), maxMemoryPreviewBytes/1024, locales.ExtOpenExternal())
										},
									})
								}
							})
						})
					}).Style(
						s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
						}),
					)

					ui.Row().Key("ext-mem-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Show(canCopyFn, func() {
							action.Button(action.ButtonSpec{
								Key:     "ext-mem-copy",
								Label:   locales.ExtCopy,
								Icon:    ic.Copy,
								Tone:    action.ToneOutline,
								Size:    action.SizeMD,
								OnClick: func() { host.OnCopyText(st.Content) },
							})
						})
						ui.Show(canOpenFn, func() {
							action.Button(action.ButtonSpec{
								Key:   "ext-mem-open-ext",
								Label: locales.ExtOpenExternal,
								Icon:  ic.ExternalLink,
								Tone:  action.ToneOutline,
								Size:  action.SizeMD,
								OnClick: func() {
									if err := host.OnOpenPath(st.Path); err != nil {
										st.LoadError = err.Error()
										sig.sync()
									}
								},
							})
						})
						ui.Spacer()
						overlay.DialogActionButton("ext-mem-close", locales.ExtClose(), overlay.DialogToneSecondary, false, closeModal)
					})
				})
			},
		})
	})
}

// sliceMemoryPreviewLines 按最大行数与最大字节数安全截断记忆正文（不撕裂 UTF-8，且零全量扫描大文件）。
func sliceMemoryPreviewLines(content string, maxLines, maxBytes int) ([]string, bool) {
	if maxLines <= 0 {
		maxLines = maxMemoryPreviewLines
	}
	if maxBytes <= 0 {
		maxBytes = maxMemoryPreviewBytes
	}
	truncated := false
	src := content
	if len(src) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(src[cut]) {
			cut--
		}
		src = src[:cut]
		truncated = true
	}
	lines := make([]string, 0, min(maxLines, 64))
	rest := src
	for {
		if len(lines) >= maxLines {
			truncated = true
			break
		}
		idx := strings.IndexByte(rest, '\n')
		if idx < 0 {
			lines = append(lines, strings.TrimSuffix(rest, "\r"))
			break
		}
		lines = append(lines, strings.TrimSuffix(rest[:idx], "\r"))
		rest = rest[idx+1:]
	}
	return lines, truncated
}

func buildMemoryReadOnlyLine(lc extmarket.LiveColors, idx int, line string) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		ui.Box().Key(fmt.Sprintf("ext-mem-ln-%d", idx)).Style(s.Height(theme.Space4))
		return
	}
	if strings.HasPrefix(trimmed, "#") {
		heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		ui.Text(heading).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(s.Weight(theme.WeightSemibold)),
			s.LineHeight(1.45), s.TextColor(lc.Ink),
		)
		return
	}
	ui.Text(line).Style(s.FontSize(theme.FontBody), s.LineHeight(1.55), s.TextColor(lc.InkMuted))
}

var memoryKindLabels = map[string]string{"user": "个人记忆", "learned": "项目经验", "summary": "自动摘要"}

func memoryKindLabel(kind string) string {
	if lbl, ok := memoryKindLabels[kind]; ok {
		return lbl
	}
	return "记忆文件"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if clean := strings.TrimSpace(v); clean != "" {
			return clean
		}
	}
	return ""
}

func mergeUniqueStrings(groups ...[]string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, grp := range groups {
		for _, raw := range grp {
			if clean := strings.TrimSpace(raw); clean != "" {
				if _, dup := seen[clean]; !dup {
					seen[clean] = struct{}{}
					out = append(out, clean)
				}
			}
		}
	}
	return out
}

func findSkillByPath(res skills.SkillLoadResult, path string) (skills.Skill, bool) {
	for _, sk := range res.Skills {
		if sk.Path == path {
			return sk, true
		}
	}
	return skills.Skill{}, false
}

func skillPathsOf(items []skills.Skill) []string {
	out := make([]string, len(items))
	for i, sk := range items {
		out[i] = sk.Path
	}
	return out
}

func buildSkillsEmptyBox(lc extmarket.LiveColors, title, subtitle, monoDir string) {
	ui.Column().Key("ext-skills-empty-box").Style(
		s.Width(s.Fill), s.Padding(theme.Space32, theme.Space24), s.Gap(theme.Space8), s.Align(s.Center), s.BorderWidth(1),
		theme.StyleOf(lc.R, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RCard), s.BorderColor(cur.LineSoft)) }),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(theme.FontTitle), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(lc.Ink))
		if subtitle != "" {
			ui.Text(subtitle).Style(s.FontSize(theme.FontSmall), s.TextColor(lc.InkMuted))
		}
		if monoDir != "" {
			ui.Text(monoDir).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(lc.InkFaint))
		}
	})
}

func dimColor(r ui.Reader[theme.Palette], dimmedFn func() bool, primary bool) func() s.Color {
	return func() s.Color {
		cur := r.Get()
		col := cur.InkMuted
		if primary {
			col = cur.Ink
		}
		if dimmedFn() {
			return col.Alpha(0.55)
		}
		return col
	}
}

func openSkillEditor(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, sk skills.Skill) {
	content := sk.Content
	if host.OnReadSkillFile != nil {
		raw, err := host.OnReadSkillFile(sk.Path)
		if !applyHubErr(st, err) {
			sig.SyncFromState()
			return
		}
		content = raw
	}
	st.ActionError = ""
	st.OpenSkillEditor(sk, content)
	sig.SyncFromState()
}

func toggleCollection(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, collectionID string, enabled bool) {
	if host.OnToggleCollection != nil {
		applyHubErr(st, host.OnToggleCollection(collectionID, enabled))
		sig.SyncFromState()
	}
}

func hubTabLabel(tab stateext.HubTab) string {
	switch stateext.NormalizeHubTab(tab) {
	case stateext.TabSkills:
		return locales.ExtTabSkills()
	case stateext.TabConnectors:
		return locales.ExtTabConnectors()
	default:
		return locales.ExtTabPlugins()
	}
}
