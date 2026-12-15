// ext_hub_overlays.go 渲染「扩展 / 插件市场」中心页的全部顶层浮层弹窗（含本地插件上传审阅与 Steward 确认）
// 及插件详情合成、回调构建与面包屑解析等辅助函数。
package extensions

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/oauth"
	"plume/internal/core/agent/runtime/mcp/store"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// BuildHubOverlays 渲染扩展中心页的全部顶层模态弹窗与二次确认框（含本地上传审阅与 Steward 授权，零 PressedOutside 冲突）。
func BuildHubOverlays(st *stateext.HubState, host HubHost) {
	if st == nil {
		return
	}
	st.EnsureInit()
	r := theme.Reader()
	sig, _ := extmarket.AcquireHubSignals(st)
	extmarket.WatchExternalRevision(host.Revision, sig.SyncFromState)
	ic := host.Icons.Resolve()

	buildSkillTrashConfirm(r, st, sig, host, ic)
	buildSkillEditorDialog(r, st, sig, host, ic)
	buildDeleteServerConfirm(r, st, sig, host, ic)
	buildServerEditorDialog(r, st, sig, host, ic)
	extmarket.BuildLocalUploadReviewDialog(st, confirmLocalUploadCallback(host))
	extmarket.BuildStewardConfirmDialog(st, host.OnClaimSteward)
}

func buildSkillTrashConfirm(r ui.Reader[theme.Palette], st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, ic Icons) {
	ui.Show(sig.TrashOpen, func() {
		target := st.TrashTarget
		if target == nil {
			return
		}
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			BackdropKey:  "ext-skill-trash-backdrop",
			DialogKey:    "ext-skill-trash-dialog",
			Label:        locales.ExtSkillTrashTitle(),
			Width:        420,
			Icon:         ic.Trash,
			IconColor:    r.Peek().Danger,
			Title:        fmt.Sprintf("将技能「%s」移至废纸篓？", target.Name),
			Detail:       locales.ExtSkillTrashDetail() + "\n路径：" + target.Path,
			CancelKey:    "ext-skill-trash-cancel",
			CancelLabel:  locales.ExtCancel,
			ConfirmKey:   "ext-skill-trash-confirm",
			ConfirmLabel: locales.ExtSkillTrashConfirm(),
			ConfirmTone:  overlay.DialogToneDanger,
			OnCancel:     extmarket.WithSync(st.CloseTrashConfirm, sig.SyncFromState),
			OnConfirm: func() {
				path, name := target.Path, target.Name
				st.CloseTrashConfirm()
				if host.OnTrashSkill != nil {
					if err := host.OnTrashSkill(path); err != nil {
						st.ActionError = err.Error()
						sig.SyncFromState()
						return
					}
					st.ActionError, st.ActionNotice = "", fmt.Sprintf("已将技能「%s」移至废纸篓。", name)
				}
				sig.SyncFromState()
			},
		})
	})
}

