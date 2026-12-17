// types.go 定义「设置 › 阅读排版」宿主契约、隔离预览舞台状态、丝滑调参草稿生命周期与来源切换操作。
package reading

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/prefs"
	"plume/internal/core/appearance"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/markdownstyle"
)

type previewScene string

const (
	sceneDense previewScene = "dense"
	sceneDoc   previewScene = "doc"
	sceneCode  previewScene = "code"
)

// Host 定义阅读排版设置页与设置主壳之间的最小双向回调契约。
type Host struct {
	ReadPref         func() prefs.MarkdownStylePref
	SavePref         func(prefs.MarkdownStylePref)
	ResetPref        func()
	ReadInlineSpec   func() codetheme.InlineSpec
	SaveInlineColors func(lightBg, lightFg, darkBg, darkFg string)
	ReadCodeStyle    func() prefs.CodeStyle
	ReadBodyFontSize func() float32
	ReadUIFont       func(dark bool) string
	ReadSkinView     func() appearance.View
	InitialDark      func() bool
	SetDraft         func(prefs.MarkdownStyleDraftSnap)
	PushToast        func(ui.Toast)
}

// State 持有阅读排版设置页的响应式参数信号、独立预览舞台状态与未提交草稿句柄。
type State struct {
	activeViews int
	mountGen    uint64

	prefSig         *ui.Signal[prefs.MarkdownStyleSnapshot]
	paramsSig       *ui.Signal[markdownstyle.Parameters]
	previewProfSig  *ui.Signal[markdownstyle.Profile]
	inlineSpecSig   *ui.Signal[codetheme.InlineSpec]
	skinRevSig      *ui.Signal[uint64]
	resetGenSig     *ui.Signal[uint64]
	moreOpenSig     *ui.Signal[bool]
	previewDarkSig  *ui.Signal[bool]
	previewSceneSig *ui.Signal[previewScene]

	host          Host
	lastSavedSnap prefs.MarkdownStyleSnapshot
	hasSavedSnap  bool
	pendingSave   bool
	pendingPref   prefs.MarkdownStylePref
}

// NewState 创建阅读排版设置页状态实例（响应式信号随视图挂载惰性分配）。
func NewState() *State {
	return &State{}
}

func (st *State) readPref() prefs.MarkdownStylePref {
	if st.host.ReadPref != nil {
		return st.host.ReadPref().Normalized()
	}
	return prefs.DefaultMarkdownStyle()
}

func (st *State) readSkinView() appearance.View {
	if st.host.ReadSkinView != nil {
		return st.host.ReadSkinView()
	}
	return appearance.View{}
}

func (st *State) readInlineSpec() codetheme.InlineSpec {
	if st.host.ReadInlineSpec != nil {
		return st.host.ReadInlineSpec()
	}
	return codetheme.InlineSpec{
		Mode:    codetheme.InlineModeApp,
		LightBg: codetheme.DefaultInlineLightBg,
		LightFg: codetheme.DefaultInlineLightFg,
		DarkBg:  codetheme.DefaultInlineDarkBg,
		DarkFg:  codetheme.DefaultInlineDarkFg,
	}
}

func (st *State) readCodeStyle() prefs.CodeStyle {
	if st.host.ReadCodeStyle != nil {
		return st.host.ReadCodeStyle()
	}
	return prefs.CodeStyle{
		FontSize:     13,
		LineHeight:   1.55,
		LightThemeID: codetheme.DefaultLightID,
		DarkThemeID:  codetheme.DefaultDarkID,
		InlineCode:   st.readInlineSpec(),
	}
}

