// render_sidebar.go 实现作用域订阅、挂载级表面实例跟踪、按压修订守卫与 page_sidebar 原生侧栏容器渲染。
package pluginsurface

import (
	"fmt"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

type scopeWatch struct {
	sig   *ui.Signal[uint64]
	fetch func() []Surface
	last  []Surface
	refs  int
}

type mountedSurface struct {
	st        *State
	mountID   string
	docKey    string
	fetch     func() (Surface, bool)
	surfSig   *ui.Signal[*Surface]
	displayed Surface
	draft     *draftState
}

func (ms *mountedSurface) surf() Surface {
	if ms == nil || ms.surfSig == nil {
		return Surface{}
	}
	if p := ms.surfSig.Get(); p != nil {
		return *p
	}
	return Surface{}
}

func (ms *mountedSurface) surfPeek() Surface {
	if ms == nil || ms.surfSig == nil {
		return Surface{}
	}
	if p := ms.surfSig.Peek(); p != nil {
		return *p
	}
	return Surface{}
}

type actionPressGuard struct {
	ctx         *ui.Context
	pressActive bool
	hasPress    bool
	pressSurf   Surface
	pressActID  string
}

func newActionPressGuard() *actionPressGuard {
	return &actionPressGuard{ctx: ui.Current()}
}

func (g *actionPressGuard) attachPress(el ui.Element, ms *mountedSurface, actionIDFn func() string) ui.Element {
	if !el.Valid() || ms == nil {
		return el
	}
	el.OnPress(func(down bool) {
		if down {
			g.pressActive = true
			g.hasPress = true
			g.pressSurf = ms.displayed
			g.pressActID = actionIDFn()
			return
		}
		g.pressActive = false
		// MyGo 在同一松手事件中会紧随 OnPress(false) 同步调用 OnClick；若按压被拖拽取消或移出松手，通过 Post 清除旧按压快照。
		if g.ctx != nil {
			g.ctx.Post(func() {
				if !g.pressActive {
					g.hasPress = false
				}
			})
		}
	})
	return el
}

func (g *actionPressGuard) submitClick(ms *mountedSurface, actionIDFn func() string) {
	if ms == nil || ms.st == nil {
		return
	}
	var (
		snap  Surface
		actID string
	)
	if g.hasPress {
		snap = g.pressSurf
		actID = g.pressActID
		g.hasPress = false
	} else {
		snap = ms.displayed
		actID = actionIDFn()
	}
	_ = ms.st.SubmitActionForRevision(snap, ms.mountID, actID)
}

func surfaceDocKey(surf Surface) string {
	return surf.Owner + "\x00" + surf.Generation + "\x00" + surf.SurfaceID + "\x00" + surf.SessionID + "\x00" + surf.Document.ID
}

func findSurfaceByDocKey(items []Surface, docKey string) (Surface, bool) {
	for i := range items {
		if surfaceDocKey(items[i]) == docKey {
			return items[i], true
		}
	}
	return Surface{}, false
}

func (st *State) findSurfaceByIdentity(id surfaceIdentity) (Surface, bool) {
	if st == nil {
		return Surface{}, false
	}
	for i := range st.surfaces {
		if surfaceIdentityOf(st.surfaces[i]) == id {
			return st.surfaces[i], true
		}
	}
	return Surface{}, false
}

func (st *State) mountSurface(scopeKey string, initial Surface, fetch func() (Surface, bool)) *mountedSurface {
	mountID := scopeKey
	if st != nil {
		st.mountSeq++
		if scopeKey != "" {
			mountID = fmt.Sprintf("%s#%d", scopeKey, st.mountSeq)
		} else {
			mountID = fmt.Sprintf("m#%d", st.mountSeq)
		}
	}
	draft := st.ensureDraft(initial, mountID)
	initCopy := initial
	ms := &mountedSurface{
		st:        st,
		mountID:   mountID,
		docKey:    surfaceDocKey(initial),
		fetch:     fetch,
		surfSig:   ui.NewSignal(&initCopy),
		displayed: initial,
		draft:     draft,
	}
	if st != nil {
		st.mounted = append(st.mounted, ms)
	}
	ui.OnCleanup(func() {
		st.unmountSurface(ms)
	})
	return ms
}

// bindDisplayedSurface 将表面快照与真实绘制帧绑定：仅当目标根元素在 Frame 中实际绘制后才更新 ms.displayed，
// 防止后台 SetSurfaces 尚未重绘到屏幕前，键盘或点击事件误用新修订。
func bindDisplayedSurface(el ui.Element, ms *mountedSurface) {
	if !el.Valid() || ms == nil {
		return
	}
	// DrawOver 内严禁调用 Signal.Get()，此处仅经 surfPeek() 无订阅读取并在实际绘制帧记录屏幕快照。
	el.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		ms.displayed = ms.surfPeek()
	})
	first := true
	ui.Watch(ms.surfSig.Get, func(_, _ *Surface) {
		if first {
			first = false
			return
		}
		el.Repaint()
	})
}

