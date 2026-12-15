// ext_hub_connectors.go 按 Electron 原版（mcp/src/ui.tsx + mcp.css）渲染「插件市场 › 连接器 › 已安装」：
// 1/2/3 列响应式卡片网格，展开工具面板或出现缺失变量/连接错误时自动通栏占满整行，
// 完整保留常驻（Pinned）、每会话独立（PerSession）、OAuth 登录/退出与单工具「始终允许」审批。
package extensions

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type connGridRow struct {
	key  string
	wide bool
	cols int
	ids  string
}

func findConnectorByID(list []stateext.ConnectorItem, id string) (stateext.ConnectorItem, bool) {
	for _, it := range list {
		if it.Config.ID == id {
			return it, true
		}
	}
	return stateext.ConnectorItem{}, false
}

func buildConnectorsTab(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, colsFn func() int, ic Icons) {
	lc := extmarket.NewLiveColors()
	type connEmptyKey struct {
		mode  uint8 // 0=items, 1=empty, 2=nomatch
		query string
	}
	emptyMemo := ui.NewMemo(func() connEmptyKey {
		query := sig.ConnectorsQuery.Get()
		_ = sig.Rev.Get()
		allConns := host.connectors()
		if len(allConns) == 0 {
			return connEmptyKey{mode: 1}
		}
		if len(stateext.FilterConnectors(allConns, query)) == 0 {
			return connEmptyKey{mode: 2, query: strings.TrimSpace(query)}
		}
		return connEmptyKey{mode: 0}
	})
	rowsMemo := ui.NewMemoFunc(func() []connGridRow {
		query, cols := sig.ConnectorsQuery.Get(), max(1, colsFn())
		_ = sig.Rev.Get()
		var rows []connGridRow
		var compact []string
		flush := func() {
			for i := 0; i < len(compact); i += cols {
				end := min(len(compact), i+cols)
				joined := strings.Join(compact[i:end], "\x00")
				rows = append(rows, connGridRow{key: fmt.Sprintf("c:%d:%s", cols, joined), cols: cols, ids: joined})
			}
			compact = compact[:0]
		}
		for _, item := range stateext.FilterConnectors(host.connectors(), query) {
			if connectorNeedsWideCard(st, item) {
				flush()
				rows = append(rows, connGridRow{key: "w:" + item.Config.ID, wide: true, cols: 1, ids: item.Config.ID})
			} else {
				compact = append(compact, item.Config.ID)
			}
		}
		flush()
		return rows
	}, slices.Equal)

	ui.Column().Key("ext-conn-installed").Style(s.Width(s.Fill), s.Padding(theme.Space20, 0, 0, 0), s.Gap(theme.Space16)).Children(func() {
		if host.Magpie.Connected || host.Magpie.SkillCount > 0 || host.Magpie.GlobalInstructionPresent || host.Magpie.MCPServerCount > 0 {
			buildMagpieSummaryCard(host.Magpie, ic)
		}
		ui.DynamicOn(emptyMemo.Get, func(ek connEmptyKey) {
			if ek.mode == 1 {
				feedback.EmptyState(feedback.EmptySpec{
					Key:      "ext-conn-empty",
					Icon:     ic.Connectors,
					Title:    func() string { return "暂无已安装连接器" },
					Subtitle: locales.ExtConnectorsEmpty,
					Actions: func() {
						ui.Row().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(theme.Space8)).Children(func() {
							action.Button(action.ButtonSpec{
								Key:   "ext-conn-empty-browse",
								Label: locales.ExtFilterAll,
								Icon:  icons.LayoutGrid,
								Tone:  action.TonePrimary,
								Size:  action.SizeMD,
								OnClick: func() {
									st.Market.SetFilter(stateext.TabConnectors, stateext.FilterAll)
									sig.SyncFromState()
								},
							})
							action.Button(action.ButtonSpec{
								Key:   "ext-conn-empty-add",
								Label: locales.ExtAddConnector,
								Icon:  ic.Plus,
								Tone:  action.ToneOutline,
								Size:  action.SizeMD,
								OnClick: func() {
									st.ServerEditor.OpenNew(store.ScopeUser)
									sig.SyncFromState()
								},
							})
						})
					},
				})
				return
			}
			if ek.mode == 2 {
				feedback.EmptyState(feedback.EmptySpec{
					Key:      "ext-conn-nomatch",
					Icon:     ic.Search,
					Title:    locales.ExtConnectorsNoMatch,
					Subtitle: func() string { return fmt.Sprintf("搜索关键词：%q", ek.query) },
				})
				return
			}
			ui.Column().Key("ext-conn-rows").Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
				ui.For(rowsMemo, func(row connGridRow) string { return row.key }, func(row connGridRow) {
					if row.wide {
						buildConnectorCard(lc, st, sig, host, row.ids, true, ic)
						return
					}
					ids := strings.Split(row.ids, "\x00")
					ui.Row().Key("ext-conn-grid-row-"+row.key).Style(s.Width(s.Fill), s.Gap(theme.Space12), s.Align(s.Stretch)).Children(func() {
						for col := 0; col < row.cols; col++ {
							if col < len(ids) {
								id := ids[col]
								ui.Box().Key("ext-conn-cell-"+id).Style(s.Grow(1), s.MinWidth(0)).Children(func() { buildConnectorCard(lc, st, sig, host, id, false, ic) })
							} else {
								ui.Box().Key(fmt.Sprintf("ext-conn-pad-%s-%d", row.key, col)).Style(s.Grow(1), s.MinWidth(0))
							}
						}
					})
				})
			})
		})
	})
}

