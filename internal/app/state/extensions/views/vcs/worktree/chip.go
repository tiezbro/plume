// chip.go 实现 V01 工作树输入框芯片视图 BuildChip：涵盖新会话项目勾选开关、分支与基线距离标、
// 建树失败琥珀图标及原话 Popover，并与每挂载独立的菜单锚点与订阅生命周期绑定。
package worktree

import (
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type chipInitialContext struct {
	SessionID       string                            `json:"sessionId,omitempty"`
	ProjectID       string                            `json:"projectId,omitempty"`
	ProjectPicked   *bool                             `json:"projectPicked,omitempty"`
	IsGitRepo       *bool                             `json:"isGitRepo,omitempty"`
	Running         bool                              `json:"running,omitempty"`
	SessionRunning  bool                              `json:"sessionRunning,omitempty"`
	Archived        bool                              `json:"archived,omitempty"`
	SessionArchived bool                              `json:"sessionArchived,omitempty"`
	Status          *pluginapi.WorktreeStatusResponse `json:"status,omitempty"`
}

type chipMenuNote struct {
	tone    string // "ok" | "warn"
	text    string
	archive bool
}

type chipViewState struct {
	view      pluginsurface.View
	deps      Deps
	slotKey   string
	sessionID string // 固定绑定挂载期目标会话，切焦后操作仍作用于原目标会话
	projectID string
	isGitRepo bool

	// 主线程独占状态与响应式信号（严禁加锁）。
	disposed     bool
	statusReqGen uint64
	status       pluginapi.WorktreeStatusResponse
	probed       bool
	running      bool
	archived     bool
	failErrNote  string
	menuNote     *chipMenuNote
	menuAnchor   ui.Element
	failAnchor   ui.Element

	statusRev *ui.Signal[uint64]
	menuRev   *ui.Signal[uint64]
	menuOpen  *ui.Signal[bool]
	failOpen  *ui.Signal[bool]
	busyKind  *ui.Signal[string]
}

// BuildChip 渲染工作树输入框状态芯片（V01），涵盖项目勾选开关、分支与基线距离标、建树失败说明浮层
// 与完整操作菜单。每次挂载持有独立状态与菜单锚点句柄，支持双分屏同窗并行操作且切焦不改绑目标会话。
func BuildChip(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	st := newChipViewState(v, deps)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed || topic != eventWorktreeChanged {
				return
			}
			st.handleChangedEvent(payload)
		})
	}
	ui.OnCleanup(func() {
		st.disposed = true
		if unsub != nil {
			unsub()
		}
	})

	// 通过 c.Post 延迟到构建体之后发起首查，避免同步模拟回调触发 MyGo OwnedWrites。
	c.Post(func() {
		if st.disposed {
			return
		}
		st.loadStatus(false)
	})

	type chipRenderKey struct {
		kind       uint8 // 0=hidden, 1=projectPick, 2=failed, 3=active
		picked     bool
		branch     string
		detached   bool
		conflicted bool
		ahead      int
		behind     int
		uiSize     float32
	}

	// 顶栏芯片：仅在核心展示字段变更时切换，开关菜单绝不销毁锚点元素。
	ui.DynamicOn(func() chipRenderKey {
		_ = st.statusRev.Get()
		uiSize := st.uiFontSize()
		cur := st.status
		if strings.TrimSpace(cur.Error) != "" && !cur.HasActiveWorktree {
			return chipRenderKey{kind: 2, uiSize: uiSize}
		}
		if cur.HasActiveWorktree {
			detached := cur.Detached || (st.probed && !cur.Exists)
			conflicted := !detached && cur.Conflicted
			branch := firstNonEmpty(cur.Branch, cur.CurrentBranch)
			return chipRenderKey{
				kind:       3,
				branch:     branch,
				detached:   detached,
				conflicted: conflicted,
				ahead:      cur.UnmergedCount,
				behind:     cur.BehindCount,
				uiSize:     uiSize,
			}
		}
		if st.sessionID == "" && st.projectID != "" && st.isGitRepo {
			return chipRenderKey{kind: 1, picked: cur.ProjectPicked, uiSize: uiSize}
		}
		return chipRenderKey{}
	}, func(ck chipRenderKey) {
		switch ck.kind {
		case 1:
			st.buildProjectPickToggle(r, ck.picked)
		case 2:
			st.buildCreateFailedChip(r)
		case 3:
			st.buildWorktreeChip(r, ck.branch, ck.detached, ck.conflicted, ck.ahead, ck.behind, ck.uiSize)
		}
	})

	// 建树失败原话与清错 Popover。
	overlay.PopoverHost(func() bool {
		_ = st.statusRev.Get()
		return st.failOpen.Get() && strings.TrimSpace(st.status.Error) != "" && !st.status.HasActiveWorktree
	}, overlay.PopoverHostOptions{}, func() {
		st.buildCreateFailedPopover(r)
	})

	// 活跃工作树下拉操作菜单 Popover。
	overlay.PopoverHost(func() bool {
		_ = st.statusRev.Get()
		return st.menuOpen.Get() && st.status.HasActiveWorktree
	}, overlay.PopoverHostOptions{}, func() {
		st.buildWorktreeMenuPopover(r)
	})
}

