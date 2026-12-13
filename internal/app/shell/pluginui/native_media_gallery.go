// native_media_gallery.go 实现通用宿主原生视图 media_gallery（主页/面板虚拟网格、全页灯箱、谱系跳转与批注衍生）
// 以及对话流内嵌 (UISlotToolCard, NativeViewMediaGallery/NativeViewGallery) 实时更新工具卡渲染器。
package pluginui

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

type gallerySurfaceVM struct {
	richListVM[pluginapi.MediaGalleryItem, pluginapi.MediaGalleryDetailResponse]
	emptyLib              bool
	lbZoom                float32
	thumbCache, fullCache map[string]*ui.Bitmap
}

func renderNativeMediaGallery(deps RichSurfaceDeps, nvCtx NativeViewContext) {
	base, _ := newRichListVM[pluginapi.MediaGalleryItem, pluginapi.MediaGalleryDetailResponse](deps, nvCtx)
	vm := &gallerySurfaceVM{
		richListVM: base,
		lbZoom:     1.0,
		thumbCache: map[string]*ui.Bitmap{},
		fullCache:  map[string]*ui.Bitmap{},
	}
	vm.loadList(richLoadOpts{})

	cardsMemo := ui.NewMemoFunc(func() []pluginsurface.MediaGalleryCardSpec {
		_ = vm.listRev.Get()
		return mapSlice(vm.items, convertGalleryCard)
	}, func(a, b []pluginsurface.MediaGalleryCardSpec) bool { return len(a) == 0 && len(b) == 0 })

	pluginsurface.RenderMediaGallery(pluginsurface.MediaGalleryViewSpec{
		Key:               "native-gallery-" + sanitizeSurfaceSegment(nvCtx.SurfaceID),
		Title:             firstNonEmptyStr(nvCtx.Title, nvCtx.DisplayName, nvCtx.PluginID),
		SearchQuery:       vm.searchSig,
		SearchPlaceholder: locales.GallerySearchPlaceholder,
		EmptyTitle:        locales.GalleryEmptyTitle,
		EmptyBody:         locales.GalleryEmptyBody,
		NoMatchText:       locales.GalleryNoMatch,
		CountText:         locales.GalleryCountLabel,
		Items:             cardsMemo.Get,
		EmptyLibrary:      func() bool { return revRead(vm.listRev, &vm.emptyLib) },
		Loading:           func() bool { return revRead(vm.listRev, &vm.listLdg) },
		ErrorText:         func() string { return revRead(vm.listRev, &vm.listErr) },
		ThumbBitmap: func(c pluginsurface.MediaGalleryCardSpec) *ui.Bitmap {
			return vm.h.cachedImg(vm.thumbCache, firstNonEmptyStr(c.ThumbRef, c.MediaRef), true)
		},
		OnSearchChange: func(_ string) { vm.loadList(richLoadOpts{updateUI: true}) },
		OnRefresh:      func() { vm.loadList(richLoadOpts{refresh: true, updateUI: true}) },
		OnSelect:       vm.openLightbox,
		Lightbox:       vm.buildLightbox,
	})
}

func (vm *gallerySurfaceVM) loadList(opts richLoadOpts) {
	query, emptyLib := vm.searchSig.Peek(), false
	vm.loadPages(opts.updateUI, func(p, off int, cur string) ([]pluginapi.MediaGalleryItem, bool, string, error) {
		var resp pluginapi.MediaGalleryListResponse
		req := pluginapi.MediaGalleryListRequest{
			Query:   query,
			Cursor:  cur,
			Offset:  off,
			Limit:   pluginapi.MaxViewListLimit,
			Refresh: opts.refresh && p == 0,
		}
		err := vm.h.rpc(pluginapi.MediaGalleryRPCList, req, &resp)
		if err == nil && p == 0 {
			emptyLib = resp.EmptyLibrary
		}
		return resp.Items, resp.HasMore, resp.NextCursor, err
	}, func() {
		vm.emptyLib = emptyLib
		if vm.selID != "" && vm.detail == nil {
			vm.openLightbox(vm.selID)
		}
	})
}

