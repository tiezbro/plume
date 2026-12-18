// settings_project_layers.go 负责常规页顶部的项目级配置覆写提示卡：按路径去重异步扫描 .plume/config.json 并展示覆写、放宽与拒绝项。
package dialog

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type projectLayerTarget struct {
	path string
	name string
}

func (a *view) deduplicatedProjectTargets() []projectLayerTarget {
	if len(a.app.Projects) == 0 {
		return nil
	}
	indexByPath := make(map[string]int, len(a.app.Projects))
	namesByIdx := make([][]string, 0, len(a.app.Projects))
	paths := make([]string, 0, len(a.app.Projects))
	for _, proj := range a.app.Projects {
		clean := filepath.Clean(strings.TrimSpace(proj.Path))
		if clean == "" || clean == "." {
			continue
		}
		if idx, exists := indexByPath[clean]; exists {
			namesByIdx[idx] = append(namesByIdx[idx], proj.Name)
			continue
		}
		indexByPath[clean] = len(paths)
		paths = append(paths, clean)
		namesByIdx = append(namesByIdx, []string{proj.Name})
	}
	out := make([]projectLayerTarget, len(paths))
	for i, p := range paths {
		out[i] = projectLayerTarget{
			path: p,
			name: strings.Join(namesByIdx[i], " / "),
		}
	}
	return out
}

func projectLayersSignature(targets []projectLayerTarget, snap project.GlobalSnapshot) uint64 {
	h := fnv.New64a()
	if b, err := json.Marshal(snap); err == nil {
		_, _ = h.Write(b)
	}
	for _, t := range targets {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(t.path))
		_, _ = h.Write([]byte{1})
		_, _ = h.Write([]byte(t.name))
	}
	return h.Sum64()
}

// ensureProjectLayersLoaded 在常规页打开或项目列表/全局偏好变化时异步扫描项目配置，渲染帧零阻塞 IO。
func (a *view) ensureProjectLayersLoaded() {
	targets := a.deduplicatedProjectTargets()
	snap := a.app.GlobalProjectSnapshot()
	sig := projectLayersSignature(targets, snap)
	st := &a.app.Settings.ProjectLayers

	if len(targets) == 0 {
		st.Loaded = true
		st.Loading = false
		st.Sig = sig
		st.Items = nil
		return
	}
	if st.Loaded && st.Sig == sig {
		return
	}
	if st.Loading && st.Sig == sig {
		return
	}
	st.Gen++
	gen := st.Gen
	st.Sig = sig
	st.Loading = true
	update := a.app.RT.DispatchFn()
	loadFound := func() []state.ProjectLayerCard {
		found := make([]state.ProjectLayerCard, 0, len(targets))
		for _, target := range targets {
			cfg := project.LoadProjectConfigWithGlobal(target.path, snap)
			if cfg.Found {
				found = append(found, state.ProjectLayerCard{
					Name: target.name,
					Cfg:  cfg,
				})
			}
		}
		return found
	}
	applyFound := func(found []state.ProjectLayerCard) {
		if a.app.Settings.ProjectLayers.Gen != gen {
			return
		}
		a.app.Settings.ProjectLayers.Items = found
		a.app.Settings.ProjectLayers.Loaded = true
		a.app.Settings.ProjectLayers.Loading = false
	}
	if update == nil {
		applyFound(loadFound())
		return
	}

	rt := a.app.RT
	lifeCtx := rt.LifeCtx
	rt.Spawn(func() {
		if lifeCtx != nil && lifeCtx.Err() != nil {
			return
		}
		found := loadFound()
		if lifeCtx != nil && lifeCtx.Err() != nil {
			return
		}
		update(func() {
			applyFound(found)
			a.app.NotifySettingsProjectLayers()
			a.app.Signals.Notify(kit.DomainSettings)
		})
	})
}

type projectLayersKey struct {
	loaded bool
	sig    uint64
	gen    int
	count  int
}