func newChipViewState(v pluginsurface.View, deps Deps) *chipViewState {
	initCtx, _ := decodeJSON[chipInitialContext](v.InitialContext)
	sid := firstNonEmpty(v.SessionID, initCtx.SessionID)
	pid := strings.TrimSpace(initCtx.ProjectID)
	isGit := false
	if initCtx.IsGitRepo != nil {
		isGit = *initCtx.IsGitRepo
	}

	var initStatus pluginapi.WorktreeStatusResponse
	probed := false
	if initCtx.Status != nil {
		initStatus = *initCtx.Status
		if pid == "" {
			pid = strings.TrimSpace(initStatus.ProjectID)
		}
		if initStatus.Exists || initStatus.Detached || initStatus.BranchExists || initStatus.BaseExists {
			probed = true
		}
		if initCtx.IsGitRepo == nil && hasGitWorktreeEvidence(initStatus) {
			isGit = true
		}
	}
	if initStatus.SessionID == "" {
		initStatus.SessionID = sid
	}
	if initStatus.ProjectID == "" {
		initStatus.ProjectID = pid
	}
	if initCtx.ProjectPicked != nil {
		initStatus.ProjectPicked = *initCtx.ProjectPicked
		if initCtx.IsGitRepo == nil && *initCtx.ProjectPicked {
			isGit = true
		}
	}

	return &chipViewState{
		view:      v,
		deps:      deps,
		slotKey:   buildSlotKey(v, "chip"),
		sessionID: sid,
		projectID: pid,
		isGitRepo: isGit,
		status:    initStatus,
		probed:    probed,
		running:   initCtx.Running || initCtx.SessionRunning || initStatus.Running,
		archived:  initCtx.Archived || initCtx.SessionArchived || initStatus.Archived,
		statusRev: ui.NewSignal[uint64](0),
		menuRev:   ui.NewSignal[uint64](0),
		menuOpen:  ui.NewSignal(false),
		failOpen:  ui.NewSignal(false),
		busyKind:  ui.NewSignal(""),
	}
}

func hasGitWorktreeEvidence(st pluginapi.WorktreeStatusResponse) bool {
	return st.HasActiveWorktree ||
		st.ProjectPicked ||
		st.BranchExists ||
		st.BaseExists ||
		strings.TrimSpace(st.RepoRoot) != ""
}

func (st *chipViewState) uiFontSize() float32 {
	if st.deps.UIFontSize != nil {
		if sz := st.deps.UIFontSize(); sz > 0 {
			return sz
		}
	}
	return theme.FontTitle
}