func (st *State) mountDirectSurface(scopeKey string, initial Surface) *mountedSurface {
	sid := surfaceIdentityOf(initial)
	return st.mountSurface(scopeKey, initial, func() (Surface, bool) {
		return st.findSurfaceByIdentity(sid)
	})
}

func (st *State) unmountSurface(ms *mountedSurface) {
	if ms == nil {
		return
	}
	if st == nil {
		ms.draft.wipeSecrets()
		return
	}
	for i, item := range st.mounted {
		if item == ms {
			last := len(st.mounted) - 1
			st.mounted[i] = st.mounted[last]
			st.mounted[last] = nil
			st.mounted = st.mounted[:last]
			break
		}
	}
	st.removeDraft(draftIdentityFor(ms.surfPeek(), ms.mountID))
}

func (st *State) syncMountedSurfaces() {
	if st == nil || len(st.mounted) == 0 {
		return
	}
	for _, ms := range st.mounted {
		if ms == nil || ms.fetch == nil {
			continue
		}
		next, ok := ms.fetch()
		if !ok {
			continue
		}
		if !reflect.DeepEqual(next, ms.surfPeek()) {
			cp := next
			ms.surfSig.Set(&cp)
		}
	}
}

func (st *State) watchScope(key string, fetch func() []Surface) *ui.Signal[uint64] {
	if st == nil {
		return ui.NewSignal(uint64(0))
	}
	if st.scopeRevs == nil {
		st.scopeRevs = make(map[string]*scopeWatch)
	}
	w := st.scopeRevs[key]
	if w == nil {
		w = &scopeWatch{
			sig:   ui.NewSignal(uint64(0)),
			fetch: fetch,
			last:  cloneSurfaces(fetch()),
		}
		st.scopeRevs[key] = w
	} else {
		w.fetch = fetch
	}
	w.refs++
	ui.OnCleanup(func() {
		w.refs--
		if w.refs <= 0 && st.scopeRevs[key] == w {
			delete(st.scopeRevs, key)
		}
	})
	return w.sig
}

func (st *State) syncScopeRevs() {
	if st == nil || len(st.scopeRevs) == 0 {
		return
	}
	for _, w := range st.scopeRevs {
		if w == nil || w.fetch == nil {
			continue
		}
		cur := w.fetch()
		if !reflect.DeepEqual(cur, w.last) {
			w.last = cloneSurfaces(cur)
			w.sig.Set(w.sig.Peek() + 1)
		}
	}
}

