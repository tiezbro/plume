// settings.go 实现 V02 工作树设置页原生视图 BuildSettings：配置表单（根目录、先拉取、自动清理、保留数）、
// 聚焦输入草稿保护、配置持久化 RPC 与受管列表/二次确认浮层编排。
package worktree

import (
	"encoding/json"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type settingsCleanSnapshot struct {
	total  int
	dirty  int
	active int
}

type settingsViewState struct {
	view pluginsurface.View
	deps Deps

	// 主线程独占状态（严禁加锁）。
	disposed      bool
	cfgReqGen     uint64
	listReqGen    uint64
	cfg           pluginapi.WorktreeConfig
	resolvedRoot  string
	items         []pluginapi.WorktreeManagedItem
	rootFocused   bool
	keepFocused   bool
	rootInput     ui.Element
	keepInput     ui.Element
	deleteConfirm *pluginapi.WorktreeManagedItem
	cleanConfirm  *settingsCleanSnapshot

	revSig          *ui.Signal[uint64]
	overlayRev      *ui.Signal[uint64]
	rootSig         *ui.Signal[string]
	keepSig         *ui.Signal[string]
	fetchSig        *ui.Signal[bool]
	autoCleanSig    *ui.Signal[bool]
	resolvedRootSig *ui.Signal[string]
	savingSig       *ui.Signal[bool]
	loadingListSig  *ui.Signal[bool]
	cleaningSig     *ui.Signal[bool]
	rowBusySig      *ui.Signal[string]
}

// BuildSettings 渲染「设置 › 工作树」原生管理页（V02），包含根目录/先拉取/自动清理/保留数配置、
// 聚焦草稿保护、受管工作树列表、移除与清理二次确认弹窗（锁定打开时的目标记录）及脏树保护。
func BuildSettings(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	st := newSettingsViewState(v, deps)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed || topic != eventWorktreeChanged {
				return
			}
			if _, ok := decodeChangedEvent(payload); !ok {
				return
			}
			st.loadConfig()
			st.loadList(false)
		})
	}
	ui.OnCleanup(func() {
		st.disposed = true
		if unsub != nil {
			unsub()
		}
	})

	// 延后到构建体之外拉取权威配置与列表，防止同步测试替身触发 OwnedWrites。
	c.Post(func() {
		if st.disposed {
			return
		}
		st.loadConfig()
		st.loadList(true)
	})

	ui.Column().Key("wt-settings-root").Style(s.Width(s.Fill), s.Gap(theme.Space20)).Children(func() {
		st.buildSettingsConfigCard(r)
		st.buildSettingsManagedList(r)
	})

	st.buildSettingsConfirmDialogs(r)
}

func newSettingsViewState(v pluginsurface.View, deps Deps) *settingsViewState {
	initCfg := pluginapi.WorktreeConfig{KeepLimit: defaultKeepLimit}
	return &settingsViewState{
		view:            v,
		deps:            deps,
		cfg:             initCfg,
		revSig:          ui.NewSignal[uint64](0),
		overlayRev:      ui.NewSignal[uint64](0),
		rootSig:         ui.NewSignal(""),
		keepSig:         ui.NewSignal(strconv.Itoa(defaultKeepLimit)),
		fetchSig:        ui.NewSignal(false),
		autoCleanSig:    ui.NewSignal(false),
		resolvedRootSig: ui.NewSignal(""),
		savingSig:       ui.NewSignal(false),
		loadingListSig:  ui.NewSignal(false),
		cleaningSig:     ui.NewSignal(false),
		rowBusySig:      ui.NewSignal(""),
	}
}

func (st *settingsViewState) bumpRev() {
	st.revSig.Set(st.revSig.Peek() + 1)
}

func (st *settingsViewState) bumpOverlay() {
	st.overlayRev.Set(st.overlayRev.Peek() + 1)
}

func (st *settingsViewState) applyConfig(cfg pluginapi.WorktreeConfig, resolvedRoot string) {
	if cfg.KeepLimit <= 0 {
		cfg.KeepLimit = defaultKeepLimit
	}
	st.cfg = cfg
	if rr := strings.TrimSpace(resolvedRoot); rr != "" {
		st.resolvedRoot = rr
		if st.resolvedRootSig.Peek() != rr {
			st.resolvedRootSig.Set(rr)
		}
	}
	// 合批刷新时严格保护当前聚焦输入草稿，避免后台刷新覆盖用户正在编辑的文本。
	if !st.rootFocused && st.rootSig.Peek() != cfg.RootDir {
		st.rootSig.Set(cfg.RootDir)
	}
	keepText := strconv.Itoa(cfg.KeepLimit)
	if !st.keepFocused && st.keepSig.Peek() != keepText {
		st.keepSig.Set(keepText)
	}
	if st.fetchSig.Peek() != cfg.FetchFirst {
		st.fetchSig.Set(cfg.FetchFirst)
	}
	if st.autoCleanSig.Peek() != cfg.AutoClean {
		st.autoCleanSig.Set(cfg.AutoClean)
	}
	st.bumpRev()
}