func (st *chipViewState) bumpStatus() {
	st.statusRev.Set(st.statusRev.Peek() + 1)
}

func (st *chipViewState) bumpMenu() {
	st.menuRev.Set(st.menuRev.Peek() + 1)
}

func (st *chipViewState) handleChangedEvent(payload json.RawMessage) {
	ev, ok := decodeChangedEvent(payload)
	if !ok {
		return
	}
	if ev.SessionID != "" {
		if st.sessionID == "" || ev.SessionID != st.sessionID {
			return
		}
		needMenuBump := false
		if ev.Running != nil && st.running != *ev.Running {
			st.running = *ev.Running
			needMenuBump = true
		}
		if ev.Archived != nil && st.archived != *ev.Archived {
			st.archived = *ev.Archived
			needMenuBump = true
		}
		if needMenuBump {
			st.bumpMenu()
		}
		// 回合刚启动时仅锁定菜单操作，避免在执行期额外触发一次无意义探测；回合结束或普通变更则重查状态。
		if ev.Running != nil && *ev.Running {
			return
		}
		st.loadStatus(false)
		return
	}
	if ev.ProjectID != "" {
		if st.projectID == "" || ev.ProjectID != st.projectID {
			return
		}
		st.loadStatus(false)
		return
	}
	// 空载荷视为全局工作树状态变化（如批量清理），仅当本视图绑定了会话或项目时重查。
	if st.sessionID != "" || st.projectID != "" {
		st.loadStatus(false)
	}
}

func (st *chipViewState) loadStatus(refresh bool) {
	if st.disposed || st.view.Call == nil {
		return
	}
	if st.sessionID == "" && st.projectID == "" {
		return
	}
	st.statusReqGen++
	gen := st.statusReqGen
	req := pluginapi.WorktreeStatusRequest{
		SessionID: st.sessionID,
		ProjectID: st.projectID,
		Refresh:   refresh,
	}
	st.view.Call(rpcWorktreeStatus, marshalArgs(req), func(raw json.RawMessage, err error) {
		if st.disposed || gen != st.statusReqGen || err != nil {
			return
		}
		resp, decErr := decodeJSON[pluginapi.WorktreeStatusResponse](raw)
		if decErr != nil {
			return
		}
		if st.sessionID != "" && resp.SessionID == "" {
			resp.SessionID = st.sessionID
		}
		if strings.TrimSpace(resp.ProjectID) != "" {
			st.projectID = strings.TrimSpace(resp.ProjectID)
		} else if st.projectID != "" {
			resp.ProjectID = st.projectID
		}
		st.status = resp
		st.running = resp.Running
		st.archived = resp.Archived
		if hasGitWorktreeEvidence(resp) {
			st.isGitRepo = true
		}
		if refresh || resp.Exists || resp.Detached || resp.BranchExists || resp.BaseExists || resp.Conflicted || resp.Dirty {
			st.probed = true
		}
		if !resp.HasActiveWorktree && st.menuOpen.Peek() {
			st.menuOpen.Set(false)
		}
		if strings.TrimSpace(resp.Error) == "" && st.failOpen.Peek() {
			st.failOpen.Set(false)
		}
		st.bumpStatus()
		st.bumpMenu()
	})
}