func buildSkillEditorDialog(r ui.Reader[theme.Palette], st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, ic Icons) {
	lc := extmarket.NewLiveColors()
	ui.Show(sig.SkillEditorOpen, func() {
		ed := &st.SkillEditor
		ui.Watch(sig.SkillEditorFocus.Get, func(cur, _ string) { ed.FocusField = cur })

		overlay.ModalDialog(overlay.ModalDialogSpec{
			BackdropKey: "ext-skill-ed-backdrop",
			DialogKey:   "ext-skill-ed-dialog",
			Label:       locales.ExtSkillEditTitle,
			Width:       stateext.SkillEditorWidth,
			BlockClose:  sig.SkillEditorSaving.Peek,
			OnEscape: func() bool {
				if sig.SkillEditorFocus.Peek() == "content" {
					ed.FocusField = "dialog"
					sig.SkillEditorFocus.Set("dialog")
					return true
				}
				return false
			},
			OnClose: extmarket.WithSync(ed.Close, sig.SyncFromState),
			Body: func() {
				shell := ui.Column().Key("ext-skill-ed-shell").
					Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(theme.Space20), style.Gap(theme.Space12))
				shell.Children(func() {
					// 使用与文本域平级的零尺寸焦点锚点，确保设 FocusBind("dialog") 时焦点真正离开文本域而非停留在子孙节点。
					ui.Box().Key("ext-skill-ed-focus-anchor").Style(style.Position(style.Absolute), style.Width(0), style.Height(0)).FocusBind(sig.SkillEditorFocus, "dialog")
					ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Align(style.Center), style.Gap(theme.Space8)).Children(func() {
						ui.Icon(ic.Edit).Style(style.Width(16), style.Height(16), style.TextColor(lc.InkMuted), style.NoShrink(true))
						skillName := ed.SkillName
						ui.Text(func() string {
							return fmt.Sprintf("%s · %s", locales.ExtSkillEditTitle(), skillName)
						}).Style(
							style.FontSize(theme.FontH2),
							style.FontWeight(style.Weight(theme.WeightSemibold)),
							style.TextColor(lc.Ink),
						)
					})
					ui.Text(ed.SkillPath).Style(style.Font("monospace"), style.FontSize(theme.FontLabel), style.TextColor(lc.InkFaint), style.SingleLine(true))
					ui.Box().Key("ext-skill-ed-box").Style(
						style.Width(style.Fill), style.Grow(1), style.MinHeight(220),
						style.Padding(theme.Space8, theme.Space10), style.BorderWidth(1), lc.FieldBox(),
					).Children(func() {
						ui.TextAreaBase(sig.SkillEditorContent).
							OnChange(func() {
								ed.Content = sig.SkillEditorContent.Peek()
								ed.Error = ""
								sig.SkillEditorError.Set("")
							}).
							OnTextKey(func(k ui.TextKey) bool {
								if k.Mods == 0 && k.Key == ui.KeyEscape {
									ed.FocusField = "dialog"
									sig.SkillEditorFocus.Set("dialog")
									return true
								}
								return false
							}).
							Key("ext-skill-ed-content").
							Ref(&ed.ContentHandle).
							FocusBind(sig.SkillEditorFocus, "content").
							Style(
								style.Width(style.Fill), style.MinHeight(200), style.MaxHeight(340),
								style.Font("monospace"), style.FontSize(theme.FontControl),
								style.LineHeight(1.45), style.TextColor(lc.Ink),
							).
							Label(locales.ExtSkillEditTitle).
							ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
					})
					ui.Show(func() bool { return sig.SkillEditorError.Get() != "" }, func() {
						ui.Text(sig.SkillEditorError).Style(style.FontSize(theme.FontCaption), style.TextColor(lc.Danger))
					})
					ui.Row().Key("ext-skill-ed-footer").Style(style.Width(style.Fill), style.NoShrink(true), style.Justify(style.End), style.Gap(theme.Space8)).Children(func() {
						action.Button(action.ButtonSpec{
							Key:      "ext-skill-ed-cancel",
							Label:    locales.ExtCancel,
							Tone:     action.ToneSecondary,
							Size:     action.SizeXL,
							Disabled: sig.SkillEditorSaving.Get,
							OnClick:  extmarket.WithSync(ed.Close, sig.SyncFromState),
						})
						action.Button(action.ButtonSpec{
							Key:   "ext-skill-ed-save",
							Label: locales.ExtSave,
							Tone:  action.TonePrimary,
							Size:  action.SizeXL,
							Disabled: func() bool {
								return sig.SkillEditorSaving.Get() || strings.TrimSpace(sig.SkillEditorContent.Get()) == ""
							},
							OnClick: func() {
								ed.Content = sig.SkillEditorContent.Peek()
								if host.OnSaveSkillFile == nil {
									ed.Close()
									sig.SyncFromState()
									return
								}
								ed.Saving = true
								sig.SkillEditorSaving.Set(true)
								err := host.OnSaveSkillFile(ed.SkillPath, ed.Content)
								ed.Saving = false
								sig.SkillEditorSaving.Set(false)
								if err != nil {
									ed.Error = err.Error()
									sig.SkillEditorError.Set(ed.Error)
									return
								}
								st.ActionError, st.ActionNotice = "", fmt.Sprintf("已保存技能「%s」。", ed.SkillName)
								ed.Close()
								sig.SyncFromState()
							},
						})
					})
				})
			},
		})
	})
}