func (st *settingsViewState) loadConfig() {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.cfgReqGen++
	gen := st.cfgReqGen
	st.view.Call(rpcWorktreeGetConfig, json.RawMessage(`{}`), func(raw json.RawMessage, err error) {
		if st.disposed || gen != st.cfgReqGen || err != nil {
			return
		}
		resp, decErr := decodeJSON[pluginapi.WorktreeConfigResponse](raw)
		if decErr != nil {
			return
		}
		st.applyConfig(resp.Config, resp.ResolvedRootDir)
	})
}

func (st *settingsViewState) loadList(refresh bool) {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.listReqGen++
	gen := st.listReqGen
	st.loadingListSig.Set(true)
	req := pluginapi.WorktreeListRequest{Refresh: refresh}
	st.view.Call(rpcWorktreeList, marshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed || gen != st.listReqGen {
			return
		}
		st.loadingListSig.Set(false)
		if err != nil {
			// 列表读取失败由后端统一推送 Toast 反馈，前端保持现有快照。
			return
		}
		resp, decErr := decodeJSON[pluginapi.WorktreeListResponse](raw)
		if decErr != nil {
			return
		}
		st.items = append([]pluginapi.WorktreeManagedItem(nil), resp.Items...)
		if resp.Config.KeepLimit > 0 || resp.Config.RootDir != "" || resp.ResolvedRootDir != "" {
			st.applyConfig(resp.Config, resp.ResolvedRootDir)
			return
		}
		st.bumpRev()
	})
}

func (st *settingsViewState) saveConfig(next pluginapi.WorktreeConfig) {
	if st.disposed || st.view.Call == nil || st.savingSig.Peek() {
		return
	}
	if next.KeepLimit < minKeepLimit {
		next.KeepLimit = minKeepLimit
	}
	if next.KeepLimit > maxKeepLimit {
		next.KeepLimit = maxKeepLimit
	}
	prev := st.cfg
	st.savingSig.Set(true)
	req := pluginapi.WorktreeSaveConfigRequest{Config: next}
	st.view.Call(rpcWorktreeSaveConfig, marshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.savingSig.Set(false)
		if err != nil {
			// 保存失败由后端推送 Toast 反馈，前端回滚未提交开关并保留聚焦草稿。
			st.applyConfig(prev, st.resolvedRoot)
			return
		}
		resp, decErr := decodeJSON[pluginapi.WorktreeConfigResponse](raw)
		if decErr != nil {
			return
		}
		st.applyConfig(resp.Config, resp.ResolvedRootDir)
	})
}

func (st *settingsViewState) saveConfigRootDir(raw string) {
	next := st.cfg
	next.RootDir = strings.TrimSpace(raw)
	st.saveConfig(next)
}

func (st *settingsViewState) saveConfigKeepLimit(val int) {
	if val < minKeepLimit {
		val = minKeepLimit
	}
	if val > maxKeepLimit {
		val = maxKeepLimit
	}
	next := st.cfg
	next.KeepLimit = val
	st.saveConfig(next)
}

func (st *settingsViewState) commitKeepDraft(raw string) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		keepText := strconv.Itoa(st.cfg.KeepLimit)
		if st.keepSig.Peek() != keepText {
			st.keepSig.Set(keepText)
		}
		return
	}
	st.saveConfigKeepLimit(n)
}

func (st *settingsViewState) pickRootDir() {
	if st.disposed || st.deps.PickRootDir == nil || st.savingSig.Peek() {
		return
	}
	st.deps.PickRootDir(func(picked string, err error) {
		if st.disposed || err != nil {
			return
		}
		clean := strings.TrimSpace(picked)
		if clean == "" {
			return
		}
		st.rootFocused = false
		st.saveConfigRootDir(clean)
	})
}