func (st *State) mount(host Host) uint64 {
	st.host = host
	pref := st.readPref()
	snap := pref.Snapshot()
	prof, meta := prefs.ResolveMarkdownStyleSnapshot(snap, st.readSkinView())
	initDark := host.InitialDark != nil && host.InitialDark()

	if st.prefSig == nil {
		st.prefSig = ui.NewSignal(snap)
		st.paramsSig = ui.NewSignal(meta.Params)
		st.previewProfSig = ui.NewSignal(prof)
		st.inlineSpecSig = ui.NewSignal(st.readInlineSpec())
		st.skinRevSig = ui.NewSignal(uint64(0))
		st.resetGenSig = ui.NewSignal(uint64(0))
		st.moreOpenSig = ui.NewSignal(false)
		st.previewDarkSig = ui.NewSignal(initDark)
		st.previewSceneSig = ui.NewSignal(sceneDense)

		st.lastSavedSnap = snap
		st.hasSavedSnap = true
		st.pendingSave = false
	}

	st.activeViews++
	st.mountGen++
	gen := st.mountGen
	ui.OnCleanup(func() {
		if st.activeViews > 0 {
			st.activeViews--
		}
		if st.activeViews == 0 {
			st.Deactivate()
			st.prefSig = nil
			st.paramsSig = nil
			st.previewProfSig = nil
			st.inlineSpecSig = nil
			st.skinRevSig = nil
			st.resetGenSig = nil
			st.moreOpenSig = nil
			st.previewDarkSig = nil
			st.previewSceneSig = nil
		} else if st.mountGen == gen {
			st.Deactivate()
		}
	})
	return gen
}

// SyncHost 在外部偏好、皮肤或插件变更时同步最新状态（拖动草稿期不覆盖用户进行中的调参）。
func (st *State) SyncHost(host Host) {
	if st == nil {
		return
	}
	st.host = host
	if st.prefSig == nil {
		return
	}
	if st.skinRevSig != nil {
		st.skinRevSig.Set(st.skinRevSig.Peek() + 1)
	}
	spec := st.readInlineSpec()
	if st.inlineSpecSig != nil && st.inlineSpecSig.Peek() != spec {
		st.inlineSpecSig.Set(spec)
	}
	if st.pendingSave {
		return
	}
	pref := st.readPref()
	snap := pref.Snapshot()
	st.lastSavedSnap = snap
	st.hasSavedSnap = true
	prof, meta := prefs.ResolveMarkdownStyleSnapshot(snap, st.readSkinView())
	if st.prefSig.Peek() != snap {
		st.prefSig.Set(snap)
	}
	if st.paramsSig.Peek() != meta.Params {
		st.paramsSig.Set(meta.Params)
	}
	if st.previewProfSig.Peek() != prof {
		st.previewProfSig.Set(prof)
	}
}

// FlushPendingSave 在离页、关窗或切换方案前立即收束未落盘的拖动草稿，确保不丢最后一次修改。
func (st *State) FlushPendingSave() {
	if st == nil || !st.pendingSave {
		return
	}
	pref := st.pendingPref.Normalized()
	st.pendingSave = false
	st.clearHostDraft()
	snap := pref.Snapshot()
	if st.hasSavedSnap && st.lastSavedSnap == snap {
		return
	}
	st.lastSavedSnap = snap
	st.hasSavedSnap = true
	if st.host.SavePref != nil {
		st.host.SavePref(pref)
	}
}

// Deactivate 在离开阅读排版页或关闭设置弹窗前收束未保存草稿并清空主窗临时预览草稿。
func (st *State) Deactivate() {
	if st == nil {
		return
	}
	st.FlushPendingSave()
	st.clearHostDraft()
	st.mountGen++
}

func (st *State) clearHostDraft() {
	if st.host.SetDraft != nil {
		st.host.SetDraft(prefs.MarkdownStyleDraftSnap{})
	}
}

func (st *State) setHostDraft(params markdownstyle.Parameters) {
	if st.host.SetDraft != nil {
		st.host.SetDraft(prefs.MarkdownStyleDraftSnap{Active: true, Params: params})
	}
}