func buildDeleteServerConfirm(r ui.Reader[theme.Palette], st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, ic Icons) {
	ui.Show(sig.DeleteServerOpen, func() {
		target := st.DeleteServerTarget
		if target == nil {
			return
		}
		overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
			BackdropKey:  "ext-srv-del-backdrop",
			DialogKey:    "ext-srv-del-dialog",
			Label:        locales.ExtConnectorDeleteTitle(),
			Width:        420,
			Icon:         ic.Trash,
			IconColor:    r.Peek().Danger,
			Title:        fmt.Sprintf("删除连接器「%s」？", target.Name),
			Detail:       locales.ExtConnectorDeleteDesc(),
			CancelKey:    "ext-srv-del-cancel",
			CancelLabel:  locales.ExtCancel,
			ConfirmKey:   "ext-srv-del-confirm",
			ConfirmLabel: locales.ExtDelete(),
			ConfirmTone:  overlay.DialogToneDanger,
			OnCancel:     extmarket.WithSync(st.CloseDeleteServerConfirm, sig.SyncFromState),
			OnConfirm: func() {
				id, name := target.ID, target.Name
				st.CloseDeleteServerConfirm()
				if host.OnDeleteServer != nil {
					if err := host.OnDeleteServer(id); err != nil {
						st.ActionError = err.Error()
						sig.SyncFromState()
						return
					}
					st.ActionError, st.ActionNotice = "", fmt.Sprintf("已删除连接器「%s」。", name)
				}
				sig.SyncFromState()
			},
		})
	})
}

func detailCallbacksFor(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, entry coremarket.Entry) extmarket.DetailCallbacks {
	meta := host.pluginMeta()[entry.ID]
	info, _ := lookupPluginDetailInfo(host, entry.ID)
	src, hasSrc := findPluginSource(host.pluginSources(), entry.ID)
	pluginDir := firstNonEmpty(meta.Dir, info.Dir, src.Dir)
	hasInlineSettings := meta.HasInlineSettings || info.HasInlineSettings
	cb := extmarket.DetailCallbacks{
		OnBack:      extmarket.WithSync(st.Market.CloseDetail, sig.SyncFromState),
		OnInstall:   host.OnInstallMarketEntry,
		OnUninstall: host.OnUninstallMarketEntry,
		OnGoToInstalled: func(tab stateext.HubTab) {
			st.SetTab(tab)
			st.Market.SetFilter(tab, stateext.FilterInstalled)
			sig.SyncFromState()
		},
		OnTryPrompt: host.OnTryMarketPrompt,
		OnOpenURL:   host.OnOpenURL,
		PluginDir:   pluginDir,
		ActiveOrigin: func() coremarket.PluginOrigin {
			if curSrc, ok := findPluginSource(host.pluginSources(), entry.ID); ok {
				return curSrc.Origin
			}
			return ""
		},
		Runtime:               firstNonEmpty(meta.Runtime, info.Runtime, entry.Runtime),
		ObserveScope:          firstNonEmpty(meta.Observe, info.Observe),
		ManageScope:           firstNonEmpty(meta.Manage, info.Manage),
		ExtraPermissions:      mergeUniqueStrings(meta.Capabilities, info.Permissions),
		StewardActivePluginID: host.stewardActiveID,
		StewardDisplayName:    host.stewardDisplayName,
		ReadmeFunc: func() (string, bool, string) {
			return lookupDetailReadme(st, entry), st.Market.ReadmeLoading == entry.ID, st.Market.ReadmeError
		},
		HasSettings:          meta.HasSettings || hasInlineSettings || info.HasSettings,
		OnClaimSteward:       host.OnClaimSteward,
		OnStopSteward:        host.OnStopSteward,
		OnOpenPluginSettings: host.OnOpenPluginSettings,
		PluginEnabled: func() (enabled bool, canToggle bool) {
			if entry.Kind != coremarket.KindPlugin || host.OnTogglePlugin == nil {
				return false, false
			}
			curMeta, ok := host.pluginMeta()[entry.ID]
			if !ok || curMeta.LocalTrustPending || (curMeta.Status == "" && curMeta.Phase == "" && !curMeta.DesiredEnabled) {
				return false, false
			}
			return curMeta.DesiredEnabled, true
		},
		ServiceConflicts: func() []stateext.PluginServiceConflict {
			if curMeta, ok := host.pluginMeta()[entry.ID]; ok {
				return curMeta.ServiceConflicts
			}
			return nil
		},
	}
	if entry.Kind == coremarket.KindPlugin && host.OnTogglePlugin != nil {
		id := entry.ID
		cb.OnTogglePlugin = func(enabled bool) error {
			return host.OnTogglePlugin(id, enabled)
		}
	}
	if hasSrc && src.Origin == coremarket.OriginLocal && host.OnUninstallLocalPlugin != nil {
		id := entry.ID
		cb.OnUninstallLocal = func() {
			if err := host.OnUninstallLocalPlugin(id); err != nil {
				st.ActionError = err.Error()
				sig.SyncFromState()
				return
			}
			st.Market.CloseDetail()
			sig.SyncFromState()
		}
	}
	if hasInlineSettings && host.BuildPluginInlineSettings != nil {
		id := entry.ID
		cb.BuildInlineSettings = func() bool { return host.BuildPluginInlineSettings(id) }
	}
	return cb
}