func (st *settingsViewState) buildSettingsConfigCard(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
	inputShellAttr := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line))
	})
	inputTextAttr := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.TextColor(cur.Ink), s.PlaceholderColor(cur.InkFaint))
	})

	ui.Column().Key("wt-settings-card").Style(
		s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space16), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		// 1. 工作树存放目录
		ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Text(wtLocFn(locales.Messages.WtSettingsRootLabel)).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
			)
			ui.Text(wtLocFn(locales.Messages.WtSettingsRootDesc)).Style(
				s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(inkMuted),
			)
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				ui.Row().Style(
					s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, 10),
					s.BorderWidth(1), s.Align(s.Center), inputShellAttr,
				).Children(func() {
					in := ui.TextInputBase(st.rootSig).Placeholder(wtLocFn(locales.Messages.WtSettingsRootPlaceholder))
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEnter {
							st.saveConfigRootDir(k.Text())
							return true
						}
						return false
					})
					in.Key("wt-cfg-root-in").
						Label(wtLocFn(locales.Messages.WtSettingsRootLabel)).
						Style(s.FontSize(12.5), inputTextAttr, s.Grow(1), s.MinWidth(0)).
						Ref(&st.rootInput).
						OnFocus(func(focused bool) {
							st.rootFocused = focused
							if !focused {
								raw := st.rootSig.Peek()
								if strings.TrimSpace(raw) != st.cfg.RootDir {
									st.saveConfigRootDir(raw)
								}
							}
						})
				})
				action.Button(action.ButtonSpec{
					Key:   "wt-cfg-root-choose",
					Label: wtLocFn(locales.Messages.WtSettingsRootChoose),
					Icon:  icons.FolderOpen,
					Tone:  action.ToneOutline,
					Size:  action.SizeSM,
					Disabled: func() bool {
						return st.savingSig.Get() || st.deps.PickRootDir == nil
					},
					OnClick: st.pickRootDir,
				})
			})
			ui.Show(func() bool { return st.resolvedRootSig.Get() != "" }, func() {
				ui.Text(func() string {
					return locales.In(locales.ActiveLocale()).WtSettingsRootResolved(st.resolvedRootSig.Get())
				}).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(inkFaint), s.SingleLine(true))
			})
		})

		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(lineSoft))

		// 2. 创建前先获取远端更新
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(wtLocFn(locales.Messages.WtSettingsFetchLabel)).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(wtLocFn(locales.Messages.WtSettingsFetchDesc)).Style(
					s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(inkMuted),
				)
			})
			form.Switch("wt-cfg-fetch-switch", wtLocFn(locales.Messages.WtSettingsFetchLabel), st.fetchSig, func(next bool) {
				updated := st.cfg
				updated.FetchFirst = next
				st.saveConfig(updated)
			})
		})

		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(lineSoft))

		// 3. 自动清理已归档工作树
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(wtLocFn(locales.Messages.WtSettingsAutoCleanLabel)).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(wtLocFn(locales.Messages.WtSettingsAutoCleanDesc)).Style(
					s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(inkMuted),
				)
			})
			form.Switch(
				"wt-cfg-autoclean-switch",
				wtLocFn(locales.Messages.WtSettingsAutoCleanLabel),
				st.autoCleanSig,
				func(next bool) {
					updated := st.cfg
					updated.AutoClean = next
					st.saveConfig(updated)
				},
			)
		})

		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(lineSoft))

		// 4. 保留工作树上限（1..100）+ 立即清理（经二次确认）
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Text(wtLocFn(locales.Messages.WtSettingsKeepLimitLabel)).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink),
				)
				ui.Text(wtLocFn(locales.Messages.WtSettingsKeepLimitDesc)).Style(
					s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(inkMuted),
				)
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
				action.IconButton(action.IconSpec{
					Key:        "wt-cfg-keep-dec",
					Icon:       icons.Minus,
					Label:      func() string { return "-" },
					Size:       26,
					IconSize:   12,
					ShrinkZero: true,
					Disabled: func() bool {
						_ = st.revSig.Get()
						return st.savingSig.Get() || st.cfg.KeepLimit <= minKeepLimit
					},
					OnClick: func() {
						st.saveConfigKeepLimit(st.cfg.KeepLimit - 1)
					},
				})
				ui.Row().Style(
					s.Width(54), s.Height(28), s.Padding(0, 8), s.BorderWidth(1), s.Align(s.Center), inputShellAttr,
				).Children(func() {
					in := ui.TextInputBase(st.keepSig)
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEnter {
							st.commitKeepDraft(k.Text())
							return true
						}
						return false
					})
					in.Key("wt-cfg-keep-in").
						Label(wtLocFn(locales.Messages.WtSettingsKeepLimitLabel)).
						Style(s.Font("monospace"), s.FontSize(12.5), s.TextColor(ink), s.Grow(1), s.MinWidth(0)).
						Ref(&st.keepInput).
						OnFocus(func(focused bool) {
							st.keepFocused = focused
							if !focused {
								raw := st.keepSig.Peek()
								if strings.TrimSpace(raw) != strconv.Itoa(st.cfg.KeepLimit) {
									st.commitKeepDraft(raw)
								}
							}
						})
				})
				action.IconButton(action.IconSpec{
					Key:        "wt-cfg-keep-inc",
					Icon:       icons.Plus,
					Label:      func() string { return "+" },
					Size:       26,
					IconSize:   12,
					ShrinkZero: true,
					Disabled: func() bool {
						_ = st.revSig.Get()
						return st.savingSig.Get() || st.cfg.KeepLimit >= maxKeepLimit
					},
					OnClick: func() {
						st.saveConfigKeepLimit(st.cfg.KeepLimit + 1)
					},
				})
				action.Button(action.ButtonSpec{
					Key:      "wt-cfg-clean-now",
					Label:    wtLocFn(locales.Messages.WtSettingsCleanNow),
					Tone:     action.ToneOutline,
					Size:     action.SizeSM,
					Disabled: st.cleaningSig.Get,
					OnClick:  st.openCleanConfirmDialog,
				})
			})
		})
	})
}