func (vm *gallerySurfaceVM) openLightbox(itemID string) {
	vm.lbZoom = 1.0
	req := pluginapi.MediaGalleryDetailRequest{ItemID: strings.TrimSpace(itemID)}
	vm.loadOne(itemID, pluginapi.MediaGalleryRPCDetail, req, richOneOpts{updateUI: true})
}

func (vm *gallerySurfaceVM) runAction(item pluginapi.MediaGalleryItem, actionID string, params map[string]string) {
	vm.h.goGen(nil, 0, func() func() {
		var resp pluginapi.MediaGalleryActionResponse
		if vm.h.hasRT {
			req := pluginapi.MediaGalleryActionRequest{ItemID: item.ID, ActionID: actionID, Params: params}
			if err := vm.h.rpc(pluginapi.MediaGalleryRPCAction, req, &resp); err != nil {
				vm.h.mgr.reportError(vm.h.nvCtx.PluginID, err)
				return nil
			}
			// 插件明确拒绝（!OK）时仅展示错误消息并中止，严禁穿透执行本地兜底动作。
			if !resp.OK {
				vm.h.applyEffects("", "", "", resp.Message, true, nil)
				return nil
			}
		}
		refs, openSID, copyRef := resp.AttachMediaRefs, resp.OpenSessionID, resp.CopyMediaRef
		if !vm.h.hasRT {
			switch actionID {
			case "attach":
				if len(refs) == 0 && item.MediaRef != "" {
					refs = []string{item.MediaRef}
				}
			case "open_session":
				openSID = firstNonEmptyStr(openSID, item.SessionID)
			case "copy":
				copyRef = firstNonEmptyStr(copyRef, item.MediaRef)
			}
		}
		vm.h.applyEffects(resp.DraftText, "", openSID, resp.Message, false, refs)
		if copyRef != "" && vm.h.deps.CopyImage != nil {
			if err := vm.h.deps.CopyImage(vm.h.nvCtx.PluginID, vm.h.nvCtx.SurfaceID, copyRef); err != nil {
				vm.h.mgr.reportError(vm.h.nvCtx.PluginID, err)
			}
		}
		return func() {
			if resp.Refresh {
				vm.loadList(richLoadOpts{refresh: true, updateUI: true})
			}
			if resp.SelectItemID != "" {
				vm.openLightbox(resp.SelectItemID)
			}
		}
	})
}