func (a *view) buildProjectLayerCardsSection(m locales.Messages) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	ss := a.app.SettingsSignals()
	ui.DynamicOn(func() projectLayersKey {
		_ = ss.ProjectLayersRev.Get()
		_ = ss.PermissionMode.Get()
		_ = ss.ThinkingEffort.Get()
		_ = ss.DefaultChatModel.Get()
		_ = ss.DefaultImageModel.Get()
		_ = ss.RetryRev.Get()
		_ = ss.Section.Get()
		a.ensureProjectLayersLoaded()
		st := &a.app.Settings.ProjectLayers
		return projectLayersKey{loaded: st.Loaded, sig: st.Sig, gen: st.Gen, count: len(st.Items)}
	}, func(k projectLayersKey) {
		if k.count == 0 {
			return
		}
		ui.Column().Key("set-project-layers").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			for idx, item := range a.app.Settings.ProjectLayers.Items {
				card := item
				cfg := card.Cfg
				ui.Column().Key(fmt.Sprintf("set-proj-layer-%d", idx)).Style(
					s.Width(s.Fill), s.Padding(14, 16), s.Gap(6), s.BorderWidth(1),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
					}),
				).Children(func() {
					ui.Text(m.SettingsProjectConfigTitle(card.Name)).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ink))
					ui.Text(cfg.Path).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(inkFaint)).Selectable()

					if cfg.Error != "" {
						ui.Text(cfg.Error).Style(s.FontSize(12), s.TextColor(danger)).Selectable()
					}
					if cfg.Error == "" && len(cfg.Overrides) == 0 && len(cfg.Loosened) == 0 && len(cfg.Refused) == 0 {
						ui.Text(m.SettingsProjectConfigNoOverrides()).Style(s.FontSize(12), s.TextColor(inkMuted))
					}
					for _, ov := range cfg.Overrides {
						ui.Column().Style(s.Width(s.Fill), s.Gap(2), s.Padding(2, 0)).Children(func() {
							ui.Text(ov.Key).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(ink))
							ui.Row().Style(s.Padding(0, 0, 0, 12), s.Gap(4), s.Wrap(true)).Children(func() {
								ui.Text(m.SettingsProjectConfigProjectVal()).Style(s.FontSize(12), s.TextColor(inkMuted))
								ui.Text(ov.ProjectValue).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(ink))
							})
							ui.Row().Style(s.Padding(0, 0, 0, 12), s.Gap(4), s.Wrap(true)).Children(func() {
								ui.Text(m.SettingsProjectConfigGlobalVal()).Style(s.FontSize(12), s.TextColor(inkMuted))
								ui.Text(ov.GlobalValue).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(inkMuted))
								modeLabel := m.SettingsProjectConfigCovered()
								if ov.Kind == "array" {
									modeLabel = m.SettingsProjectConfigReplaced()
								}
								ui.Text(m.SettingsProjectConfigOverrodeMode(modeLabel)).Style(s.FontSize(12), s.TextColor(accent))
							})
						})
					}
					for _, key := range cfg.Loosened {
						ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
							ui.Text(key).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(ink))
							ui.Text(m.SettingsProjectConfigLoosened()).Style(s.FontSize(12), s.TextColor(inkMuted))
						})
					}
					for _, key := range cfg.Refused {
						ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
							ui.Text(key).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(ink))
							ui.Text(m.SettingsProjectConfigRefused()).Style(s.FontSize(12), s.TextColor(inkMuted))
						})
					}
				})
			}
		})
	})
}

