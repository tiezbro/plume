// types.go 定义「设置 › 交互动效」宿主契约、隔离预览工作台状态、丝滑调参草稿生命周期与插件/皮肤来源操作。
package motion

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/prefs"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/motion"
)

type previewNavItem string

const (
	previewAppearance previewNavItem = "appearance"
	previewModels     previewNavItem = "models"
	previewNotes      previewNavItem = "notes"
	previewPlan       previewNavItem = "plan"
)

// Host 定义交互动效设置页与设置主壳之间的最小双向回调契约。
type Host struct {
	ReadPref         func() prefs.InteractionMotionPref
	SavePref         func(prefs.InteractionMotionPref)
	ResetPref        func()
	ReadReduceMotion func() string
	SaveReduceMotion func(string)
	EffectiveReduced func() bool
	ReadSkinView     func() skinstudio.View
	SetDraft         func(prefs.MotionDraftSnap)
	PushToast        func(ui.Toast)
}

// State 持有交互动效设置页的响应式参数信号、独立预览工作台状态与未提交草稿句柄。
type State struct {
	activeViews int
	mountGen    uint64

	prefSig        *ui.Signal[prefs.MotionSnapshot]
	paramsSig      *ui.Signal[motion.Parameters]
	previewProfSig *ui.Signal[motion.Profile]
	reduceModeSig  *ui.Signal[string]
	reducedSig     *ui.Signal[bool]
	skinRevSig     *ui.Signal[uint64]
	resetGenSig    *ui.Signal[uint64]
	moreOpenSig    *ui.Signal[bool]

	// 微型预览工作台内部隔离状态（零外部会话/导航污染）。
	previewItemSig        *ui.Signal[previewNavItem]
	previewTabSig         *ui.Signal[string]
	previewToggleSig      *ui.Signal[bool]
	previewMenuOpenSig    *ui.Signal[bool]
	previewConfirmOpenSig *ui.Signal[bool]
	previewPinnedSig      *ui.Signal[bool]

	host          Host
	lastSavedSnap prefs.MotionSnapshot
	hasSavedSnap  bool
	pendingSave   bool
	pendingPref   prefs.InteractionMotionPref
}

// NewState 创建交互动效设置页状态实例（响应式信号随视图挂载惰性分配）。
func NewState() *State {
	return &State{}
}

func (st *State) readPref() prefs.InteractionMotionPref {
	if st.host.ReadPref != nil {
		return st.host.ReadPref().Normalized()
	}
	return prefs.DefaultInteractionMotion()
}

func (st *State) readSkinView() skinstudio.View {
	if st.host.ReadSkinView != nil {
		return st.host.ReadSkinView()
	}
	return skinstudio.View{}
}

func (st *State) readEffectiveReduced() bool {
	if st.host.EffectiveReduced != nil {
		return st.host.EffectiveReduced()
	}
	return false
}

func (st *State) readReduceMode() string {
	if st.host.ReadReduceMotion != nil {
		if m := strings.TrimSpace(st.host.ReadReduceMotion()); m != "" {
			return m
		}
	}
	return "system"
}

func (st *State) mount(host Host) uint64 {
	st.host = host
	pref := st.readPref()
	snap := pref.Snapshot()
	red := st.readEffectiveReduced()
	prof, meta := prefs.ResolveMotionSnapshot(snap, st.readSkinView(), red)

	if st.prefSig == nil {
		st.prefSig = ui.NewSignal(snap)
		st.paramsSig = ui.NewSignal(meta.Params)
		st.previewProfSig = ui.NewSignal(prof)
		st.reduceModeSig = ui.NewSignal(st.readReduceMode())
		st.reducedSig = ui.NewSignal(red)
		st.skinRevSig = ui.NewSignal(uint64(0))
		st.resetGenSig = ui.NewSignal(uint64(0))
		st.moreOpenSig = ui.NewSignal(false)

		st.previewItemSig = ui.NewSignal(previewAppearance)
		st.previewTabSig = ui.NewSignal("overview")
		st.previewToggleSig = ui.NewSignal(true)
		st.previewMenuOpenSig = ui.NewSignal(false)
		st.previewConfirmOpenSig = ui.NewSignal(false)
		st.previewPinnedSig = ui.NewSignal(false)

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
			st.reduceModeSig = nil
			st.reducedSig = nil
			st.skinRevSig = nil
			st.resetGenSig = nil
			st.moreOpenSig = nil
			st.previewItemSig = nil
			st.previewTabSig = nil
			st.previewToggleSig = nil
			st.previewMenuOpenSig = nil
			st.previewConfirmOpenSig = nil
			st.previewPinnedSig = nil
		} else if st.mountGen == gen {
			st.Deactivate()
		}
	})
	return gen
}

