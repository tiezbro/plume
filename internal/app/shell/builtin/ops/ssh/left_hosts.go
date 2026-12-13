// left_hosts.go 实现 plume.ssh 的 RailPageSidebarContributor：以与 Plume 左侧主侧边栏同源的极简无框风格
// 渲染顶部「新建主机」胶囊、轻量融底搜索框、单行运维工具条及可折叠吸顶主机分组列表。
package ssh

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	sshSecPinned    = "__pinned__"
	sshSecUngrouped = "__ungrouped__"
	sshSecSearch    = "__search__"
)

type hostSection struct {
	Key         string
	Title       string
	GroupToAdd  string
	Collapsible bool
	Hosts       []domain.PublicHost
}

type sidebarHostsSnap struct {
	Query    string
	Sections []hostSection
	ByKey    map[string]hostSection
	ByID     map[string]domain.PublicHost
}

// HasRailPageSidebar 报告 plume.ssh 为其独立页提供自定义左侧主侧边栏。
func (p *Plugin) HasRailPageSidebar(pageID string) bool {
	return p.enabled.Load() && pageID == domain.RailPageID
}

// BuildRailPageSidebar 在宿主左侧主侧栏主体区（顶部导航胶囊栏下方、底部系统栏上方）渲染同风格加密主机库。
func (p *Plugin) BuildRailPageSidebar(m locales.Messages, req stateplugins.PageSidebarReq) {
	if !p.enabled.Load() || req.PageID != domain.RailPageID {
		return
	}
	p.ensureUISignals()
	p.ui.mounted.Store(true)

	c := ui.Current()
	r := theme.Reader()
	kp := req.KeyPrefix
	reducedFn := p.reduceMotionFn(r, req.ReducedMotion)
	scroll := kit.EnsureScroll(&p.hostsScroll)
	if kp != "" {
		scroll = kit.EnsureScroll(&p.drawerScroll)
	}

	// 1. 顶部固定区：padTop=0 使「新建主机」胶囊与默认侧栏「新对话」保持 0px 垂直像素对齐，左右 10px 同轴。
	ui.Column().Key(kp+"ssh-sidebar-top").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10, 4, 10), s.Gap(6),
	).Children(func() {
		p.buildNewHostCapsule(m, kp)
		p.buildSidebarSearchBox(m, kp)
		p.buildSidebarOpsBar(m, kp)
	})

	// 2. 中部可滚动加密主机列表（复用主侧栏同款吸顶毛玻璃底板、可折叠分组与悬停操作浮现动效）。
	scrollTopYSig := ui.NewSignal[float32](0)
	vibrancy := c.Vibrancy()
	isVibrant := func() bool {
		if kp != "" {
			return req.VibrantOuter
		}
		return vibrancy.Get()
	}
	initPal := r.Peek()
	applyStickyBg := func(el ui.Element) {
		alpha := anim.AnimateToOrJump(func() float32 {
			if !isVibrant() {
				return 0
			}
			if scroll != nil && scroll.Y() > 1 {
				if rect := el.Bounds(); rect.H > 0 && rect.Y <= scrollTopYSig.Get()+14 {
					return 1
				}
			}
			return 0
		}, anim.HoverFadeAnimation(), reducedFn)
		el.Style(s.Dynamic(func() s.Attr {
			cur := r.Get()
			if !isVibrant() {
				return s.Background(resolveStickyBg(req.StickyBg, initPal, cur))
			}
			av := alpha.Get()
			if av <= 0.005 {
				return s.Attr{}
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.WindowBg.Alpha(theme.Lerp(0.84, 0.86, cur.DarkMix)*av)))
		}))
	}

	snapMemo := ui.NewMemo(func() *sidebarHostsSnap {
		_ = p.watchHosts()
		if p.app != nil {
			_ = p.app.Signals.Watch(kit.DomainSidebar)
			_ = p.app.Signals.Watch(kit.DomainPlugins)
		}
		query := p.ui.hostSearch.Get()
		lm := liveMessages(c, m)
		var hosts []domain.PublicHost
		if st := p.Store(); st != nil {
			hosts = st.ListPublic("", query)
		}
		snap := &sidebarHostsSnap{
			Query: query,
			ByKey: make(map[string]hostSection, 4),
			ByID:  make(map[string]domain.PublicHost, len(hosts)),
		}
		for _, h := range hosts {
			snap.ByID[h.ID] = h
		}
		if len(hosts) > 0 {
			snap.Sections = p.groupHostsForSidebar(hosts, query, lm)
			for _, sec := range snap.Sections {
				snap.ByKey[sec.Key] = sec
			}
		}
		return snap
	})
	secKeysMemo := ui.NewMemoFunc(func() []string {
		secs := snapMemo.Get().Sections
		out := make([]string, len(secs))
		for i, sec := range secs {
			out[i] = sec.Key
		}
		return out
	}, slices.Equal)

	layout.NativeScroll(kp+"ssh-hosts-scroll", scroll, layout.NativeScrollOptions{
		TopInset:    4,
		BottomInset: func() float32 { return 4 },
		OnScrollElement: func(sc ui.Element) {
			edgefade.AttachVerticalScroll(sc, scroll, 14, 22)
			sz := sc.Size()
			ui.Watch(sz.Get, func(curSz, _ ui.Size) {
				if curSz.Height > 0 {
					scrollTopYSig.Set(sc.Bounds().Y)
				}
			})
		},
	}, func() {
		ui.Column().Key(kp+"ssh-hosts-list").Style(s.Width(s.Fill), s.Padding(6, 10, 8, 10)).Children(func() {
			ui.Show(func() bool { return len(snapMemo.Get().ByID) == 0 }, func() {
				ui.Column().Key(kp+"ssh-sidebar-empty").Style(
					s.Width(s.Fill), s.Padding(24, 8), s.Align(s.Center),
				).Children(func() {
					ui.Text(func() string {
						if strings.TrimSpace(snapMemo.Get().Query) != "" {
							return "未找到匹配的主机"
						}
						return liveMessages(c, m).SshHostsEmpty()
					}).Style(
						s.FontSize(13), s.LineHeight(1.625),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
				})
			})
			ui.Show(func() bool { return len(snapMemo.Get().ByID) > 0 }, func() {
				ui.For(secKeysMemo, func(k string) string { return k }, func(secKey string) {
					p.buildHostSectionGroup(m, kp, secKey, snapMemo, secKeysMemo, applyStickyBg, reducedFn)
				})
			})
		})
	})
}