func (st *State) commitPreference(next prefs.MarkdownStylePref) {
	n := next.Normalized()
	st.pendingSave = false
	st.clearHostDraft()
	snap := n.Snapshot()
	prof, meta := prefs.ResolveMarkdownStyleSnapshot(snap, st.readSkinView())
	st.prefSig.Set(snap)
	st.paramsSig.Set(meta.Params)
	st.previewProfSig.Set(prof)
	if !st.hasSavedSnap || st.lastSavedSnap != snap {
		st.lastSavedSnap = snap
		st.hasSavedSnap = true
		if st.host.SavePref != nil {
			st.host.SavePref(n)
		}
	}
}

// SelectPreset 切换至四套内置预设之一（保留最近自定义参数不丢失）。
func (st *State) SelectPreset(id markdownstyle.PresetID) {
	if st == nil || st.prefSig == nil || !id.Valid() {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	cur.Source = prefs.MarkdownBuiltin
	cur.Preset = id
	cur.LocalSource = prefs.MarkdownBuiltin
	cur.Plugin = nil
	st.commitPreference(cur)
	st.bumpResetGen()
}

// SelectCustom 切换至「自定义」方案（首次无自定义记录时复制当前生效参数）。
func (st *State) SelectCustom() {
	if st == nil || st.prefSig == nil {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	if cur.Custom == nil {
		cp := st.paramsSig.Peek().Normalized()
		cur.Custom = &cp
	}
	cur.Source = prefs.MarkdownCustom
	cur.LocalSource = prefs.MarkdownCustom
	cur.Plugin = nil
	st.commitPreference(cur)
	st.bumpResetGen()
}

// SelectPluginPreset 显式选用某外部皮肤插件提供的阅读排版建议。
func (st *State) SelectPluginPreset(pluginID, skinID string) {
	if st == nil || st.prefSig == nil {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	if cur.Source == prefs.MarkdownCustom && cur.Custom != nil {
		cur.LocalSource = prefs.MarkdownCustom
	} else if cur.Source == prefs.MarkdownBuiltin {
		cur.LocalSource = prefs.MarkdownBuiltin
	}
	cur.Source = prefs.MarkdownPlugin
	cur.Plugin = &prefs.MarkdownPluginRef{PluginID: pluginID, SkinID: skinID}
	st.commitPreference(cur)
	st.bumpResetGen()
}

// SetFollowSkin 开启或关闭「跟随当前激活皮肤」推荐排版；关闭时自动恢复至 LocalSource。
func (st *State) SetFollowSkin(on bool) {
	if st == nil || st.prefSig == nil {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	if on {
		if cur.Source == prefs.MarkdownCustom && cur.Custom != nil {
			cur.LocalSource = prefs.MarkdownCustom
		} else if cur.Source == prefs.MarkdownBuiltin {
			cur.LocalSource = prefs.MarkdownBuiltin
		}
		cur.Source = prefs.MarkdownSkin
		cur.Plugin = nil
	} else if cur.Source == prefs.MarkdownSkin {
		cur.Source = cur.LocalSource
	}
	st.commitPreference(cur)
	st.bumpResetGen()
}

// PreviewParam 在滑块拖动期间实时更新局部参数与预览舞台，自动切入「自定义」且零磁盘落盘。
func (st *State) PreviewParam(mutate func(*markdownstyle.Parameters)) {
	if st == nil || st.prefSig == nil || mutate == nil {
		return
	}
	nextParams := st.paramsSig.Peek()
	mutate(&nextParams)
	nextParams = nextParams.Normalized()

	cur := st.prefSig.Peek().ToPref()
	cp := nextParams
	cur.Custom = &cp
	cur.Source = prefs.MarkdownCustom
	cur.LocalSource = prefs.MarkdownCustom
	cur.Plugin = nil
	cur = cur.Normalized()

	st.pendingSave = true
	st.pendingPref = cur
	st.prefSig.Set(cur.Snapshot())
	st.paramsSig.Set(nextParams)
	st.previewProfSig.Set(markdownstyle.Resolve(nextParams))
	st.setHostDraft(nextParams)
}

// CommitParam 在一次滑块拖动结束或分段/开关点击时落盘提交自定义参数。
func (st *State) CommitParam(mutate func(*markdownstyle.Parameters)) {
	if st == nil || st.prefSig == nil || mutate == nil {
		return
	}
	nextParams := st.paramsSig.Peek()
	mutate(&nextParams)
	nextParams = nextParams.Normalized()

	cur := st.prefSig.Peek().ToPref()
	cp := nextParams
	cur.Custom = &cp
	cur.Source = prefs.MarkdownCustom
	cur.LocalSource = prefs.MarkdownCustom
	cur.Plugin = nil
	st.commitPreference(cur)
}

// SaveCustomInlineColors 更新自定义行内代码浅/深底色与前景色，并在前景色为自动跟随态时同步计算高可读字色。
func (st *State) SaveCustomInlineColors(dark bool, isBg bool, hex string) {
	if st == nil || st.inlineSpecSig == nil {
		return
	}
	cur := st.readInlineSpec()
	trimmed := strings.TrimSpace(hex)
	if trimmed == "" {
		return
	}
	lBg, lFg, dBg, dFg := cur.LightBg, cur.LightFg, cur.DarkBg, cur.DarkFg
	if dark {
		if isBg {
			if strings.EqualFold(dFg, codetheme.ReadableInk(dBg)) {
				dFg = codetheme.ReadableInk(trimmed)
			}
			dBg = trimmed
		} else {
			dFg = trimmed
		}
	} else {
		if isBg {
			if strings.EqualFold(lFg, codetheme.ReadableInk(lBg)) {
				lFg = codetheme.ReadableInk(trimmed)
			}
			lBg = trimmed
		} else {
			lFg = trimmed
		}
	}
	if st.host.SaveInlineColors != nil {
		st.host.SaveInlineColors(lBg, lFg, dBg, dFg)
	}
	cur.LightBg, cur.LightFg, cur.DarkBg, cur.DarkFg = lBg, lFg, dBg, dFg
	st.inlineSpecSig.Set(cur)
}

// ResetAll 恢复默认「通透」方案并清除自定义覆盖与插件关联。
func (st *State) ResetAll(m locales.Messages) {
	if st == nil || st.prefSig == nil {
		return
	}
	st.pendingSave = false
	st.clearHostDraft()
	def := prefs.DefaultMarkdownStyle()
	if st.host.ResetPref != nil {
		st.host.ResetPref()
	} else if st.host.SavePref != nil {
		st.host.SavePref(def)
	}
	snap := def.Snapshot()
	st.lastSavedSnap = snap
	st.hasSavedSnap = true
	prof, meta := prefs.ResolveMarkdownStyleSnapshot(snap, st.readSkinView())
	st.prefSig.Set(snap)
	st.paramsSig.Set(meta.Params)
	st.previewProfSig.Set(prof)
	st.inlineSpecSig.Set(st.readInlineSpec())
	st.bumpResetGen()
	if st.host.PushToast != nil {
		st.host.PushToast(ui.Toast{Title: m.SettingsReadingResetToast(), Type: "success"})
	}
}

func (st *State) bumpResetGen() {
	if st.resetGenSig != nil {
		st.resetGenSig.Set(st.resetGenSig.Peek() + 1)
	}
}

// PresetDisplayName 返回指定内置预设的本地化展示名称。
func PresetDisplayName(m locales.Messages, id markdownstyle.PresetID) string {
	switch id {
	case markdownstyle.PresetCodex:
		return m.SettingsReadingPresetCodex()
	case markdownstyle.PresetMinimal:
		return m.SettingsReadingPresetMinimal()
	case markdownstyle.PresetCompact:
		return m.SettingsReadingPresetCompact()
	default:
		return m.SettingsReadingPresetAiry()
	}
}