// buildChatWorkspaceRootRow 渲染通用设置页的「聊天临时工作区目录」行，支持原生目录选择、安全校验内联提示与一键恢复默认。
func (a *view) buildChatWorkspaceRootRow(m locales.Messages) {
	errSig := ui.NewSignal("")
	r := theme.Reader()
	ss := a.app.SettingsSignals()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	isEN := strings.EqualFold(strings.TrimSpace(m.SettingsTitle()), "Settings")
	rowTitle, detailPrefix, resetLbl, pickLbl, resetToast := "聊天临时工作区",
		"无项目聊天写脚本或运行命令时使用的默认沙箱目录：", "恢复默认", "更改目录", "已恢复默认聊天临时工作区目录"
	if isEN {
		rowTitle, detailPrefix, resetLbl, pickLbl, resetToast = "Scratch Workspace",
			"Default sandbox folder for standalone chats without a project: ", "Reset default", "Choose folder", "Reset to default scratch workspace"
	}
	ui.Row().Key("set-chat-ws-row").Style(
		s.Width(s.Fill), s.Wrap(true), s.Padding(12, theme.Space16),
		s.GapX(theme.Space16), s.GapY(theme.Space8), s.Align(s.Center),
	).Children(func() {
		ui.Row().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Align(s.Start), s.Gap(theme.Space12)).Children(func() {
			ui.Box().Style(s.Width(18), s.Height(18), s.Margin(2, 0, 0, 0), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(icons.FolderOpen).Style(s.Width(16), s.Height(16), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.IconMuted })))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(rowTitle).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
				ui.Text(func() string {
					_ = ss.ChatWorkspaceRoot.Get()
					return detailPrefix + a.app.ChatWorkspaceRoot()
				}).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.48), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted }))).Selectable()
			})
		})
		ui.Box().Style(s.NoShrink(true), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				kit.MiniActionButton("set-chat-ws-reveal", icons.ExternalLink, func() string { return m.SettingsRevealInFinder() }, func() {
					mygo.Shell.ShowItemInFolder(a.app.ChatWorkspaceRoot())
				})
				ui.Show(func() bool { return ss.ChatWorkspaceRoot.Get() != "" }, func() {
					kit.SettingsButton("set-chat-ws-reset", resetLbl, func() {
						a.app.Prefs.ChatWorkspaceRoot = ""
						errSig.Set("")
						a.app.SavePreferences()
						a.app.PushToast(ui.Toast{Title: resetToast, Type: "success"})
						a.app.Signals.Notify(kit.DomainSettings)
					})
				})
				kit.SettingsButton("set-chat-ws-pick", pickLbl, func() {
					dlg := a.app.Host.OpenDirDialog
					if dlg == nil || a.app.RT == nil || !a.app.RT.HasDispatch() {
						return
					}
					update := a.app.RT.Dispatch
					go func() {
						paths, err := dlg(mygo.OpenDialogOptions{
							Title:     "选择聊天临时工作区根目录",
							Directory: true,
						})
						if err != nil || len(paths) == 0 {
							return
						}
						picked := paths[0]
						update(func() {
							valid, vErr := a.app.ValidateChatWorkspaceRoot(picked)
							if vErr != nil {
								msg := "该目录不可作为聊天临时工作区（请勿选择系统目录、主目录本身或 Plume 数据目录）"
								errSig.Set(msg)
								a.app.PushToast(ui.Toast{Title: msg, Type: "error"})
								return
							}
							errSig.Set("")
							a.app.Prefs.ChatWorkspaceRoot = valid
							a.app.SavePreferences()
							a.app.PushToast(ui.Toast{Title: "已更新聊天临时工作区目录", Type: "success"})
							a.app.Signals.Notify(kit.DomainSettings)
						})
					}()
				})
			})
		})
	})
	ui.Show(func() bool { return errSig.Get() != "" }, func() {
		ui.Row().Key("set-chat-ws-err-row").Style(s.Width(s.Fill), s.Padding(0, 14, 10, 14)).Children(func() {
			ui.Text(errSig).Style(s.FontSize(12), s.TextColor(danger))
		})
	})
}

func formatAlwaysAllowSubject(m locales.Messages, grant agent.AlwaysAllowGrant) string {
	if rest, ok := strings.CutPrefix(grant.Subject, "read:"); ok {
		return m.SettingsAlwaysAllowRead(rest)
	}
	if rest, ok := strings.CutPrefix(grant.Subject, "write:"); ok {
		return m.SettingsAlwaysAllowWrite(rest)
	}
	if rest, ok := strings.CutPrefix(grant.Subject, "bash:"); ok {
		return m.SettingsAlwaysAllowBash(rest)
	}
	return grant.Subject
}