func connectorNeedsWideCard(st *stateext.HubState, item stateext.ConnectorItem) bool {
	return st.ExpandedServerTools[item.Config.ID] ||
		st.InlineEditFor(item.Config.ID) != nil ||
		st.PluginVarsFor(item.Config.ID) != nil ||
		len(item.Status.Missing) > 0 ||
		strings.TrimSpace(item.Status.Error) != "" ||
		item.Status.State == mcp.StateNeedsLogin
}

func buildConnectorCard(lc extmarket.LiveColors, st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, serverID string, wide bool, ic Icons) {
	readItem := func() (stateext.ConnectorItem, bool) { return findConnectorByID(host.connectors(), serverID) }
	initItem, ok := readItem()
	if !ok {
		return
	}
	attrs := []s.Attr{
		s.Width(s.Fill), s.Overflow(s.Clip),
		s.Radius(func() float32 { return lc.R.Get().RCard }),
		extmarket.ArcGalleryCardStyle(func() bool { return sig.SelectedServerID.Get() == serverID }),
	}
	if !wide {
		attrs = append(attrs, s.Height(s.Fill), s.MinHeight(extmarket.ArcGalleryCardH))
	}
	ui.Column().Key("ext-conn-card-" + serverID).Group().Style(attrs...).Children(func() {
		bodyAttrs := []s.Attr{s.Width(s.Fill), s.Padding(16, 18, 14, 18)}
		if !wide {
			bodyAttrs = append(bodyAttrs, s.Grow(1), s.Height(s.Fill))
		}
		ui.Column().Style(bodyAttrs...).Children(func() {
			buildConnectorCardHeader(lc, st, sig, host, serverID, initItem)
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 0, 0, 0), s.Gap(5)).Children(func() {
				buildConnectorCardTitle(lc, st, sig, host, serverID, initItem)
				if ep := connectorEndpointText(initItem.Config); ep != "" {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						epIcon := ic.Terminal
						if initItem.Config.Transport != mcp.TransportStdio {
							epIcon = ic.Globe
						}
						ui.Icon(epIcon).Style(s.Width(12), s.Height(12), s.TextColor(lc.InkFaint), s.NoShrink(true))
						ui.Text(func() string {
							_ = sig.Rev.Get()
							if cur, ok := readItem(); ok {
								return connectorEndpointText(cur.Config)
							}
							return ep
						}).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.LineHeight(1.48), s.TextColor(lc.InkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					})
				}
				buildConnectorDiagnostics(lc, sig, serverID, readItem, ic)
			})
			ui.Spacer().Style(s.MinHeight(12))
			buildConnectorControls(st, sig, host, serverID, initItem, readItem, wide, ic)
		})
		ui.Show(func() bool {
			_ = sig.Rev.Get()
			cur, ok := readItem()
			return ok && st.InlineEditFor(serverID) != nil && cur.CanEditConfig()
		}, func() {
			if cur, ok := readItem(); ok {
				if draft := st.InlineEditFor(serverID); draft != nil {
					buildConnectorInlineEditorPanel(st, sig, host, cur, draft, ic)
				}
			}
		})
		ui.Show(func() bool {
			_ = sig.Rev.Get()
			cur, ok := readItem()
			return ok && st.PluginVarsFor(serverID) != nil && cur.CanFillVars() && !cur.CanEditConfig()
		}, func() {
			if cur, ok := readItem(); ok {
				if pv := st.PluginVarsFor(serverID); pv != nil {
					buildPluginVarsPanel(st, sig, host, cur, pv, ic)
				}
			}
		})
		ui.Show(extmarket.OnRev(sig.Rev, func() bool { return st.ExpandedServerTools[serverID] }), func() {
			buildConnectorToolsPanel(lc, st, sig, host, serverID, readItem, ic)
		})
	})
}

