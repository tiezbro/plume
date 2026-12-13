// composer_bar.go 渲染输入框顶栏中的工作树签（对齐 Electron WorktreeChip 无边框 28px 样式）、建树失败单图标提醒与 Popover，并维护纯内存新对话开关状态。
package worktree

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func wtLocFn(fn func(locales.Messages) string) func() string {
	return func() string { return fn(locales.In(locales.ActiveLocale())) }
}

func wtLocNow() locales.Messages { return locales.In(ui.Untrack(locales.ActiveLocale)) }

func (p *Plugin) wtReducedFn(r ui.Reader[theme.Palette]) func() bool {
	tr := theme.ReducedOf(r)
	return func() bool { return tr() || (p.app != nil && p.app.WatchReduceMotion()) }
}

// BuildWorktreeComposerBar 在工作区栏中渲染指定会话的工作树签菜单或建树失败提醒。
func (p *Plugin) BuildWorktreeComposerBar(sessionID string) {
	if !p.enabled.Load() || p.app == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = strings.TrimSpace(p.app.ActiveSessionID())
	}
	if sid == "" {
		return
	}
	r := theme.Reader()
	slotKey := p.composerSlotKey(sid)

	type wtChipKey struct {
		kind                 uint8 // 0=none, 1=failed, 2=active
		branch               string
		detached, conflicted bool
		ahead, behind        int
	}

	// 1. 顶栏芯片：仅在本会话芯片关键字段变化时更新，开关菜单绝不销毁芯片锚点。
	ui.DynamicOn(func() wtChipKey {
		_ = p.watchComposer()
		if !p.enabled.Load() {
			return wtChipKey{}
		}
		snap, ok := p.snapshotOf(sid)
		if !ok {
			return wtChipKey{}
		}
		rec := snap.Record
		if strings.TrimSpace(rec.Error) != "" {
			return wtChipKey{kind: 1}
		}
		if !rec.HasActiveWorktree() {
			return wtChipKey{}
		}
		if !rec.Detached && snap.ProbedAt.IsZero() {
			p.refreshProbeAsync(sid)
		}
		detached := rec.Detached || (!snap.ProbedAt.IsZero() && !snap.Probe.Exists)
		conflicted := !detached && snap.Probe.Conflicted
		return wtChipKey{
			kind: 2, branch: rec.Branch, detached: detached, conflicted: conflicted,
			ahead: snap.Probe.UnmergedCount, behind: snap.Probe.BehindCount,
		}
	}, func(ck wtChipKey) {
		switch ck.kind {
		case 1:
			p.buildCreateFailedChip(r, slotKey, sid)
		case 2:
			p.buildWorktreeChip(r, slotKey, sid, ck.branch, ck.detached, ck.conflicted, ck.ahead, ck.behind)
		}
	})

	// 2. 浮层菜单与失败说明 Popover：独立受控宿主，打开期间内部响应式刷新快照，关闭时完整内容退场消除空壳。
	overlay.PopoverHost(func() bool {
		_ = p.watchComposerMenu()
		_ = p.watchComposer()
		if !p.enabled.Load() || !p.composer.failOpen || p.composer.failSessionID != sid || p.composer.failSlotKey != slotKey {
			return false
		}
		snap, ok := p.snapshotOf(sid)
		return ok && strings.TrimSpace(snap.Record.Error) != ""
	}, overlay.PopoverHostOptions{}, func() {
		p.buildCreateFailedPopover(r, slotKey, sid)
	})
	overlay.PopoverHost(func() bool {
		_ = p.watchComposerMenu()
		_ = p.watchComposer()
		if !p.enabled.Load() || !p.composer.menuOpen || p.composer.menuSessionID != sid || p.composer.menuSlotKey != slotKey {
			return false
		}
		snap, ok := p.snapshotOf(sid)
		return ok && snap.Record.HasActiveWorktree()
	}, overlay.PopoverHostOptions{}, func() {
		p.buildWorktreeMenuPopover(r, slotKey, sid)
	})
}

func (p *Plugin) composerSlotKey(sid string) string {
	if p.app != nil {
		if rp := p.app.CurrentWindow().RenderPane; rp != nil && strings.TrimSpace(rp.ID) != "" {
			return rp.ID + ":" + sid
		}
	}
	return sid
}

func (p *Plugin) uiFontSize() float32 {
	if p.app != nil {
		if sz := p.app.Prefs.FontSizeValue(); sz > 0 {
			return sz
		}
	}
	return theme.FontTitle
}