func connectorScopeLabel(item stateext.ConnectorItem) string {
	switch item.Config.ManagedBy {
	case mcp.ManagedByExternal:
		if lbl := strings.TrimSpace(item.ExternalLabel); lbl != "" {
			return lbl + " 资源库"
		}
		return "Magpie 资源库"
	case mcp.ManagedByPlugin:
		if item.Config.Plugin != "" {
			return "插件 · " + item.Config.Plugin
		}
		return "插件托管"
	default:
		if item.Config.Scope == store.ScopeProject {
			return "项目级"
		}
		return "用户级"
	}
}

func confirmLocalUploadCallback(host HubHost) func(extmarket.LocalUploadApproval) error {
	return host.OnConfirmLocalUpload
}

func buildHubNotices(_ *stateext.HubState, sig *extmarket.HubSignals, ic Icons) {
	render := func(boxKey, bannerKey string, tone feedback.BannerTone, icon *ui.SVG, textSig *ui.Signal[string]) {
		ui.DynamicOn(func() string { return strings.TrimSpace(textSig.Get()) }, func(msg string) {
			if msg == "" {
				return
			}
			ui.Box().Key(boxKey).Style(style.Width(style.Fill), style.Padding(theme.Space12, 0, 0, 0)).Children(func() {
				feedback.Banner(feedback.BannerSpec{
					Key:    bannerKey,
					Tone:   tone,
					Icon:   icon,
					Detail: func() string { return msg },
				})
			})
		})
	}
	render("ext-hub-err", "ext-hub-err-banner", feedback.BannerDanger, ic.Alert, sig.ActionError)
	render("ext-hub-note", "ext-hub-note-banner", feedback.BannerInfo, ic.Check, sig.ActionNotice)
}

func resolveBreadcrumbLeaf(st *stateext.HubState, host HubHost) string {
	if focused := strings.TrimSpace(st.Market.FocusedEntryID); focused != "" {
		if entry, ok := resolveDetailEntry(st, host, focused); ok && strings.TrimSpace(entry.Name) != "" {
			return entry.Name
		}
		return focused
	}
	if st.DrillCollectionID != "" {
		for _, col := range host.skillResult().Collections {
			if col.ID == st.DrillCollectionID {
				return firstNonEmpty(col.Label, col.ID)
			}
		}
		return st.DrillCollectionID
	}
	return ""
}