func (vm *gallerySurfaceVM) buildLightbox() *pluginsurface.MediaGalleryLightboxSpec {
	_, _ = vm.detRev.Get(), vm.listRev.Get()
	if vm.selID == "" {
		return nil
	}
	idx := slices.IndexFunc(vm.items, func(it pluginapi.MediaGalleryItem) bool { return it.ID == vm.selID })
	var item pluginapi.MediaGalleryItem
	if vm.detail != nil && vm.detail.Item.ID != "" && (vm.detail.Item.ID == vm.selID || idx < 0) {
		item = vm.detail.Item
	} else if idx >= 0 {
		item = vm.items[idx]
	} else {
		return nil
	}
	var prevFn, nextFn func()
	if n := len(vm.items); idx >= 0 && n >= 2 {
		pID, nID := vm.items[(idx-1+n)%n].ID, vm.items[(idx+1)%n].ID
		prevFn = func() { vm.openLightbox(pID) }
		nextFn = func() { vm.openLightbox(nID) }
	}
	card := convertGalleryCard(item)
	fullBmp := vm.h.cachedImg(vm.fullCache, item.MediaRef, false)
	if fullBmp == nil {
		fullBmp = vm.h.cachedImg(vm.thumbCache, firstNonEmptyStr(card.ThumbRef, card.MediaRef), true)
	}
	return &pluginsurface.MediaGalleryLightboxSpec{
		Item:             card,
		FullBitmap:       fullBmp,
		Lineage:          buildGalleryLineageNodes(item, vm.detail),
		Zoom:             vm.lbZoom,
		Loading:          vm.detLdg,
		CanOpenSession:   strings.TrimSpace(item.SessionID) != "",
		CloseLabel:       locales.LightboxCloseLabel,
		AnnotateLabel:    locales.GalleryAnnotate,
		AttachLabel:      locales.ImgGenMenuAddToChat,
		CopyLabel:        locales.LightboxCopyLabel,
		OpenSessionLabel: locales.GalleryLocateChat,
		OnClose:          func() { vm.openLightbox("") },
		OnSelectLineage:  vm.openLightbox,
		OnPrev:           prevFn,
		OnNext:           nextFn,
		OnZoomChange: func(z float32) {
			vm.lbZoom = z
			bumpRev(vm.detRev)
		},
		OnAnnotate: func(_ string) {
			if vm.h.deps.OpenAnnotate == nil {
				return
			}
			sid := firstNonEmptyStr(item.SessionID, vm.h.nvCtx.SessionID)
			vm.h.deps.OpenAnnotate(vm.h.nvCtx.PluginID, vm.h.nvCtx.SurfaceID, item.MediaRef, sid, func(derivedRef string, _ []byte) {
				p := map[string]string{"parentMediaRef": item.MediaRef, "relation": "annotated"}
				if t := strings.TrimSpace(derivedRef); t != "" {
					p["mediaRef"] = t
				}
				vm.runAction(item, "annotate", p)
			})
		},
		OnAttach:      func(_ string) { vm.runAction(item, "attach", nil) },
		OnCopy:        func(_ string) { vm.runAction(item, "copy", nil) },
		OnOpenSession: func(_ string) { vm.runAction(item, "open_session", nil) },
	}
}

func renderNativeMediaGalleryToolCard(deps RichSurfaceDeps, nvCtx NativeViewContext) {
	h, thumbCache := newRichAsyncHost(deps, nvCtx), map[string]*ui.Bitmap{}
	payloadSeq := ui.NewSignal(h.mgr.NativeViewPayloadSeq(nvCtx.SurfaceID))
	if h.mgr != nil {
		sid := nvCtx.SurfaceID
		ui.OnCleanup(h.mgr.watchUI(h.c, func() {
			if seq := h.mgr.NativeViewPayloadSeq(sid); seq != 0 && seq != payloadSeq.Peek() {
				payloadSeq.Set(seq)
			}
		}))
	}
	ui.DynamicOn(payloadSeq.Get, func(_ uint64) {
		wire, cards := resolveMediaToolCardPayload(nvCtx)
		panelTarget := firstNonEmptyStr(wire.PanelTarget, externalSlotKey(nvCtx.PluginID, "gallery"))
		pluginsurface.RenderMediaGalleryToolCard(pluginsurface.MediaGalleryToolCardSpec{
			Key:              "native-gal-card-" + sanitizeSurfaceSegment(nvCtx.SurfaceID),
			Title:            firstNonEmptyStr(wire.Title, nvCtx.Title, nvCtx.DisplayName, nvCtx.PluginID),
			Status:           wire.Status,
			StatusTone:       wire.StatusTone,
			ErrorText:        wire.ErrorText,
			Items:            cards,
			OpenGalleryLabel: locales.ImgGenMenuGallery,
			AttachLabel:      locales.ImgGenMenuAddToChat,
			ThumbBitmap: func(c pluginsurface.MediaGalleryCardSpec) *ui.Bitmap {
				return h.cachedImg(thumbCache, firstNonEmptyStr(c.ThumbRef, c.MediaRef), true)
			},
			OnOpenLightbox: func(item pluginsurface.MediaGalleryCardSpec) {
				p := map[string]any{"itemId": item.ID, "mediaRef": item.MediaRef}
				if nvCtx.SessionID != "" {
					p["sessionId"] = nvCtx.SessionID
				}
				go h.act(true, uischema.HostActionOpenPanel, panelTarget, p)
			},
			OnAttach: func(item pluginsurface.MediaGalleryCardSpec) {
				if ref := strings.TrimSpace(item.MediaRef); ref != "" {
					go h.act(true, uischema.HostActionDraftInSession, nvCtx.SessionID, map[string]any{"attachMediaRefs": []any{ref}})
				}
			},
		})
	})
}