func (st *chipViewState) buildProjectPickToggle(r ui.Reader[theme.Palette], enabled bool) {
	tipFn := wtLocFn(locales.Messages.WtToggleTipOff)
	if enabled {
		tipFn = wtLocFn(locales.Messages.WtToggleTipOn)
	}
	busyFn := func() bool {
		return st.busyKind.Get() != ""
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              "wt-pick-toggle-" + st.slotKey,
		Label:            tipFn,
		Tooltip:          tipFn,
		TooltipPlacement: theme.TooltipTop,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           24,
		MinWidth:         24,
		Padding:          s.Padding(0, 5),
		Align:            s.Center,
		ShrinkZero:       true,
		Disabled:         busyFn,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg, fg := s.Transparent, cur.InkFaint
				hoverBg, hoverFg := cur.CardHover, cur.Ink
				pressBg, pressFg := cur.Elevated, cur.Ink
				if enabled {
					bg, fg = cur.AccentDim, cur.Accent
					hoverBg = cur.Accent.Alpha(theme.Lerp(0.15, 0.22, cur.DarkMix))
					hoverFg = cur.Accent
					pressBg, pressFg = hoverBg, cur.Accent
				}
				return s.Of(
					s.Background(bg),
					s.TextColor(fg),
					s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)),
					s.Pressed(s.Background(pressBg), s.TextColor(pressFg)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			st.runToggleProjectPick(!enabled)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Icon(icons.GitFork).Style(s.Width(14), s.Height(14), s.NoShrink(true))
				if enabled {
					ui.Text(wtLocFn(locales.Messages.WtToggleLabel)).Style(
						s.FontSize(theme.FontLabel),
						s.FontWeight(theme.WeightRegular),
						s.SingleLine(true),
						s.Padding(0, 2, 0, 0),
					)
				}
			})
		},
	})
}

func (st *chipViewState) buildCreateFailedChip(r ui.Reader[theme.Palette]) {
	titleFn := wtLocFn(locales.Messages.WtFailedTitle)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              "wt-fail-chip-" + st.slotKey,
		Label:            titleFn,
		Tooltip:          titleFn,
		TooltipPlacement: theme.TooltipTop,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           24,
		Padding:          s.Padding(0, 7),
		Align:            s.Center,
		ShrinkZero:       true,
		Expanded:         st.failOpen.Get,
		Ref:              &st.failAnchor,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Background(s.Transparent),
					s.TextColor(cur.Warning),
					s.Hover(s.Background(cur.CardHover)),
					s.When(st.failOpen, s.Background(cur.CardHover)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			next := !st.failOpen.Peek()
			if next {
				st.menuOpen.Set(false)
				st.failErrNote = ""
			}
			st.failOpen.Set(next)
			st.bumpMenu()
		},
		Children: func(_ primitive.InteractiveState) {
			action.AnimatedIconGroup("wt-fail-ico-"+st.slotKey, icons.CircleAlert, 14, s.Color{})
		},
	})
}

func (st *chipViewState) buildCreateFailedPopover(r ui.Reader[theme.Palette]) {
	if !st.failOpen.Peek() {
		return
	}
	closeFail := func() {
		st.failOpen.Set(false)
		st.bumpMenu()
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       "wt-fail-popover-" + st.slotKey,
		Anchor:    st.failAnchor,
		Placement: overlay.PlacementTop,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthWide,
		Surface:   overlay.SurfacePanel,
		NoScroll:  true,
		Role:      ui.RoleDialog,
		Label:     wtLocFn(locales.Messages.WtFailedTitle),
		OnClose:   closeFail,
		Body: func(ui.Element) {
			type failBodyKey struct {
				errText string
				errNote string
				busy    string
				loc     string
				uiSize  float32
			}
			ui.DynamicOn(func() failBodyKey {
				_ = st.statusRev.Get()
				_ = st.menuRev.Get()
				return failBodyKey{
					errText: strings.TrimSpace(st.status.Error),
					errNote: st.failErrNote,
					busy:    st.busyKind.Get(),
					loc:     locales.ActiveLocale(),
					uiSize:  st.uiFontSize(),
				}
			}, func(k failBodyKey) {
				if k.errText == "" {
					return
				}
				warning := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
				danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
				ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
				inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
				inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(6)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Icon(icons.CircleAlert).Style(s.Width(13), s.Height(13), s.TextColor(warning), s.NoShrink(true))
						ui.Text(wtLocFn(locales.Messages.WtFailedTitle)).Style(
							s.FontSize(k.uiSize), s.TextColor(ink), s.SingleLine(true),
						)
					})
					ui.Text(wtLocFn(locales.Messages.WtFailedDetail)).Style(
						s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkMuted),
					)
					ui.Box().Style(s.Width(s.Fill), s.MaxHeight(68), s.Overflow(s.Clip)).Children(func() {
						ui.Text(k.errText).Style(
							s.Font("monospace"), s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkFaint),
						)
					})
					if k.errNote != "" {
						ui.Text(k.errNote).Style(
							s.FontSize(theme.FontCaption), s.LineHeight(1.35), s.TextColor(danger),
						)
					}
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(2, 0, 0, 0)).Children(func() {
						action.Button(action.ButtonSpec{
							Key:      "wt-fail-clear-" + st.slotKey,
							Label:    wtLocFn(locales.Messages.WtCreateFailedDismiss),
							Tone:     action.ToneGhost,
							Size:     action.SizeXS,
							Disabled: func() bool { return st.busyKind.Get() != "" },
							OnClick:  st.runClearError,
						})
					})
				})
			})
		},
	})
}