// resolveDetailEntry 优先从在线市场目录查找条目；未命中时从已发现本地/开发插件来源与元数据合成 coremarket.Entry。
func resolveDetailEntry(st *stateext.HubState, host HubHost, focusedID string) (coremarket.Entry, bool) {
	if entry, ok := st.Market.Catalog.FindEntry(focusedID); ok {
		return entry, true
	}
	_, hasSrc := findPluginSource(host.pluginSources(), focusedID)
	meta, hasMeta := host.pluginMeta()[focusedID]
	info, hasInfo := lookupPluginDetailInfo(host, focusedID)
	inst, hasInst := st.Market.Catalog.IsInstalled(focusedID)
	if !hasSrc && !hasMeta && !hasInfo && !hasInst {
		return coremarket.Entry{}, false
	}
	kind := coremarket.KindPlugin
	if !hasSrc && !hasMeta && !hasInfo && inst.Kind != "" {
		kind = inst.Kind
	}
	rt := firstNonEmpty(info.Runtime, meta.Runtime)
	proto := info.ProtocolVersion
	if proto <= 0 && kind == coremarket.KindPlugin && (rt != "" || hasSrc || hasMeta || hasInfo) {
		proto = coremarket.ProtocolVersionV2
	}
	return coremarket.Entry{
		ID: focusedID, Kind: kind,
		Name:        firstNonEmpty(info.Name, inst.Name, focusedID),
		Description: firstNonEmpty(info.Description, inst.Description),
		Version:     firstNonEmpty(info.Version, inst.Version),
		Author:      firstNonEmpty(info.Author, inst.Author),
		Homepage:    strings.TrimSpace(info.Homepage),
		License:     strings.TrimSpace(info.License),
		Runtime:     rt, ProtocolVersion: proto,
		Permissions: mergeUniqueStrings(info.Permissions, meta.Capabilities),
	}, true
}

func lookupDetailReadme(st *stateext.HubState, entry coremarket.Entry) string {
	if st == nil {
		return ""
	}
	if body := st.Market.Readmes[entry.ID+"@"+entry.Version]; body != "" {
		return body
	}
	if entry.Version != "" {
		return st.Market.Readmes[entry.ID+"@"]
	}
	return ""
}

func lookupPluginDetailInfo(host HubHost, id string) (PluginDetailInfo, bool) {
	if host.PluginDetailMeta == nil || strings.TrimSpace(id) == "" {
		return PluginDetailInfo{}, false
	}
	return host.PluginDetailMeta(id)
}

func findPluginSource(sources []coremarket.ResolvedPluginSource, id string) (coremarket.ResolvedPluginSource, bool) {
	for _, src := range sources {
		if src.ID == id {
			return src, true
		}
	}
	return coremarket.ResolvedPluginSource{}, false
}

func catalogCallbacksForTab(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, kind coremarket.Kind, colsFn func() int) extmarket.CatalogCallbacks {
	return extmarket.CatalogCallbacks{
		ColsFunc:       colsFn,
		PluginSources:  host.pluginSources,
		PluginMeta:     host.pluginMeta,
		CanLoadCatalog: host.OnEnsureMarketCatalog != nil,
		EntriesFunc: func() []coremarket.Entry {
			_ = sig.Rev.Get()
			return coremarket.EntriesByKind(st.Market.Catalog.Entries, kind)
		},
		OnOpenDetail: func(entry coremarket.Entry) {
			st.Market.OpenDetail(entry.ID)
			if host.OnLoadMarketReadme != nil {
				host.OnLoadMarketReadme(entry)
			}
			sig.SyncFromState()
		},
		OnInstall: host.OnInstallMarketEntry,
		OnBrowseAll: func() {
			st.Market.SetFilter(st.ActiveTab, stateext.FilterAll)
			sig.SyncFromState()
		},
	}
}