func (p *Plugin) buildHostSectionGroup(
	m locales.Messages,
	kp, secKey string,
	snapMemo *ui.Memo[*sidebarHostsSnap],
	secKeysMemo *ui.Memo[[]string],
	applyStickyBg func(ui.Element),
	reducedFn func() bool,
) {
	openFn := func() bool {
		_ = p.watchHosts()
		sec, ok := snapMemo.Get().ByKey[secKey]
		return !ok || !sec.Collapsible || !p.isHostSectionCollapsed(secKey)
	}
	hostIDsMemo := ui.NewMemoFunc(func() []string {
		sec, ok := snapMemo.Get().ByKey[secKey]
		if !ok {
			return nil
		}
		ids := make([]string, len(sec.Hosts))
		for i, h := range sec.Hosts {
			ids[i] = h.ID
		}
		return ids
	}, slices.Equal)

	ui.Column().Key(kp+"ssh-sec-wrap-"+secKey).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			keys := secKeysMemo.Get()
			if len(keys) > 0 && keys[0] != secKey {
				return s.Padding(14, 0, 0, 0)
			}
			return s.Padding(0)
		}),
	).Children(func() {
		p.buildHostSectionHeader(m, kp, secKey, snapMemo, openFn, applyStickyBg, reducedFn)
		anim.PlumeCollapseDynamic(kp+"ssh-col-"+secKey, openFn, reducedFn, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.For(hostIDsMemo, func(id string) string { return id }, func(hostID string) {
					p.buildSidebarHostRow(m, kp, hostID, snapMemo)
				})
			})
		})
	})
}