func (st *chipViewState) buildWorktreeChip(
	r ui.Reader[theme.Palette],
	branch string,
	detached, conflicted bool,
	ahead, behind int,
	baseFontSize float32,
) {
	chipSize := max(float32(12), baseFontSize-1)
	markSize := max(float32(11), chipSize-1.5)
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	warn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })

	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:   "wt-chip-" + st.slotKey,
		Label: func() string { return branch },
		Tooltip: func() string {
			return locales.In(locales.ActiveLocale()).WtChipTip(branch)
		},
		TooltipPlacement: theme.TooltipTop,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           24,
		Padding:          s.Padding(0, 8),
		Align:            s.Center,
		Expanded:         st.menuOpen.Get,
		Ref:              &st.menuAnchor,
		ExtraStyle: []s.Attr{
			s.MinWidth(0),
			s.Shrink(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Background(s.Transparent),
					s.TextColor(cur.InkMuted),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					s.When(st.menuOpen, s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			next := !st.menuOpen.Peek()
			if next {
				st.failOpen.Set(false)
				st.menuNote = nil
				st.menuOpen.Set(true)
				st.bumpMenu()
				st.loadStatus(true)
				return
			}
			st.menuOpen.Set(false)
			st.bumpMenu()
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.MinWidth(0)).Children(func() {
				action.AnimatedIconGroup("wt-chip-ico-"+st.slotKey, icons.GitFork, 14, s.Color{})
				nameAttrs := []s.Attr{
					s.FontSize(chipSize),
					s.FontWeight(theme.WeightRegular),
					s.MaxWidth(180),
					s.SingleLine(true),
					s.MinWidth(0),
				}
				if detached {
					nameAttrs = append(nameAttrs, s.TextColor(inkFaint))
				}
				ui.Text(branch).Style(nameAttrs...)
				if ahead > 0 || behind > 0 || conflicted {
					ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
						if ahead > 0 {
							ui.Text(fmt.Sprintf("↑%d", ahead)).Style(
								s.FontSize(markSize),
								s.TextColor(inkFaint),
								s.FontFeatures("tnum"),
								s.SingleLine(true),
							)
						}
						if behind > 0 {
							ui.Text(fmt.Sprintf("↓%d", behind)).Style(
								s.FontSize(markSize),
								s.TextColor(inkFaint),
								s.FontFeatures("tnum"),
								s.SingleLine(true),
							)
						}
						if conflicted {
							ui.Icon(icons.CircleAlert).Style(
								s.Width(12), s.Height(12), s.TextColor(warn), s.NoShrink(true),
							)
						}
					})
				}
				action.DropdownChevron("wt-chip-chev-"+st.slotKey, st.menuOpen, 12, inkFaint)
			})
		},
	})
}