// BuildPageSidebarPane 在宿主左侧主侧栏主体区内提供原生滚动容器并响应式渲染目标插件的 page_sidebar 文档；
// 当插件尚未推送文档时调用 fallback 展示极简占位，快照抵达后自动原地切换且保持滚动态与输入焦点稳定。
func (st *State) BuildPageSidebarPane(scrollKey, keyPrefix, owner, slotID string, fallback func()) {
	host := ui.Column().Key(scrollKey+"-host").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	scroll := ui.NewScrollState()
	host.Children(func() {
		layout.NativeScroll(scrollKey, scroll, layout.NativeScrollOptions{
			TopInset:        4,
			BottomInset:     func() float32 { return 4 },
			OnScrollElement: func(sc ui.Element) { edgefade.AttachVerticalScroll(sc, scroll, 14, 22) },
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(8, 10, 8, 10), s.Gap(theme.Space8)).Children(func() {
				if st == nil || st.rev == nil {
					if fallback != nil {
						fallback()
					}
					return
				}
				scopeKey := "sidebar:" + owner + "\x00" + slotID
				fetch := func() []Surface {
					if surf, found := st.PageSidebarSurface(owner, slotID); found {
						return []Surface{surf}
					}
					return nil
				}
				sideRev := st.watchScope(scopeKey, fetch)
				activeKey := ui.NewMemo(func() string {
					_ = sideRev.Get()
					if cur := fetch(); len(cur) > 0 {
						return surfaceDocKey(cur[0])
					}
					return ""
				})
				ui.DynamicOn(activeKey.Get, func(dk string) {
					if dk == "" {
						if fallback != nil {
							fallback()
						}
						return
					}
					initial, ok := findSurfaceByDocKey(fetch(), dk)
					if !ok {
						if fallback != nil {
							fallback()
						}
						return
					}
					ms := st.mountSurface(scopeKey, initial, func() (Surface, bool) {
						return findSurfaceByDocKey(fetch(), dk)
					})
					st.buildPageSidebarReactive(keyPrefix, ms)
				})
			})
		})
	})
}

// BuildPageSidebar 以与 Plume 左侧主侧栏一致的极简无框通透风格渲染独立页插件自定义的 page_sidebar 文档。
func (st *State) BuildPageSidebar(keyPrefix string, surf Surface) {
	ms := st.mountDirectSurface("sidebar-direct", surf)
	st.buildPageSidebarReactive(keyPrefix, ms)
}

func (st *State) buildPageSidebarReactive(keyPrefix string, ms *mountedSurface) {
	r := theme.Reader()
	initSurf := ms.surfPeek()
	kp := keyPrefix + surfaceKeyPrefix(initSurf)

	col := ui.Column().Key(kp+"-sidebar").Style(
		s.Width(s.Fill),
		s.Gap(theme.Space8),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	).Tooltip(func() string {
		return strings.TrimSpace(ms.surf().Document.Tooltip)
	})

	col.Children(func() {
		ui.Show(func() bool {
			doc := ms.surf().Document
			return strings.TrimSpace(doc.Title) != "" || strings.TrimSpace(doc.Badge) != ""
		}, func() {
			ui.Row().Key(kp+"-hd").Style(
				s.Width(s.Fill), s.Height(24), s.Padding(0, 4), s.Align(s.Center), s.Gap(theme.Space6),
			).Children(func() {
				ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Title) != "" }, func() {
					ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Title) }).Style(
						s.FontSize(13), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, colorInkMuted)), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
					)
				})
				ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Badge) != "" }, func() {
					display.Badge(display.BadgeSpec{
						Key:      kp + "-badge",
						Text:     func() string { return strings.TrimSpace(ms.surf().Document.Badge) },
						Tone:     display.BadgeNeutral,
						FontSize: theme.FontMicro,
					})
				})
			})
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Subtitle) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Subtitle) }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.45),
				s.TextColor(theme.ColorOf(r, colorInkFaint)), s.Padding(0, 4),
			)
		})
		st.buildNodesReactive(kp, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{})
		st.buildValidationSummary(ms)
	})
	bindDisplayedSurface(col, ms)
}
