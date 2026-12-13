// section.go 定义环境卡片分区位置、内置分区标识、渲染快照及纯计算排序/过滤/提醒聚合函数。
package environment

import (
	"cmp"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

// Place 表示环境卡片内分区的垂直落位区域，顺序固定为 head → vcs → background → output → foot。
type Place string

const (
	PlaceHead       Place = "head"
	PlaceVCS        Place = "vcs"
	PlaceBackground Place = "background"
	PlaceOutput     Place = "output"
	PlaceFoot       Place = "foot"
)

// SectionID 唯一标识环境卡片内的一个独立分区，用于显隐偏好、折叠记忆与右键菜单目录。
type SectionID string

const (
	SectionOpenIn     SectionID = "openIn"
	SectionGitBranch  SectionID = "git/branch"
	SectionGitActions SectionID = "git/actions"
	SectionPlans      SectionID = "plans"
	SectionReferences SectionID = "references"
)

// SectionMeta 描述右键「显示哪些内容」菜单中的单条分区元信息。
type SectionMeta struct {
	ID    SectionID
	Place Place
	Order int
	Label string
}

// SectionSnapshot 汇总单帧渲染期某一个环境分区的展示元信息、状态信号与渲染闭包。
type SectionSnapshot struct {
	ID         SectionID
	Place      Place
	Order      int
	Label      string
	ShowCount  bool
	ItemCount  int
	HasContent bool
	Running    bool
	Attention  string
	Render     func()
}

func placeRank(place Place) int {
	switch place {
	case PlaceHead:
		return 0
	case PlaceVCS:
		return 1
	case PlaceBackground:
		return 2
	case PlaceOutput:
		return 3
	case PlaceFoot:
		return 4
	default:
		return 5
	}
}

// SortSections 按 Place 固定顺序与同区 Order 升序返回新的分区切片副本，不修改入参。
func SortSections(sections []SectionSnapshot) []SectionSnapshot {
	if len(sections) == 0 {
		return nil
	}
	out := make([]SectionSnapshot, len(sections))
	copy(out, sections)
	slices.SortStableFunc(out, func(a, b SectionSnapshot) int {
		if c := cmp.Compare(placeRank(a.Place), placeRank(b.Place)); c != 0 {
			return c
		}
		return cmp.Compare(a.Order, b.Order)
	})
	return out
}

// VisibleSectionsByPlace 返回指定 Place 下未被隐藏且有实际内容的分区，按 Order 稳定升序排列。
func VisibleSectionsByPlace(prefs Prefs, sections []SectionSnapshot, place Place) []SectionSnapshot {
	if len(sections) == 0 {
		return nil
	}
	out := make([]SectionSnapshot, 0, len(sections))
	for _, sec := range sections {
		if sec.Place != place || !sec.HasContent || prefs.IsHidden(sec.ID) {
			continue
		}
		out = append(out, sec)
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortStableFunc(out, func(a, b SectionSnapshot) int {
		return cmp.Compare(a.Order, b.Order)
	})
	return out
}

// CollectAttention 按排序顺序收集未隐藏分区的顶栏提醒短语，自动忽略已隐藏分区与空白文案。
func CollectAttention(prefs Prefs, sections []SectionSnapshot) []string {
	sorted := SortSections(sections)
	if len(sorted) == 0 {
		return nil
	}
	out := make([]string, 0, len(sorted))
	for _, sec := range sorted {
		if prefs.IsHidden(sec.ID) {
			continue
		}
		if note := strings.TrimSpace(sec.Attention); note != "" {
			out = append(out, note)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MenuCatalog 按卡片分区顺序提取右键「显示哪些内容」菜单目录并按 ID 去重。
func MenuCatalog(sections []SectionSnapshot) []SectionMeta {
	sorted := SortSections(sections)
	if len(sorted) == 0 {
		return nil
	}
	seen := make(map[SectionID]struct{}, len(sorted))
	out := make([]SectionMeta, 0, len(sorted))
	for _, sec := range sorted {
		if sec.ID == "" {
			continue
		}
		if _, exists := seen[sec.ID]; exists {
			continue
		}
		seen[sec.ID] = struct{}{}
		out = append(out, SectionMeta{
			ID:    sec.ID,
			Place: sec.Place,
			Order: sec.Order,
			Label: sec.Label,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// HasAnyVisibleContent 判断当前偏好下是否至少存在一个未隐藏且有内容的分区；
// 返回 false 时卡片展示空态并露出「选择显示的内容」恢复入口。
func HasAnyVisibleContent(prefs Prefs, sections []SectionSnapshot) bool {
	for _, sec := range sections {
		if sec.HasContent && !prefs.IsHidden(sec.ID) {
			return true
		}
	}
	return false
}

// CardSurfaceColor 返回环境卡片的实底表面色，与同列停靠的计划卡片统一采用 p.Float，保证深/浅主题同列双卡明度一致。
func CardSurfaceColor(p theme.Palette) s.Color {
	return p.Float
}

const (
	// CardHeightSpringDur 是宽屏常驻概览卡片外框高度变化的临界阻尼弹簧时长（无过冲、连点实时转向）。
	CardHeightSpringDur = 180 * time.Millisecond
	// CardSectionRevealDur 是概览卡片中会话专属动态区块新现时的轻柔淡入上浮时长。
	CardSectionRevealDur = 140 * time.Millisecond
	// CardSectionRevealOffsetY 是会话专属动态区块新现时的垂直轻上浮位移。
	CardSectionRevealOffsetY float32 = 4
)

// CardBandKey 汇总单个环境卡片分区的细粒度签名、可见性与当前会话标识，驱动 ui.DynamicOn 精确增量刷新。
type CardBandKey struct {
	Sig        uint64
	HasVisible bool
	SessionID  string
}

// CardBandSource 定义单个环境卡片分区的细粒度签名读取器与惰性快照构建函数。
type CardBandSource struct {
	Key   func() CardBandKey
	Build func() []SectionSnapshot
}

// CardLiveSpec 为常驻外框环境卡片 BuildCardLive 提供响应式上下文、可用高度与五段独立分区源。
type CardLiveSpec struct {
	Context        func() ContextHost
	MaxAvailHeight func() float32
	Quick          CardBandSource
	Head           CardBandSource
	VCS            CardBandSource
	Body           CardBandSource
	Foot           CardBandSource
}

// IsSessionScopedSection 报告环境卡片分区是否属于会话专属动态区块（跨会话新现淡入、切走瞬卸）。
func IsSessionScopedSection(place Place) bool {
	return place == PlaceBackground || place == PlaceOutput || place == PlaceFoot
}

// attachSectionReveal 为新出现的会话专属区块附加纯 GPU 140ms 淡入与 4px 轻上浮落位，禁用 Scale 与 Mask。
func attachSectionReveal(el ui.Element, reduced bool) {
	if reduced {
		return
	}
	spec := ui.Animation{Duration: CardSectionRevealDur, Ease: theme.EasePlumeOut, NonMotion: true}
	prog := ui.NewAnimated(float32(0), spec)
	prog.Animate(1, spec)
	el.Style(
		ui.LiveOpacity(prog),
		ui.LivePose(func() s.Transform {
			if k := prog.Get(); k < 0.999 {
				return s.Transform{Y: CardSectionRevealOffsetY * (1 - k)}
			}
			return s.Transform{}
		}),
	)
}

func shouldRevealSessionSection(mountedReady bool, prevSID, curSID string, prevIDs map[SectionID]bool, secID SectionID) bool {
	if !mountedReady {
		return false
	}
	if prevSID != "" && curSID != "" && prevSID != curSID {
		return true
	}
	return !prevIDs[secID]
}

func recordBandSectionIDs(secs []SectionSnapshot) map[SectionID]bool {
	if len(secs) == 0 {
		return nil
	}
	out := make(map[SectionID]bool, len(secs))
	for _, sec := range secs {
		out[sec.ID] = true
	}
	return out
}

func bandTopBorderAttr(r ui.Reader[theme.Palette], hasAbove func() bool) s.Attr {
	return s.Dynamic(func() s.Attr {
		if !hasAbove() {
			return s.Attr{}
		}
		return s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(r.Get().LineFloat))
	})
}

func buildLiveStaticBand(
	r ui.Reader[theme.Palette],
	key string,
	bandKey *ui.Memo[CardBandKey],
	buildFn func() []SectionSnapshot,
	hasAbove func() bool,
) {
	ui.Show(func() bool { return bandKey.Get().HasVisible }, func() {
		attrs := []s.Attr{s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space4, theme.Space6)}
		if hasAbove != nil {
			attrs = append(attrs, bandTopBorderAttr(r, hasAbove))
		}
		ui.Column().Key(key).Style(attrs...).Children(func() {
			ui.DynamicOn(bandKey.Get, func(k CardBandKey) {
				if !k.HasVisible || buildFn == nil {
					return
				}
				for _, sec := range ui.Untrack(buildFn) {
					if sec.Render == nil {
						continue
					}
					render := sec.Render
					ui.Column().Key("env-sec-" + string(sec.ID)).Style(s.Width(s.Fill)).Children(func() {
						render()
					})
				}
			})
		})
	})
}

// BuildCardLive 渲染宽屏常驻外框环境卡片：
// 外框 env-card 与顶栏跨会话零销毁重建，五段分区各自通过细粒度签名按需增量更新；
// 高度变化走 180ms 临界阻尼弹簧平滑伸缩，会话专属动态区切走瞬卸、新现播放 140ms 淡入与 4px 轻上浮。
func BuildCardLive(st *State, spec CardLiveSpec) {
	if st == nil || spec.Context == nil {
		return
	}
	c := ui.Current()
	r := theme.Reader()
	initCtx := ui.Untrack(spec.Context)
	st.ResetForSession(initCtx.SessionID, initCtx.CWD)
	st.OverlayVisible = false

	readReduced := func() bool {
		return spec.Context().Reduced || r.Get().Reduced
	}
	peekReduced := func() bool {
		return ui.Untrack(spec.Context).Reduced || r.Peek().Reduced
	}
	wantOpenFn := func() bool {
		_ = st.Version()
		ctx := spec.Context()
		return st.IsEffectiveOpen(ModeDocked, Host{ContextHost: ctx}.currentPrefs())
	}

	quickKey := ui.NewMemo(spec.Quick.Key)
	headKey := ui.NewMemo(spec.Head.Key)
	vcsKey := ui.NewMemo(spec.VCS.Key)
	bodyKey := ui.NewMemo(spec.Body.Key)
	footKey := ui.NewMemo(spec.Foot.Key)
	hasAnyMemo := ui.NewMemo(func() bool {
		return quickKey.Get().HasVisible ||
			headKey.Get().HasVisible ||
			vcsKey.Get().HasVisible ||
			bodyKey.Get().HasVisible ||
			footKey.Get().HasVisible
	})

	heightSpring := ui.Animation{
		Spring:    ui.SpringOptions{Duration: CardHeightSpringDur, Bounce: 0},
		NonMotion: true,
	}
	heightAnim := ui.NewAnimated(float32(0), heightSpring)
	heightReady := ui.NewSignal(false)
	borderPad := float32(2)
	lastTargetH := float32(0)

	card := ui.Column().Key("env-card").Ref(&st.CardHandle).Style(
		s.Width(s.Fill), s.MaxHeight(s.Percent(100)),
		s.Shrink(1), s.MinHeight(0),
		s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RCard), s.BorderColor(cur.LineFloat),
				s.Background(CardSurfaceColor(cur)), theme.PopoverShadowAttr(cur.DarkMix),
			)
		}),
		s.Dynamic(func() s.Attr {
			if readReduced() || !heightReady.Get() {
				return s.Attr{}
			}
			if h := heightAnim.Get(); h > 0 {
				return s.Height(s.Px(h))
			}
			return s.Attr{}
		}),
	)
	card.IgnoreInput(func() bool { return !wantOpenFn() })
	card.ObserveInput(func(ev ui.InputEvent) {
		if !ui.Untrack(wantOpenFn) {
			return
		}
		if ev.Kind != ui.InputPointerDown || ev.Button != 1 || st.SectionsMenu {
			return
		}
		b := card.Bounds()
		st.CloseMenus()
		st.SectionsMenu = true
		st.UsePointAnchor = true
		st.SectionsPoint = ui.Point{X: b.X + ev.X, Y: b.Y + ev.Y}
		st.Touch()
	})

	cardSize := card.Size()
	ui.Watch(func() float32 {
		if !wantOpenFn() {
			return 0
		}
		return cardSize.Get().Height
	}, func(h, _ float32) {
		st.LastCardHeight = h
	})

	cardMounted := false
	c.Post(func() { cardMounted = true })

	prevBodySID, prevFootSID := initCtx.SessionID, initCtx.SessionID
	var prevBodyIDs, prevFootIDs map[SectionID]bool
	firstBodyWatch, firstFootWatch := true, true
	ui.Watch(bodyKey.Get, func(k, _ CardBandKey) {
		if firstBodyWatch {
			firstBodyWatch = false
			return
		}
		if !k.HasVisible {
			prevBodySID = k.SessionID
			prevBodyIDs = nil
		}
	})
	ui.Watch(footKey.Get, func(k, _ CardBandKey) {
		if firstFootWatch {
			firstFootWatch = false
			return
		}
		if !k.HasVisible {
			prevFootSID = k.SessionID
			prevFootIDs = nil
		}
	})

	var contentSize ui.Reader[ui.Size]
	card.Children(func() {
		content := ui.Column().Key("env-card-content").Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				maxH := float32(0)
				if spec.MaxAvailHeight != nil {
					maxH = spec.MaxAvailHeight()
				}
				if readReduced() || !heightReady.Get() {
					if maxH > 0 {
						return s.MaxHeight(s.Px(max(float32(120), maxH-borderPad)))
					}
					return s.Attr{}
				}
				if maxH > 0 {
					return s.Of(
						s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0),
						s.MaxHeight(s.Px(max(float32(120), maxH-borderPad))),
					)
				}
				return s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0))
			}),
		)
		contentSize = content.Size()
		content.Children(func() {
			topHost := Host{ContextHost: ContextHost{
				OnCloseSubMenus: func() {
					if fn := ui.Untrack(spec.Context).OnCloseSubMenus; fn != nil {
						fn()
					}
				},
			}}
			buildCardTopHeader(r, st, topHost)

			buildLiveStaticBand(r, "env-card-quick", quickKey, spec.Quick.Build, nil)
			buildLiveStaticBand(r, "env-card-head", headKey, spec.Head.Build, func() bool {
				return quickKey.Get().HasVisible
			})
			buildLiveStaticBand(r, "env-card-vcs", vcsKey, spec.VCS.Build, func() bool {
				return quickKey.Get().HasVisible || headKey.Get().HasVisible
			})

			ui.Show(func() bool { return bodyKey.Get().HasVisible }, func() {
				bodyScroll := st.EnsureBodyScroll()
				ui.Column().Key("env-card-body-wrap").Style(
					s.Width(s.Fill), s.Shrink(1), s.MinHeight(0),
					bandTopBorderAttr(r, func() bool {
						return quickKey.Get().HasVisible || headKey.Get().HasVisible || vcsKey.Get().HasVisible
					}),
				).Children(func() {
					layout.NativeScroll("env-card-body", bodyScroll, layout.NativeScrollOptions{
						FitContent:  true,
						GuardNested: true,
						TopInset:    2,
						BottomInset: func() float32 { return 6 },
					}, func() {
						ui.Column().Key("env-card-body-inner").Style(s.Width(s.Fill), s.Padding(0, 0, theme.Space8, 0)).Children(func() {
							ui.DynamicOn(bodyKey.Get, func(k CardBandKey) {
								if !k.HasVisible || spec.Body.Build == nil {
									return
								}
								secs := ui.Untrack(spec.Body.Build)
								host := Host{ContextHost: ui.Untrack(spec.Context)}
								for i, sec := range secs {
									reveal := shouldRevealSessionSection(cardMounted, prevBodySID, k.SessionID, prevBodyIDs, sec.ID)
									buildGroupWithReveal(r, host, sec, i > 0, readReduced, reveal)
								}
								prevBodySID = k.SessionID
								prevBodyIDs = recordBandSectionIDs(secs)
							})
						})
					})
					buildCardBodyBottomFade(r, bodyScroll)
				})
			})

			ui.Show(func() bool { return !hasAnyMemo.Get() }, func() {
				ui.DynamicOn(c.Locale, func(loc string) {
					buildEmptySectionsPrompt(locales.In(loc), st)
				})
			})

			ui.Show(func() bool { return footKey.Get().HasVisible }, func() {
				ui.Column().Key("env-card-foot").Style(
					s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space4, theme.Space6),
					bandTopBorderAttr(r, func() bool {
						return quickKey.Get().HasVisible || headKey.Get().HasVisible || vcsKey.Get().HasVisible || bodyKey.Get().HasVisible
					}),
				).Children(func() {
					ui.DynamicOn(footKey.Get, func(k CardBandKey) {
						if !k.HasVisible || spec.Foot.Build == nil {
							return
						}
						secs := ui.Untrack(spec.Foot.Build)
						for _, sec := range secs {
							if sec.Render == nil {
								continue
							}
							render := sec.Render
							secEl := ui.Column().Key("env-sec-" + string(sec.ID)).Style(s.Width(s.Fill))
							if shouldRevealSessionSection(cardMounted, prevFootSID, k.SessionID, prevFootIDs, sec.ID) {
								attachSectionReveal(secEl, ui.Untrack(readReduced))
							}
							secEl.Children(func() { render() })
						}
						prevFootSID = k.SessionID
						prevFootIDs = recordBandSectionIDs(secs)
					})
				})
			})
		})
	})

	if contentSize != nil {
		ui.Watch(func() float32 {
			return contentSize.Get().Height
		}, func(innerH, _ float32) {
			if innerH <= 0 {
				return
			}
			if !heightReady.Peek() {
				if ch := cardSize.Peek().Height; ch >= innerH && ch-innerH <= 6 {
					borderPad = ch - innerH
				}
				target := innerH + borderPad
				lastTargetH = target
				heightAnim.Jump(target)
				heightReady.Set(true)
				return
			}
			target := innerH + borderPad
			if target-lastTargetH <= 0.5 && lastTargetH-target <= 0.5 {
				return
			}
			lastTargetH = target
			if peekReduced() {
				heightAnim.Jump(target)
			} else {
				heightAnim.Animate(target, heightSpring)
			}
		})
	}
}