func buildConnectorCardHeader(lc extmarket.LiveColors, st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, serverID string, initItem stateext.ConnectorItem) {
	readItem := func() stateext.ConnectorItem {
		if cur, ok := findConnectorByID(host.connectors(), serverID); ok {
			return cur
		}
		return initItem
	}
	swSig := ui.NewSignal(initItem.Config.Enabled)
	extmarket.SyncSignalOnRev(sig.Rev, swSig, func() bool { return readItem().Config.Enabled })
	ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
			extmarket.BuildGalleryIcon(initItem.Config.Name, st.Market.IconForEntryOrID(initItem.Config.Plugin, "", ""), func() bool { return !swSig.Get() })
			ui.Box().Style(
				s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true),
				theme.StyleOf(lc.R, func(cur theme.Palette) s.Attr {
					_ = sig.Rev.Get()
					stKind := readItem().Status.State
					col := serverStateColor(cur, stKind)
					if stKind == mcp.StateDisabled {
						return s.Of(s.BorderWidth(1.2), s.BorderColor(col), s.Background(s.Transparent))
					}
					return s.Background(col)
				}),
			)
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8), s.NoShrink(true)).Children(func() {
			stateTextFn := extmarket.OnRev(sig.Rev, func() string { return serverStateLabel(readItem().Status) })
			stateColorFn := extmarket.OnRev(sig.Rev, func() s.Color {
				return serverStateColor(lc.R.Get(), readItem().Status.State)
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Text(stateTextFn).Style(s.FontSize(11.5), s.TextColor(stateColorFn), s.SingleLine(true))
				ui.Text("· "+connectorScopeLabel(initItem)).Style(s.FontSize(11.5), s.TextColor(lc.InkFaint), s.SingleLine(true))
			})
			if !initItem.CanToggleEnabled() {
				display.Badge(display.BadgeSpec{
					Text:     func() string { return "只读托管" },
					Tone:     display.BadgeNeutral,
					Outlined: true,
				})
			} else {
				form.Switch("ext-conn-enable-"+serverID, "启用连接器 "+initItem.Config.Name, swSig, func(next bool) {
					if host.OnToggleServer != nil {
						if !applyHubErr(st, host.OnToggleServer(serverID, next)) {
							swSig.Set(readItem().Config.Enabled)
						}
						sig.SyncFromState()
					}
				})
			}
		})
	})
}

func buildConnectorCardTitle(lc extmarket.LiveColors, st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, serverID string, initItem stateext.ConnectorItem) {
	readItem := func() stateext.ConnectorItem {
		if cur, ok := findConnectorByID(host.connectors(), serverID); ok {
			return cur
		}
		return initItem
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:       "ext-conn-select-" + serverID,
		Label:     func() string { return initItem.Config.Name },
		Tone:      primitive.ToneBare,
		FillWidth: true,
		Align:     s.Stretch,
		OnClick: func() {
			st.SelectedServerID = serverID
			sig.SyncFromState()
		},
		Children: func(_ primitive.InteractiveState) {
			nameFn := extmarket.OnRev(sig.Rev, func() string { return readItem().Config.Name })
			ui.Text(nameFn).Style(
				s.FontSize(14.5), s.FontWeight(s.Weight(theme.WeightSemibold)),
				s.TextColor(lc.Ink), s.SingleLine(true), s.Width(s.Fill),
			)
		},
	})
}