func (p *Plugin) buildHostSectionHeader(
	m locales.Messages,
	kp, secKey string,
	snapMemo *ui.Memo[*sidebarHostsSnap],
	openFn func() bool,
	applyStickyBg func(ui.Element),
	reducedFn func() bool,
) {
	c := ui.Current()
	r := theme.Reader()
	key := kp + "ssh-sec-" + secKey
	collapsible := secKey != sshSecSearch
	canAdd := secKey != sshSecSearch

	wrap := ui.Box().Key("box-"+key).Style(
		s.Width(s.Fill), s.Position(s.Sticky), s.Top(0), s.ZIndex(20),
	)
	if applyStickyBg != nil {
		applyStickyBg(wrap)
	}
	hoveredSig := ui.NewSignal(false)
	wrap.OnHover(func(in bool) { hoveredSig.Set(in) })
	fgColor := func() s.Color {
		cur := r.Get()
		if hoveredSig.Get() {
			return cur.InkMuted
		}
		return cur.InkFaint
	}
	titleFn := func() string { return snapMemo.Get().ByKey[secKey].Title }
	countsFn := func() (live, total int) {
		_ = p.watchTabs()
		hosts := snapMemo.Get().ByKey[secKey].Hosts
		return p.connectedCountIn(hosts), len(hosts)
	}

	wrap.Children(func() {
		renderContent := func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text(titleFn).Style(
					s.FontSize(13), s.FontWeight(theme.WeightMedium),
					s.TextColor(fgColor), s.SingleLine(true), s.MinWidth(0),
				)
				if collapsible {
					anim.RotatingChevronReveal(openFn, hoveredSig, 12, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted }), ui.Untrack(reducedFn))
				}
				ui.Spacer()
				ui.Show(func() bool {
					live, _ := countsFn()
					return !openFn() || live > 0
				}, func() {
					alpha := anim.AnimateToOrJump(func() float32 {
						if canAdd && hoveredSig.Get() {
							return 0
						}
						return 1
					}, anim.HoverFadeAnimation(), reducedFn)
					ui.Row().Key(key+"-summary").Style(
						s.Gap(4), s.Align(s.Center), ui.LiveOpacity(alpha),
					).Children(func() {
						hasLiveFn := func() bool {
							live, _ := countsFn()
							return live > 0
						}
						ui.Show(hasLiveFn, func() {
							ui.Box().Style(
								s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
								s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })),
							)
						})
						ui.Text(func() string {
							live, total := countsFn()
							if live > 0 {
								return fmt.Sprintf("%d/%d", live, total)
							}
							return strconv.Itoa(total)
						}).Style(s.FontSize(11.5), s.TextColor(fgColor), s.SingleLine(true))
					})
				})
			})
		}
		if collapsible {
			action.RowSurface(primitive.ClickableBoxSpec{
				Key:      key,
				Label:    titleFn,
				Tone:     primitive.ToneBare,
				Radius:   primitive.RadiusBtn,
				Height:   28,
				Padding:  s.Padding(0, 8),
				Expanded: openFn,
				OnClick: func() {
					p.toggleHostSectionCollapsed(secKey)
					p.notifyHosts()
				},
				Children: func(_ primitive.InteractiveState) {
					renderContent()
				},
			})
		} else {
			ui.Row().Key(key).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Align(s.Center)).Children(renderContent)
		}
		if canAdd {
			ui.Show(hoveredSig, func() {
				addLbl := func() string { return liveMessages(c, m).SshHostsAdd() }
				theme.ApplyMotion(
					ui.Row().Key(key+"-actions").Style(
						s.Position(s.Absolute), s.Right(6), s.Bottom(0), s.Height(28), s.Align(s.Center), s.Gap(2),
					),
					anim.HoverRevealTransition(),
				).Children(func() {
					action.IconButton(action.IconSpec{
						Key:      key + "-add",
						Icon:     icons.Plus,
						Label:    addLbl,
						Tooltip:  addLbl,
						Size:     22,
						IconSize: 13,
						OnClick: func() {
							p.openNewHostModal(snapMemo.Peek().ByKey[secKey].GroupToAdd)
						},
					})
				})
			})
		}
	})
}