// SyncHost 在外部偏好、系统减少动态或皮肤插件变更时同步最新状态（拖动草稿期不覆盖用户进行中的调参）。
func (st *State) SyncHost(host Host) {
	if st == nil {
		return
	}
	st.host = host
	if st.prefSig == nil {
		return
	}
	red := st.readEffectiveReduced()
	mode := st.readReduceMode()
	if st.reduceModeSig != nil && st.reduceModeSig.Peek() != mode {
		st.reduceModeSig.Set(mode)
	}
	if st.reducedSig != nil && st.reducedSig.Peek() != red {
		st.reducedSig.Set(red)
	}
	if st.skinRevSig != nil {
		st.skinRevSig.Set(st.skinRevSig.Peek() + 1)
	}
	if st.pendingSave {
		// 拖动草稿期仅刷新减少动态效果对预览 Profile 的约束。
		st.previewProfSig.Set(motion.Resolve(st.paramsSig.Peek(), red))
		return
	}
	pref := st.readPref()
	snap := pref.Snapshot()
	st.lastSavedSnap = snap
	st.hasSavedSnap = true
	prof, meta := prefs.ResolveMotionSnapshot(snap, st.readSkinView(), red)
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

// Deactivate 在离开交互动效页或关闭设置弹窗前收束未保存草稿、清空主窗临时预览草稿并收起模拟浮层。
func (st *State) Deactivate() {
	if st == nil {
		return
	}
	st.FlushPendingSave()
	st.clearHostDraft()
	if st.previewMenuOpenSig != nil && st.previewMenuOpenSig.Peek() {
		st.previewMenuOpenSig.Set(false)
	}
	if st.previewConfirmOpenSig != nil && st.previewConfirmOpenSig.Peek() {
		st.previewConfirmOpenSig.Set(false)
	}
	st.mountGen++
}

// HasInternalOverlay 报告微型工作台当前是否打开了内部局部菜单或确认卡（供外层设置窗 Esc 让位判定）。
func (st *State) HasInternalOverlay() bool {
	if st == nil {
		return false
	}
	menuOpen := st.previewMenuOpenSig != nil && st.previewMenuOpenSig.Peek()
	confirmOpen := st.previewConfirmOpenSig != nil && st.previewConfirmOpenSig.Peek()
	return menuOpen || confirmOpen
}

// CloseInternalOverlay 收起微型工作台最上层的模拟弹层（优先确认卡，其次菜单），返回是否消费了该次操作。
func (st *State) CloseInternalOverlay() bool {
	if st == nil {
		return false
	}
	if st.previewConfirmOpenSig != nil && st.previewConfirmOpenSig.Peek() {
		st.previewConfirmOpenSig.Set(false)
		return true
	}
	if st.previewMenuOpenSig != nil && st.previewMenuOpenSig.Peek() {
		st.previewMenuOpenSig.Set(false)
		return true
	}
	return false
}

func (st *State) clearHostDraft() {
	if st.host.SetDraft != nil {
		st.host.SetDraft(prefs.MotionDraftSnap{})
	}
}

func (st *State) setHostDraft(params motion.Parameters) {
	if st.host.SetDraft != nil {
		st.host.SetDraft(prefs.MotionDraftSnap{Active: true, Params: params})
	}
}

// SelectPreset 切换至四套内置预设之一（保留最近自定义参数不丢失），并驱动微型工作台示范一次切换。
func (st *State) SelectPreset(id motion.PresetID) {
	if st == nil || st.prefSig == nil || !id.Valid() {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	cur.Source = prefs.MotionBuiltin
	cur.Preset = id
	cur.LocalSource = prefs.MotionBuiltin
	cur.Plugin = nil
	st.commitPreference(cur, true)
}

// SelectCustom 切换至「自定义」方案（首次无自定义记录时复制当前生效参数的可编辑副本）。
func (st *State) SelectCustom() {
	if st == nil || st.prefSig == nil {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	if cur.Custom == nil {
		cp := st.paramsSig.Peek().EditableCopy()
		cur.Custom = &cp
	}
	cur.Source = prefs.MotionCustom
	cur.LocalSource = prefs.MotionCustom
	cur.Plugin = nil
	st.commitPreference(cur, true)
}

// SelectPluginPreset 显式选用某外部皮肤插件提供的动效建议（记录 LocalSource 以便插件卸载时平滑回退）。
func (st *State) SelectPluginPreset(pluginID, skinID string) {
	if st == nil || st.prefSig == nil {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	if cur.Source == prefs.MotionCustom && cur.Custom != nil {
		cur.LocalSource = prefs.MotionCustom
	} else if cur.Source == prefs.MotionBuiltin {
		cur.LocalSource = prefs.MotionBuiltin
	}
	cur.Source = prefs.MotionPlugin
	cur.Plugin = &prefs.MotionPluginRef{PluginID: pluginID, SkinID: skinID}
	st.commitPreference(cur, true)
}

// SetFollowSkin 开启或关闭「跟随当前激活皮肤」推荐动效；关闭时自动恢复至 LocalSource。
func (st *State) SetFollowSkin(on bool) {
	if st == nil || st.prefSig == nil {
		return
	}
	st.FlushPendingSave()
	cur := st.prefSig.Peek().ToPref()
	if on {
		if cur.Source == prefs.MotionCustom && cur.Custom != nil {
			cur.LocalSource = prefs.MotionCustom
		} else if cur.Source == prefs.MotionBuiltin {
			cur.LocalSource = prefs.MotionBuiltin
		}
		cur.Source = prefs.MotionSkin
		cur.Plugin = nil
	} else if cur.Source == prefs.MotionSkin {
		cur.Source = cur.LocalSource
	}
	st.commitPreference(cur, true)
}

// PreviewParam 在滑块拖动期间实时更新局部参数与预览舞台，自动切换为「自定义」且零磁盘落盘、零跨窗通知。
func (st *State) PreviewParam(mutate func(*motion.Parameters)) {
	if st == nil || st.prefSig == nil || mutate == nil {
		return
	}
	nextParams := st.paramsSig.Peek().EditableCopy()
	mutate(&nextParams)
	nextParams = nextParams.Normalized()

	cur := st.prefSig.Peek().ToPref()
	cp := nextParams
	cur.Custom = &cp
	cur.Source = prefs.MotionCustom
	cur.LocalSource = prefs.MotionCustom
	cur.Plugin = nil
	cur = cur.Normalized()

	st.pendingSave = true
	st.pendingPref = cur
	st.prefSig.Set(cur.Snapshot())
	st.paramsSig.Set(nextParams)
	st.previewProfSig.Set(motion.Resolve(nextParams, st.readEffectiveReduced()))
	st.setHostDraft(nextParams)
}

// CommitParam 在一次滑块拖动结束或分段参数点击时落盘提交自定义参数，并驱动微型工作台体验最终效果。
func (st *State) CommitParam(mutate func(*motion.Parameters)) {
	if st == nil || st.prefSig == nil || mutate == nil {
		return
	}
	nextParams := st.paramsSig.Peek().EditableCopy()
	mutate(&nextParams)
	nextParams = nextParams.Normalized()

	cur := st.prefSig.Peek().ToPref()
	cp := nextParams
	cur.Custom = &cp
	cur.Source = prefs.MotionCustom
	cur.LocalSource = prefs.MotionCustom
	cur.Plugin = nil
	st.commitPreference(cur, true)
}

// SetReduceMotion 更新辅助功能「减少动态效果」三态偏好（独立于动效方案，立即生效）。
func (st *State) SetReduceMotion(mode string) {
	if st == nil || st.prefSig == nil {
		return
	}
	st.FlushPendingSave()
	if st.host.SaveReduceMotion != nil {
		st.host.SaveReduceMotion(mode)
	}
	red := st.readEffectiveReduced()
	if st.reduceModeSig != nil {
		st.reduceModeSig.Set(mode)
	}
	if st.reducedSig != nil {
		st.reducedSig.Set(red)
	}
	prof, _ := prefs.ResolveMotionSnapshot(st.prefSig.Peek(), st.readSkinView(), red)
	st.previewProfSig.Set(prof)
}

// ResetAll 恢复默认「清透」方案并清除自定义覆盖与插件关联（保留独立辅助功能 ReduceMotion）。
func (st *State) ResetAll(m locales.Messages) {
	if st == nil || st.prefSig == nil {
		return
	}
	st.pendingSave = false
	st.clearHostDraft()
	def := prefs.DefaultInteractionMotion()
	if st.host.ResetPref != nil {
		st.host.ResetPref()
	} else if st.host.SavePref != nil {
		st.host.SavePref(def)
	}
	snap := def.Snapshot()
	st.lastSavedSnap = snap
	st.hasSavedSnap = true
	prof, meta := prefs.ResolveMotionSnapshot(snap, st.readSkinView(), st.readEffectiveReduced())
	st.prefSig.Set(snap)
	st.paramsSig.Set(meta.Params)
	st.previewProfSig.Set(prof)
	if st.resetGenSig != nil {
		st.resetGenSig.Set(st.resetGenSig.Peek() + 1)
	}
	st.triggerDemoSwitch()
	if st.host.PushToast != nil {
		st.host.PushToast(ui.Toast{Title: m.SettingsMotionResetToast(), Type: "info"})
	}
}

func (st *State) commitPreference(pref prefs.InteractionMotionPref, demo bool) {
	norm := pref.Normalized()
	snap := norm.Snapshot()
	st.pendingSave = false
	st.clearHostDraft()
	changed := !st.hasSavedSnap || st.lastSavedSnap != snap
	st.lastSavedSnap = snap
	st.hasSavedSnap = true

	prof, meta := prefs.ResolveMotionSnapshot(snap, st.readSkinView(), st.readEffectiveReduced())
	st.prefSig.Set(snap)
	st.paramsSig.Set(meta.Params)
	st.previewProfSig.Set(prof)
	if changed && st.host.SavePref != nil {
		st.host.SavePref(norm)
	}
	if demo {
		st.triggerDemoSwitch()
	}
}

// triggerDemoSwitch 在微型工作台没有弹出模拟浮层时做一次柔和的页面切换示范，帮助用户直觉感受方案变化。
func (st *State) triggerDemoSwitch() {
	if st.previewItemSig == nil || st.HasInternalOverlay() {
		return
	}
	switch st.previewItemSig.Peek() {
	case previewAppearance:
		st.previewItemSig.Set(previewModels)
	case previewModels:
		st.previewItemSig.Set(previewAppearance)
	case previewNotes:
		st.previewItemSig.Set(previewPlan)
	default:
		st.previewItemSig.Set(previewNotes)
	}
}

// PresetDisplayName 返回指定内置方案的本地化名称。
func PresetDisplayName(m locales.Messages, id motion.PresetID) string {
	switch id {
	case motion.PresetBreathe:
		return m.SettingsMotionPresetBreathe()
	case motion.PresetFocus:
		return m.SettingsMotionPresetFocus()
	case motion.PresetInstant:
		return m.SettingsMotionPresetInstant()
	default:
		return m.SettingsMotionPresetClear()
	}
}