func buildConnectorControls(
	st *stateext.HubState,
	sig *extmarket.HubSignals,
	host HubHost,
	serverID string,
	initItem stateext.ConnectorItem,
	readItem func() (stateext.ConnectorItem, bool),
	wide bool,
	ic Icons,
) {
	curItem := func() stateext.ConnectorItem {
		if it, ok := readItem(); ok {
			return it
		}
		return initItem
	}
	canEdit, canFillVars := initItem.CanEditConfig(), initItem.CanFillVars()
	pinnedFn := extmarket.OnRev(sig.Rev, func() bool { return curItem().Config.Pinned })
	perSessFn := extmarket.OnRev(sig.Rev, func() bool { return curItem().Config.PerSession })

	ui.Row().Key("ext-conn-controls-"+serverID).Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6),
	).Children(func() {
		if canEdit {
			action.Chip(action.ChipSpec{
				Key:      "ext-conn-pinned-" + serverID,
				Label:    locales.ExtConnectorPinned(),
				Icon:     ic.Pin,
				Accent:   true,
				Tooltip:  "常驻连接器的工具直接暴露给模型，不进入按需搜索代理",
				Selected: pinnedFn,
				OnClick: func() {
					if host.OnTogglePinned != nil {
						applyHubErr(st, host.OnTogglePinned(serverID, !curItem().Config.Pinned))
						sig.SyncFromState()
					}
				},
			})
			action.Chip(action.ChipSpec{
				Key:      "ext-conn-persession-" + serverID,
				Label:    locales.ExtConnectorPerSession(),
				Icon:     ic.Layers,
				Accent:   true,
				Tooltip:  "每个对话会话启动独立 MCP 进程，避免跨会话共享状态",
				Selected: perSessFn,
				OnClick: func() {
					if host.OnTogglePerSession != nil {
						applyHubErr(st, host.OnTogglePerSession(serverID, !curItem().Config.PerSession))
						sig.SyncFromState()
					}
				},
			})
		} else {
			ui.Show(pinnedFn, func() {
				display.Badge(display.BadgeSpec{Text: locales.ExtConnectorPinned, Tone: display.BadgeInfo})
			})
			ui.Show(perSessFn, func() {
				display.Badge(display.BadgeSpec{
					Text: locales.ExtConnectorPerSession,
					Tone: display.BadgeNeutral,
				})
			})
		}
		buildConnectorOAuthControls(st, sig, host, serverID, curItem, ic)
		ui.Spacer()
		if !canEdit && canFillVars {
			action.Button(action.ButtonSpec{
				Key:  "ext-conn-vars-" + serverID,
				Tone: action.ToneOutline,
				Size: action.SizeSM,
				Label: func() string {
					_ = sig.Rev.Get()
					if n := len(curItem().Status.Missing); n > 0 {
						return fmt.Sprintf("填写变量 (%d)", n)
					}
					return "配置变量"
				},
				OnClick: func() {
					if st.PluginVarsFor(serverID) != nil {
						st.ClosePluginVars(serverID)
					} else {
						st.OpenPluginVars(curItem())
					}
					sig.SyncFromState()
				},
			})
		}
		action.Button(action.ButtonSpec{
			Key:  "ext-conn-tools-btn-" + serverID,
			Tone: action.ToneOutline,
			Size: action.SizeSM,
			Label: func() string {
				_ = sig.Rev.Get()
				return fmt.Sprintf("%s (%d)", locales.ExtConnectorToolsToggle(), curItem().ToolCount())
			},
			OnClick: func() {
				st.ToggleServerToolsExpanded(serverID)
				sig.SyncFromState()
			},
		})
		extmarket.BuildGalleryActionReveal("ext-conn-sec-acts-"+serverID, wide, func() {
			canReconnectFn := extmarket.OnRev(sig.Rev, func() bool {
				return host.OnReconnectServer != nil && curItem().Config.Enabled
			})
			ui.Show(canReconnectFn, func() {
				action.IconButton(action.IconSpec{
					Key:      "ext-conn-reconnect-" + serverID,
					Icon:     ic.Refresh,
					Label:    func() string { return locales.ExtConnectorReconnect() + " " + initItem.Config.Name },
					Tooltip:  locales.ExtConnectorReconnect,
					Size:     theme.HeightSM,
					IconSize: 13,
					OnClick: func() {
						applyHubErr(st, host.OnReconnectServer(serverID))
						sig.SyncFromState()
					},
				})
			})
			if canEdit {
				action.IconButton(action.IconSpec{
					Key:      "ext-conn-edit-" + serverID,
					Icon:     ic.Edit,
					Label:    func() string { return locales.ExtEdit() + " " + initItem.Config.Name },
					Tooltip:  locales.ExtEdit,
					Size:     theme.HeightSM,
					IconSize: 13,
					Active:   extmarket.OnRev(sig.Rev, func() bool { return st.InlineEditFor(serverID) != nil }),
					OnClick: func() {
						st.ActionError = ""
						if st.InlineEditFor(serverID) != nil {
							st.CloseInlineEdit(serverID)
						} else {
							st.OpenInlineEdit(curItem())
						}
						sig.SyncFromState()
					},
				})
				action.IconButton(action.IconSpec{
					Key:      "ext-conn-del-" + serverID,
					Icon:     ic.Trash,
					Label:    func() string { return locales.ExtDelete() + " " + initItem.Config.Name },
					Tooltip:  locales.ExtDelete,
					Tone:     action.IconToneDangerHover,
					Size:     theme.HeightSM,
					IconSize: 13,
					OnClick: func() {
						st.ActionError = ""
						st.OpenDeleteServerConfirm(curItem().Config)
						sig.SyncFromState()
					},
				})
			}
		})
	})
}