func convertGalleryCard(it pluginapi.MediaGalleryItem) pluginsurface.MediaGalleryCardSpec {
	return pluginsurface.MediaGalleryCardSpec{
		ID: it.ID, Title: it.Title, Prompt: it.Prompt, Model: it.Model, AspectRatio: it.AspectRatio,
		Kind: it.Kind, MediaRef: it.MediaRef, ThumbRef: it.ThumbRef, FamilySize: it.FamilySize,
	}
}

func buildGalleryLineageNodes(
	cur pluginapi.MediaGalleryItem, detail *pluginapi.MediaGalleryDetailResponse,
) []pluginsurface.MediaGalleryLineageNode {
	if detail == nil || len(detail.Family) == 0 {
		return nil
	}
	rel := map[string]string{cur.ID: "current"}
	for _, e := range detail.Edges {
		if e.ChildID == cur.ID {
			rel[e.ParentID] = firstNonEmptyStr(e.Relation, "parent")
		} else if e.ParentID == cur.ID {
			rel[e.ChildID] = firstNonEmptyStr(e.Relation, "child")
		}
	}
	return mapSlice(detail.Family, func(m pluginapi.MediaGalleryItem) pluginsurface.MediaGalleryLineageNode {
		return pluginsurface.MediaGalleryLineageNode{
			ID:       m.ID,
			Title:    firstNonEmptyStr(m.Title, m.Prompt, m.ID),
			Relation: rel[m.ID],
			Active:   m.ID == cur.ID,
		}
	})
}

type mediaCardWire struct {
	Title, Status, StatusTone, ErrorText, Error, PanelTarget, ItemID, MediaRef, ThumbRef string
	Items, Images                                                                        []pluginapi.MediaGalleryItem
	MediaGallery, Gallery                                                                *mediaCardWire
}

func resolveMediaToolCardPayload(nvCtx NativeViewContext) (w mediaCardWire, cards []pluginsurface.MediaGalleryCardSpec) {
	raw := nvCtx.Details
	if live, _, ok := nvCtx.Manager.NativeViewPayload(nvCtx.SurfaceID); ok {
		raw = live
	}
	if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '{' && json.Unmarshal(t, &w) == nil {
		if w.MediaGallery != nil {
			w = *w.MediaGallery
		} else if w.Gallery != nil {
			w = *w.Gallery
		}
	}
	w.ErrorText = firstNonEmptyStr(w.ErrorText, w.Error)
	if len(w.Items) == 0 {
		w.Items = w.Images
	}
	cards = mapSlice(w.Items, convertGalleryCard)
	if len(cards) == 0 && strings.TrimSpace(w.MediaRef) != "" {
		cards = []pluginsurface.MediaGalleryCardSpec{{
			ID:       firstNonEmptyStr(w.ItemID, "item-0"),
			Title:    w.Title,
			MediaRef: w.MediaRef,
			ThumbRef: w.ThumbRef,
		}}
	}
	if nvCtx.IsError && w.ErrorText == "" {
		w.ErrorText = firstNonEmptyStr(nvCtx.Result, nvCtx.Summary)
		w.StatusTone = firstNonEmptyStr(w.StatusTone, "danger")
	}
	return w, cards
}
