// render_sidebar.go 实现独立页插件自定义 page_sidebar 原生侧栏容器（含滚动态隔离）与文档渲染。
package pluginsurface

import (
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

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

func surfaceDocKey(surf Surface) string {
	return surf.Owner + "\x00" + surf.SessionID + "\x00" + surf.Document.ID
}

func findSurfaceByDocKey(items []Surface, docKey string) []Surface {
	for i := range items {
		if surfaceDocKey(items[i]) == docKey {
			return []Surface{items[i]}
		}
	}
	return nil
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
// 当插件尚未推送文档时调用 fallback 展示极简占位，快照抵达后自动原地切换且保持滚动态隔离。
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
				sideRev := st.watchScope("sidebar:"+owner+"\x00"+slotID, func() []Surface {
					if surf, found := st.PageSidebarSurface(owner, slotID); found {
						return []Surface{surf}
					}
					return nil
				})
				ui.DynamicOn(sideRev.Get, func(_ uint64) {
					if surf, found := st.PageSidebarSurface(owner, slotID); found {
						st.BuildPageSidebar(keyPrefix, surf)
						return
					}
					if fallback != nil {
						fallback()
					}
				})
			})
		})
	})
}

// BuildPageSidebar 以与 Plume 左侧主侧栏一致的极简无框通透风格渲染独立页插件自定义的 page_sidebar 文档。
func (st *State) BuildPageSidebar(keyPrefix string, surf Surface) {
	r := theme.Reader()
	doc := surf.Document
	kp := keyPrefix + surfaceKeyPrefix(surf)
	attrs := []s.Attr{s.Width(s.Fill), s.Gap(theme.Space8)}
	if doc.Disabled {
		attrs = append(attrs, s.Opacity(0.55))
	}
	col := ui.Column().Key(kp + "-sidebar").Style(attrs...)
	if tip := strings.TrimSpace(doc.Tooltip); tip != "" {
		col.Tooltip(tip)
	}
	col.Children(func() {
		title := strings.TrimSpace(doc.Title)
		badge := strings.TrimSpace(doc.Badge)
		if title != "" || badge != "" {
			ui.Row().Key(kp+"-hd").Style(
				s.Width(s.Fill), s.Height(24), s.Padding(0, 4), s.Align(s.Center), s.Gap(theme.Space6),
			).Children(func() {
				if title != "" {
					ui.Text(title).Style(
						s.FontSize(13), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
					)
				}
				if badge != "" {
					display.Badge(display.BadgeSpec{
						Key:      kp + "-badge",
						Text:     func() string { return badge },
						Tone:     display.BadgeNeutral,
						FontSize: theme.FontMicro,
					})
				}
			})
		}
		if sub := strings.TrimSpace(doc.Subtitle); sub != "" {
			ui.Text(sub).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })), s.Padding(0, 4))
		}
		st.buildNodes(kp, surf, doc.Nodes, false)
		st.buildValidationSummary(surf)
	})
}