func (p *Plugin) menuAnchorFor(slotKey string) *ui.Element {
	if p.composer.menuAnchors == nil {
		p.composer.menuAnchors = map[string]*ui.Element{}
	}
	h, ok := p.composer.menuAnchors[slotKey]
	if !ok || h == nil {
		h = &ui.Element{}
		p.composer.menuAnchors[slotKey] = h
	}
	return h
}

func (p *Plugin) failAnchorFor(slotKey string) *ui.Element {
	if p.composer.failAnchors == nil {
		p.composer.failAnchors = map[string]*ui.Element{}
	}
	h, ok := p.composer.failAnchors[slotKey]
	if !ok || h == nil {
		h = &ui.Element{}
		p.composer.failAnchors[slotKey] = h
	}
	return h
}

// HasActiveWorktree 报告指定会话是否存在活跃工作树记录（不含建树失败记录）。
func (p *Plugin) HasActiveWorktree(sessionID string) bool {
	if !p.enabled.Load() {
		return false
	}
	snap, ok := p.snapshotOf(sessionID)
	return ok && snap.Record.HasActiveWorktree()
}

// WorktreePickForProject 返回指定项目当前新对话是否勾选了工作树（纯内存态，不持久化）。
func (p *Plugin) WorktreePickForProject(projectID string) bool {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return false
	}
	if cur := p.picks.Load(); cur != nil {
		return (*cur)[pid]
	}
	return false
}

// SetWorktreePickForProject 设置指定项目当前新对话的工作树开关并同步并发快照。
func (p *Plugin) SetWorktreePickForProject(projectID string, on bool) {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return
	}
	for {
		cur := p.picks.Load()
		next := make(map[string]bool, lenMapBool(cur)+1)
		if cur != nil {
			for k, v := range *cur {
				next[k] = v
			}
		}
		if on {
			next[pid] = true
		} else {
			delete(next, pid)
		}
		if p.picks.CompareAndSwap(cur, &next) {
			break
		}
	}
	p.SyncProjectSnapshotsOnUI()
}

func (p *Plugin) consumeWorktreePick(projectID string) bool {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return false
	}
	for {
		cur := p.picks.Load()
		if cur == nil || !(*cur)[pid] {
			return false
		}
		next := make(map[string]bool, len(*cur))
		for k, v := range *cur {
			if k != pid {
				next[k] = v
			}
		}
		if p.picks.CompareAndSwap(cur, &next) {
			return true
		}
	}
}

func lenMapBool(m *map[string]bool) int {
	if m == nil {
		return 0
	}
	return len(*m)
}

func (p *Plugin) buildCreateFailedChip(r ui.Reader[theme.Palette], slotKey, sid string) {
	openMemo := ui.NewMemo(func() bool {
		_ = p.watchComposerMenu()
		return p.composer.failOpen && p.composer.failSessionID == sid && p.composer.failSlotKey == slotKey
	})
	anchorPtr := p.failAnchorFor(slotKey)
	titleFn := wtLocFn(locales.Messages.WtFailedTitle)

	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              "wt-fail-chip-" + slotKey,
		Label:            titleFn,
		Tooltip:          titleFn,
		TooltipPlacement: theme.TooltipTop,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           24,
		Padding:          s.Padding(0, 7),
		Align:            s.Center,
		ShrinkZero:       true,
		Expanded:         openMemo.Get,
		Ref:              anchorPtr,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Background(s.Transparent), s.TextColor(cur.Warning),
					s.Hover(s.Background(cur.CardHover)),
					s.When(openMemo, s.Background(cur.CardHover)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			if p.composer.failOpen && p.composer.failSessionID == sid && p.composer.failSlotKey == slotKey {
				p.composer.failOpen, p.composer.failSessionID, p.composer.failSlotKey = false, "", ""
			} else {
				p.composer.menuOpen, p.composer.menuSessionID, p.composer.menuSlotKey = false, "", ""
				p.composer.failOpen, p.composer.failSessionID, p.composer.failSlotKey = true, sid, slotKey
			}
			p.notifyMenuUI()
		},
		Children: func(_ primitive.InteractiveState) {
			action.AnimatedIconGroup("wt-fail-ico-"+slotKey, icons.CircleAlert, 14, s.Color{})
		},
	})
}