func scopeLabelSkill(scope skills.SkillScope, origin skills.SkillOrigin) string {
	switch scope {
	case skills.SkillScopeWorkspace:
		return locales.ExtScopeSkillWorkspace(string(origin))
	case skills.SkillScopeUser:
		return locales.ExtScopeSkillUser(string(origin))
	case skills.SkillScopeMagpie:
		return locales.ExtScopeSkillMagpie()
	case skills.SkillScopePlugin:
		return locales.ExtScopeSkillPlugin()
	default:
		return string(scope)
	}
}

func serverStateColor(p theme.Palette, state mcp.ServerState) style.Color {
	switch state {
	case mcp.StateConnected:
		return p.Ok
	case mcp.StateConnecting, mcp.StateReconnecting:
		return p.Accent
	case mcp.StateNeedsLogin:
		return p.Warning
	case mcp.StateFailed, mcp.StateMissing:
		return p.Danger
	default:
		return p.InkFaint
	}
}

func serverStateLabel(st mcp.ServerStatus) string {
	switch st.State {
	case mcp.StateConnected:
		return locales.ExtStateConnected()
	case mcp.StateConnecting:
		return locales.ExtStateConnecting()
	case mcp.StateReconnecting:
		if st.Attempt != nil && st.Attempt.Of > 0 {
			return locales.ExtStateReconnectingAt(st.Attempt.At, st.Attempt.Of)
		}
		return locales.ExtStateReconnecting()
	case mcp.StateNeedsLogin:
		return loginReasonText(st.LoginReason)
	case mcp.StateMissing:
		return locales.ExtStateMissing()
	case mcp.StateFailed:
		return locales.ExtStateFailed()
	case mcp.StateDisabled:
		return locales.ExtStateDisabled()
	default:
		return string(st.State)
	}
}

func loginReasonText(r oauth.LoginReason) string {
	switch r {
	case oauth.ReasonExpired:
		return locales.ExtLoginExpired()
	case oauth.ReasonScope:
		return locales.ExtLoginScope()
	case oauth.ReasonIssuer:
		return locales.ExtLoginIssuer()
	default:
		return locales.ExtLoginNeeded()
	}
}

func hookStatusLabel(st hooks.RunStatus) string {
	switch st {
	case hooks.RunStatusOK:
		return locales.ExtHookStatusOK()
	case hooks.RunStatusBlocked:
		return locales.ExtHookStatusBlocked()
	case hooks.RunStatusUntrusted:
		return locales.ExtHookStatusUntrusted()
	case hooks.RunStatusFailed:
		return locales.ExtHookStatusFailed()
	case hooks.RunStatusTimeout:
		return locales.ExtHookStatusTimeout()
	case hooks.RunStatusAsync:
		return locales.ExtHookStatusAsync()
	default:
		return string(st)
	}
}

func shortPath(p string) string {
	clean := strings.TrimSpace(p)
	if clean == "" {
		return ""
	}
	base, parent := filepath.Base(clean), filepath.Base(filepath.Dir(clean))
	if parent == "." || parent == string(filepath.Separator) || parent == "" {
		return base
	}
	return parent + "/" + base
}

func formatTimestamp(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	return ts.Local().Format("2006-01-02 15:04:05")
}

func formatDurationMs(ms int64) string {
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + "ms"
	}
	return fmt.Sprintf("%.2fs", float64(ms)/1000)
}

func connectorSubPanelStyle(lc extmarket.LiveColors) []style.Attr {
	return []style.Attr{
		style.Width(style.Fill),
		style.Padding(theme.Space10, theme.Space12),
		style.Gap(theme.Space8),
		style.BorderWidth(1, 0, 0, 0),
		lc.InputPanel(),
	}
}

func connectorToolRowStyle(boxAttr style.Attr) []style.Attr {
	return []style.Attr{
		style.Width(style.Fill),
		style.Padding(theme.Space6, theme.Space8),
		style.BorderWidth(1),
		boxAttr,
		style.Align(style.Center),
		style.Gap(theme.Space8),
	}
}