func buildConnectorOAuthControls(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, serverID string, curItem func() stateext.ConnectorItem, ic Icons) {
	ui.Show(func() bool {
		_ = sig.Rev.Get()
		it := curItem()
		return it.UsesOAuth || it.Status.State == mcp.StateNeedsLogin
	}, func() {
		oauthBusyFn := extmarket.OnRev(sig.Rev, func() bool { return st.IsOAuthInFlight(serverID) })
		action.Button(action.ButtonSpec{
			Key:      "ext-conn-oauth-" + serverID,
			Icon:     ic.Lock,
			Tone:     action.ToneAccent,
			Size:     action.SizeSM,
			Disabled: oauthBusyFn,
			Label: func() string {
				if oauthBusyFn() {
					return locales.ExtConnectorOAuthBusy()
				}
				it := curItem()
				if it.OAuthSignedIn || it.Status.State == mcp.StateNeedsLogin {
					return locales.ExtConnectorOAuthReauth()
				}
				return locales.ExtConnectorOAuthLogin()
			},
			OnClick: func() {
				if host.OnOAuthLogin == nil {
					return
				}
				st.SetOAuthInFlight(serverID, true)
				if !applyHubErr(st, host.OnOAuthLogin(serverID)) {
					st.SetOAuthInFlight(serverID, false)
				}
				sig.SyncFromState()
			},
		})
		ui.Show(oauthBusyFn, func() {
			action.Button(action.ButtonSpec{
				Key:   "ext-conn-oauth-cancel-" + serverID,
				Label: locales.ExtCancel,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				OnClick: func() {
					st.SetOAuthInFlight(serverID, false)
					if host.OnCancelOAuth != nil {
						applyHubErr(st, host.OnCancelOAuth(serverID))
					}
					sig.SyncFromState()
				},
			})
		})
		canLogoutFn := extmarket.OnRev(sig.Rev, func() bool {
			return curItem().OAuthSignedIn && host.OnOAuthLogout != nil
		})
		ui.Show(canLogoutFn, func() {
			action.Button(action.ButtonSpec{
				Key:      "ext-conn-oauth-logout-" + serverID,
				Label:    locales.ExtConnectorOAuthLogout,
				Tone:     action.ToneGhost,
				Size:     action.SizeSM,
				Disabled: oauthBusyFn,
				OnClick: func() {
					applyHubErr(st, host.OnOAuthLogout(serverID))
					sig.SyncFromState()
				},
			})
		})
	})
}