func (p *Plugin) buildCreateFailedPopover(r ui.Reader[theme.Palette], slotKey, sid string) {
	if !p.composer.failOpen || p.composer.failSessionID != sid || p.composer.failSlotKey != slotKey {
		return
	}
	anchor := *p.failAnchorFor(slotKey)
	uiSize := p.uiFontSize()
	closeFail := func() {
		p.composer.failOpen, p.composer.failSessionID, p.composer.failSlotKey = false, "", ""
		p.notifyMenuUI()
	}
	overlay.Popover(overlay.PopoverSpec{
		Key:       "wt-fail-popover-" + slotKey,
		Anchor:    anchor,
		Placement: overlay.PlacementTop,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthWide,
		Surface:   overlay.SurfacePanel,
		NoScroll:  true,
		Role:      ui.RoleDialog,
		Label:     func() string { return wtLocNow().WtFailedTitle() },
		OnClose:   closeFail,
		Body: func(ui.Element) {
			ui.DynamicOn(func() string {
				_ = p.watchComposer()
				snap, ok := p.snapshotOf(sid)
				if !ok {
					return ""
				}
				return snap.Record.Error
			}, func(errText string) {
				if strings.TrimSpace(errText) == "" {
					return
				}
				warning := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
				ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
				inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
				inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(6)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Icon(icons.CircleAlert).Style(s.Width(13), s.Height(13), s.TextColor(warning), s.NoShrink(true))
						ui.Text(wtLocFn(locales.Messages.WtFailedTitle)).Style(s.FontSize(uiSize), s.TextColor(ink), s.SingleLine(true))
					})
					ui.Text(wtLocFn(locales.Messages.WtFailedDetail)).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkMuted))
					ui.Box().Style(s.Width(s.Fill), s.MaxHeight(68), s.Overflow(s.Clip)).Children(func() {
						ui.Text(errText).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(inkFaint))
					})
				})
			})
		},
	})
}

func (p *Plugin) buildWorktreeChip(r ui.Reader[theme.Palette], slotKey, sid, branch string, detached, conflicted bool, ahead, behind int) {
	uiSize := max(float32(12), p.uiFontSize()-1)
	openMemo := ui.NewMemo(func() bool {
		_ = p.watchComposerMenu()
		return p.composer.menuOpen && p.composer.menuSessionID == sid && p.composer.menuSlotKey == slotKey
	})
	anchorPtr := p.menuAnchorFor(slotKey)
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	warn := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })

	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              "wt-chip-" + slotKey,
		Label:            func() string { return branch },
		Tooltip:          func() string { return locales.WtChipTip(branch) },
		TooltipPlacement: theme.TooltipTop,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           24,
		Padding:          s.Padding(0, 8),
		Align:            s.Center,
		Expanded:         openMemo.Get,
		Ref:              anchorPtr,
		ExtraStyle: []s.Attr{
			s.MinWidth(0), s.Shrink(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Background(s.Transparent), s.TextColor(cur.InkMuted),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					s.When(openMemo, s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() {
			if p.composer.menuOpen && p.composer.menuSessionID == sid && p.composer.menuSlotKey == slotKey {
				p.composer.menuOpen, p.composer.menuSessionID, p.composer.menuSlotKey = false, "", ""
			} else {
				p.composer.failOpen, p.composer.failSessionID, p.composer.failSlotKey = false, "", ""
				p.composer.menuOpen, p.composer.menuSessionID, p.composer.menuSlotKey = true, sid, slotKey
				p.composer.menuNote = nil
				p.refreshProbeAsync(sid)
			}
			p.notifyMenuUI()
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.MinWidth(0)).Children(func() {
				action.AnimatedIconGroup("wt-chip-ico-"+slotKey, icons.GitFork, 14, s.Color{})
				nameAttrs := []s.Attr{s.FontSize(uiSize), s.FontWeight(theme.WeightRegular), s.MaxWidth(180), s.SingleLine(true), s.MinWidth(0)}
				if detached {
					nameAttrs = append(nameAttrs, s.TextColor(inkFaint))
				}
				ui.Text(branch).Style(nameAttrs...)
				if ahead > 0 || behind > 0 || conflicted {
					markSize := max(float32(11), uiSize-1.5)
					ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
						if ahead > 0 {
							ui.Text(fmt.Sprintf("↑%d", ahead)).Style(s.FontSize(markSize), s.TextColor(inkFaint), s.FontFeatures("tnum"), s.SingleLine(true))
						}
						if behind > 0 {
							ui.Text(fmt.Sprintf("↓%d", behind)).Style(s.FontSize(markSize), s.TextColor(inkFaint), s.FontFeatures("tnum"), s.SingleLine(true))
						}
						if conflicted {
							ui.Icon(icons.CircleAlert).Style(s.Width(12), s.Height(12), s.TextColor(warn), s.NoShrink(true))
						}
					})
				}
				action.DropdownChevron("wt-chip-chev-"+slotKey, openMemo, 12, inkFaint)
			})
		},
	})
}