func formatAlwaysAllowOwner(m locales.Messages, plugin string) string {
	switch plugin {
	case "":
		return m.SettingsAlwaysAllowCore()
	case "plume.tools":
		return m.SettingsAlwaysAllowTools()
	default:
		return plugin
	}
}

func alwaysAllowSignature(grants []agent.AlwaysAllowGrant) uint64 {
	h := uint64(14695981039346656037)
	h = kit.FnvMixUint64(h, uint64(len(grants)))
	for _, g := range grants {
		h = kit.FnvMixString(kit.FnvMixString(h, g.Subject), g.Plugin)
	}
	return h
}

func (a *view) buildAlwaysAllowRow(m locales.Messages) {
	r := theme.Reader()
	ss := a.app.SettingsSignals()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.DynamicOn(func() uint64 {
		_ = ss.AlwaysAllowRev.Get()
		if a.app.RT != nil && a.app.RT.Data != nil && a.app.RT.Data.AlwaysAllow != nil {
			return alwaysAllowSignature(a.app.RT.Data.AlwaysAllow.List())
		}
		return alwaysAllowSignature(nil)
	}, func(uint64) {
		var grants []agent.AlwaysAllowGrant
		if a.app.RT != nil && a.app.RT.Data != nil && a.app.RT.Data.AlwaysAllow != nil {
			grants = a.app.RT.Data.AlwaysAllow.List()
		}
		detail := m.SettingsAlwaysAllowEmpty()
		if len(grants) > 0 {
			detail = m.SettingsAlwaysAllowDetail()
		}
		ui.Column().Key("set-always-allow").Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.GapX(16), s.GapY(8), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Align(s.Start), s.Gap(theme.Space12)).Children(func() {
					ui.Box().Style(s.Width(18), s.Height(18), s.Margin(2, 0, 0, 0), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						ui.Icon(icons.Lock).Style(s.Width(16), s.Height(16), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.IconMuted })))
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Text(m.SettingsAlwaysAllowTitle()).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
						ui.Text(detail).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.48), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted }))).Selectable()
					})
				})
				if len(grants) > 0 {
					action.Button(action.ButtonSpec{
						Key:   "set-always-allow-clear",
						Label: func() string { return m.SettingsAlwaysAllowClear() },
						Tone:  action.ToneGhost,
						Size:  action.SizeSM,
						OnClick: func() {
							if err := a.app.RT.Data.AlwaysAllow.Clear(); err != nil {
								a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
							}
							a.app.SyncSettingsSignals()
							a.app.Signals.Notify(kit.DomainSettings)
						},
					})
				}
			})
			if len(grants) > 0 {
				ui.Column().Style(s.Width(s.Fill)).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
					for idx, item := range grants {
						grant := item
						ui.Row().Key(fmt.Sprintf("set-aa-item-%d", idx)).Style(
							s.Width(s.Fill), s.Wrap(true), s.Padding(8, 0), s.GapX(12), s.GapY(6), s.Align(s.Center),
						).Children(func() {
							ui.Column().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(2)).Children(func() {
								ui.Text(formatAlwaysAllowSubject(m, grant)).Style(s.Font("monospace"), s.FontSize(12), s.TextColor(ink)).Selectable()
								ui.Text(formatAlwaysAllowOwner(m, grant.Plugin)).Style(s.FontSize(11), s.TextColor(inkFaint))
							})
							action.Button(action.ButtonSpec{
								Key:   fmt.Sprintf("set-aa-revoke-%d", idx),
								Label: func() string { return m.SettingsAlwaysAllowRevoke() },
								Tone:  action.ToneGhost,
								Size:  action.SizeSM,
								OnClick: func() {
									if err := a.app.RT.Data.AlwaysAllow.Revoke(grant); err != nil {
										a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
									}
									a.app.SyncSettingsSignals()
									a.app.Signals.Notify(kit.DomainSettings)
								},
							})
						})
					}
				})
			}
		})
	})
}
