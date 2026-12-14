// native_rich_surfaces.go 实现通用宿主原生视图注册入口、共享异步 RPC/分页底座
// 以及 diff_workspace（含按需惰性 DiffStateCache 调度与受控宿主动作派发）原生渲染器。
package pluginui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

// RichSurfaceDeps 为 diff_workspace 与 media_gallery 通用宿主原生渲染器注入窄宿主回调（零 PluginID 硬编码）。
type RichSurfaceDeps struct {
	LoadBitmap       func(pluginID, surfaceID, mediaRef string) *ui.Bitmap
	LoadThumbBitmap  func(pluginID, surfaceID, mediaRef string, maxSide int) *ui.Bitmap
	OpenAnnotate     func(pluginID, surfaceID, mediaRef, sessionID string, onSaved func(derivedMediaRef string, rawPNG []byte))
	CopyImage        func(pluginID, surfaceID, mediaRef string) error
	CopyText         func(text string)
	EditorTheme      func(pal theme.Palette, bg s.Color) *editor.Theme
	OpenSettings     func(section string)
	NewChatInProject func(projectID string)
	// NewDiffCache 可选覆盖每实例 DiffStateCache 构造，供无头测试观测 Stats()，不引入包级指针表。
	NewDiffCache func(surfaceID string) *diffstream.DiffStateCache
}

// RegisterRichNativeViews 注册 diff_workspace 与 media_gallery（含 diff/gallery 兼容枚举）原生渲染器，零 WebView 实例化。
func RegisterRichNativeViews(m *Manager, deps RichSurfaceDeps) {
	if m == nil {
		return
	}
	diffFn := func(c NativeViewContext) { renderNativeDiffWorkspace(deps, c) }
	galFn := func(c NativeViewContext) { renderNativeMediaGallery(deps, c) }
	cardFn := func(c NativeViewContext) { renderNativeMediaGalleryToolCard(deps, c) }
	for _, sl := range []pluginapi.UISlotKind{pluginapi.UISlotPage, pluginapi.UISlotPanel} {
		for _, k := range []pluginapi.NativeViewKind{pluginapi.NativeViewDiffWorkspace, pluginapi.NativeViewDiff} {
			m.RegisterNativeView(NativeViewKey{Slot: sl, Kind: k}, diffFn)
		}
		for _, k := range []pluginapi.NativeViewKind{pluginapi.NativeViewMediaGallery, pluginapi.NativeViewGallery} {
			m.RegisterNativeView(NativeViewKey{Slot: sl, Kind: k}, galFn)
		}
	}
	for _, k := range []pluginapi.NativeViewKind{pluginapi.NativeViewMediaGallery, pluginapi.NativeViewGallery} {
		m.RegisterNativeView(NativeViewKey{Slot: pluginapi.UISlotToolCard, Kind: k}, cardFn)
	}
}

type richAsyncHost struct {
	c       *ui.Context
	mgr     *Manager
	deps    RichSurfaceDeps
	nvCtx   NativeViewContext
	lifeCtx context.Context
	hasRT   bool
}

func newRichAsyncHost(deps RichSurfaceDeps, nvCtx NativeViewContext) richAsyncHost {
	base := context.Background()
	if nvCtx.Manager != nil && nvCtx.Manager.lifeCtx != nil {
		base = nvCtx.Manager.lifeCtx
	}
	lifeCtx, cancel := context.WithCancel(base)
	ui.OnCleanup(cancel)
	return richAsyncHost{
		c:       ui.Current(),
		mgr:     nvCtx.Manager,
		deps:    deps,
		nvCtx:   nvCtx,
		lifeCtx: lifeCtx,
		hasRT:   nvCtx.Manager != nil && nvCtx.Manager.HasRuntime(),
	}
}

func (h richAsyncHost) rpc(method string, req, dst any) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(h.lifeCtx, slotInvokeTimeout)
	defer cancel()
	resp, err := h.mgr.invokeMountedUIRPC(ctx, h.nvCtx.PluginID, pluginapi.UIRPCRequest{
		SurfaceID: h.nvCtx.SurfaceID,
		Method:    method,
		SessionID: h.nvCtx.SessionID,
		Args:      raw,
	})
	if err != nil || dst == nil || len(bytes.TrimSpace(resp.Result)) == 0 {
		return err
	}
	return json.Unmarshal(bytes.TrimSpace(resp.Result), dst)
}

// goGen 在受控后台协程执行 work，经启动前捕获的 c.Post 切回 UI 线程并按可选单调世代号防乱序写回。
func (h richAsyncHost) goGen(gen *uint64, want uint64, work func() func()) {
	go func() {
		if h.lifeCtx.Err() != nil {
			return
		}
		if apply := work(); apply != nil {
			h.c.Post(func() {
				if gen == nil || want == *gen {
					apply()
				}
			})
		}
	}()
}

func (h richAsyncHost) act(when bool, kind uischema.HostActionKind, target string, payload map[string]any) {
	if !when || h.mgr == nil || h.lifeCtx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.lifeCtx, slotInvokeTimeout)
	defer cancel()
	act := uischema.HostAction{Kind: kind, Target: target, Payload: payload}
	if _, err := h.mgr.ExecuteHostAction(ctx, h.nvCtx.PluginID, h.nvCtx.SurfaceID, act); err != nil {
		h.mgr.reportError(h.nvCtx.PluginID, err)
	}
}

func (h richAsyncHost) applyEffects(draft, openURL, openSID, msg string, isErr bool, refs []string) {
	p := map[string]any{}
	if d := strings.TrimSpace(draft); d != "" {
		p["text"] = d
	}
	var anyRefs []any
	for _, r := range refs {
		if t := strings.TrimSpace(r); t != "" {
			anyRefs = append(anyRefs, t)
		}
	}
	if len(anyRefs) > 0 {
		p["attachMediaRefs"] = anyRefs
	}
	h.act(len(p) > 0, uischema.HostActionDraftInSession, h.nvCtx.SessionID, p)
	if u := strings.TrimSpace(openURL); u != "" {
		h.act(true, uischema.HostActionOpenExternal, u, nil)
	}
	if sid := strings.TrimSpace(openSID); sid != "" {
		h.act(true, uischema.HostActionOpenSession, sid, nil)
	}
	if m := strings.TrimSpace(msg); m != "" {
		nt := "info"
		if isErr {
			nt = "error"
		}
		h.act(true, uischema.HostActionNotify, "", map[string]any{"title": m, "type": nt})
	}
}

func (h richAsyncHost) cachedImg(cache map[string]*ui.Bitmap, ref string, thumb bool) *ui.Bitmap {
	if ref == "" {
		return nil
	}
	if bmp, ok := cache[ref]; ok {
		return bmp
	}
	var bmp *ui.Bitmap
	if thumb && h.deps.LoadThumbBitmap != nil {
		bmp = h.deps.LoadThumbBitmap(h.nvCtx.PluginID, h.nvCtx.SurfaceID, ref, 320)
	} else if !thumb && h.deps.LoadBitmap != nil {
		bmp = h.deps.LoadBitmap(h.nvCtx.PluginID, h.nvCtx.SurfaceID, ref)
	}
	cache[ref] = bmp
	return bmp
}

// richListVM 承载 diff_workspace 与 media_gallery 共享的 UI 线程私有状态与分页/详情世代调度（零互斥锁）。
type richListVM[Item, Det any] struct {
	h                      richAsyncHost
	listRev, detRev        *ui.Signal[uint64]
	searchSig              *ui.Signal[string]
	items                  []Item
	detail                 *Det
	listErr, selID, detErr string
	listLdg, detLdg        bool
	listGen, detGen        uint64
}

func newRichListVM[Item, Det any](deps RichSurfaceDeps, nvCtx NativeViewContext) (richListVM[Item, Det], string) {
	h := newRichAsyncHost(deps, nvCtx)
	itemID, filter, query := parseRichInitContext(nvCtx.InitialContext)
	return richListVM[Item, Det]{
		h:         h,
		listLdg:   h.hasRT,
		selID:     itemID,
		detLdg:    h.hasRT && itemID != "",
		listRev:   ui.NewSignal(uint64(0)),
		detRev:    ui.NewSignal(uint64(0)),
		searchSig: ui.NewSignal(query),
	}, filter
}

func (v *richListVM[Item, Det]) loadPages(
	updateUI bool, fetch func(page, off int, cur string) ([]Item, bool, string, error), onOK func(),
) {
	if !v.h.hasRT {
		return
	}
	if updateUI {
		v.listErr, v.listLdg = "", true
		bumpRev(v.listRev)
	}
	v.listGen++
	v.h.goGen(&v.listGen, v.listGen, func() func() {
		var all []Item
		var err error
		for p, off, cur := 0, 0, ""; p < 8 && len(all) < 1000 && v.h.lifeCtx.Err() == nil && err == nil; p++ {
			items, more, next, rpcErr := fetch(p, off, cur)
			err, all = rpcErr, append(all, items...)
			cur, off = next, off+len(items)
			if !more || len(items) == 0 {
				break
			}
		}
		return func() {
			v.listLdg = false
			if err != nil {
				v.listErr = err.Error()
			} else {
				v.listErr, v.items = "", all
				onOK()
			}
			bumpRev(v.listRev)
		}
	})
}

type richLoadOpts struct{ refresh, updateUI bool }
type richOneOpts struct{ updateUI, keepErr bool }

func (v *richListVM[Item, Det]) loadOne(itemID, method string, req any, opts richOneOpts) {
	itemID = strings.TrimSpace(itemID)
	canLoad := itemID != "" && v.h.hasRT
	if opts.updateUI {
		v.selID, v.detErr, v.detLdg = itemID, "", canLoad
		if !canLoad {
			v.detail = nil
		}
		bumpRev(v.detRev)
	}
	if !canLoad {
		return
	}
	v.detGen++
	v.h.goGen(&v.detGen, v.detGen, func() func() {
		var resp Det
		err := v.h.rpc(method, req, &resp)
		return func() {
			v.detLdg = false
			if err == nil {
				v.detail, v.detErr = &resp, ""
			} else if opts.keepErr {
				v.detErr = err.Error()
			}
			bumpRev(v.detRev)
		}
	})
}

func bumpRev(sig *ui.Signal[uint64]) { sig.Set(sig.Peek() + 1) }

func revRead[T any](sig *ui.Signal[uint64], ptr *T) T {
	_ = sig.Get()
	return *ptr
}

func mapSlice[A, B any](src []A, fn func(A) B) []B {
	out := make([]B, len(src))
	for i, v := range src {
		out[i] = fn(v)
	}
	return out
}

func parseRichInitContext(raw json.RawMessage) (itemID, filter, query string) {
	var env struct{ ItemID, SelectItemID, Filter, Query string }
	if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '{' && json.Unmarshal(t, &env) == nil {
		return firstNonEmptyStr(env.SelectItemID, env.ItemID), strings.TrimSpace(env.Filter), strings.TrimSpace(env.Query)
	}
	return "", "", ""
}

type diffPatchEntry struct {
	open, active, loaded bool
	resp                 pluginapi.DiffWorkspacePatchResponse
	err                  string
}

var diffBodyNotices = map[string]func() string{
	"bin":   locales.GitDiffBinary,
	"big":   locales.PrDiffTruncatedLines,
	"load":  locales.GitDiffLoading,
	"empty": locales.GitDiffNoLineDiff,
}

type diffSurfaceVM struct {
	richListVM[pluginapi.DiffWorkspaceItem, pluginapi.DiffWorkspaceDetailResponse]
	cache                   *diffstream.DiffStateCache
	patchRev                *ui.Signal[uint64]
	filters                 []string
	activeFilter, emptyHint string
	files                   map[string]*diffPatchEntry
}

func renderNativeDiffWorkspace(deps RichSurfaceDeps, nvCtx NativeViewContext) {
	r := theme.Reader()
	var cache *diffstream.DiffStateCache
	if deps.NewDiffCache != nil {
		cache = deps.NewDiffCache(nvCtx.SurfaceID)
	}
	if cache == nil {
		cache = diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
	}
	ui.OnCleanup(cache.Clear)

	base, initFilter := newRichListVM[pluginapi.DiffWorkspaceItem, pluginapi.DiffWorkspaceDetailResponse](deps, nvCtx)
	vm := &diffSurfaceVM{
		richListVM:   base,
		cache:        cache,
		patchRev:     ui.NewSignal(uint64(0)),
		activeFilter: initFilter,
		files:        map[string]*diffPatchEntry{},
	}
	vm.loadList(richLoadOpts{})
	vm.loadDetail(vm.selID, richLoadOpts{})

	rowsMemo := ui.NewMemoFunc(func() []pluginsurface.DiffWorkspaceListRowSpec {
		_ = vm.listRev.Get()
		return mapSlice(vm.items, convertDiffListRow)
	}, func(a, b []pluginsurface.DiffWorkspaceListRowSpec) bool { return len(a) == 0 && len(b) == 0 })
	// 缓存详情快照指针，保证 200 文件连续滚动期间 O(1) 读取且零每帧切片重分配。
	detailMemo := ui.NewMemo(func() *pluginsurface.DiffWorkspaceDetailSpec {
		_ = vm.detRev.Get()
		if vm.detail != nil {
			return convertDiffDetail(vm.detail, vm.files, vm.detLdg, vm.detErr)
		}
		if vm.detLdg || vm.detErr != "" {
			return &pluginsurface.DiffWorkspaceDetailSpec{Loading: vm.detLdg, ErrorText: vm.detErr}
		}
		return nil
	})
	var openSet func()
	if deps.OpenSettings != nil {
		openSet = func() { deps.OpenSettings("") }
	}
	pluginsurface.RenderDiffWorkspace(pluginsurface.DiffWorkspaceViewSpec{
		Key:               "native-diff-ws-" + sanitizeSurfaceSegment(nvCtx.SurfaceID),
		Title:             firstNonEmptyStr(nvCtx.Title, nvCtx.DisplayName, nvCtx.PluginID),
		SearchQuery:       vm.searchSig,
		SearchPlaceholder: locales.PrSearchPlaceholder,
		EmptyTitle:        locales.PrEmptyListTitle,
		SelectHint:        locales.PrSelectHintTitle,
		FilesTitle:        locales.PrSectionDiff,
		Items:             rowsMemo.Get,
		Detail:            detailMemo.Get,
		EmptyHint:         func() string { return firstNonEmptyStr(revRead(vm.listRev, &vm.emptyHint), locales.PrEmptyListSub()) },
		Filters:           func() []string { return revRead(vm.listRev, &vm.filters) },
		ActiveFilter:      func() string { return revRead(vm.listRev, &vm.activeFilter) },
		ListLoading:       func() bool { return revRead(vm.listRev, &vm.listLdg) },
		ListError:         func() string { return revRead(vm.listRev, &vm.listErr) },
		SelectedID:        func() string { return revRead(vm.detRev, &vm.selID) },
		OnSearchChange:    func(_ string) { vm.loadList(richLoadOpts{updateUI: true}) },
		OnRefresh:         func() { vm.loadList(richLoadOpts{refresh: true, updateUI: true}) },
		OnOpenSettings:    openSet,
		OnSelect:          func(id string) { vm.loadDetail(id, richLoadOpts{updateUI: true}) },
		OnAction:          vm.dispatchAction,
		OnToggleFile:      vm.toggleFile,
		RenderFileBody:    vm.bodySlot(r),
		OnFilterChange: func(f string) {
			if vm.activeFilter == f {
				f = ""
			}
			vm.activeFilter = f
			vm.loadList(richLoadOpts{updateUI: true})
		},
	})
}

func (vm *diffSurfaceVM) loadList(opts richLoadOpts) {
	filter, query, hint := vm.activeFilter, vm.searchSig.Peek(), ""
	var filters []string
	vm.loadPages(opts.updateUI, func(p, off int, cur string) ([]pluginapi.DiffWorkspaceItem, bool, string, error) {
		var resp pluginapi.DiffWorkspaceListResponse
		req := pluginapi.DiffWorkspaceListRequest{
			Filter: filter, Query: query, Cursor: cur, Offset: off,
			Limit: pluginapi.MaxViewListLimit, Refresh: opts.refresh && p == 0,
		}
		err := vm.h.rpc(pluginapi.DiffWorkspaceRPCList, req, &resp)
		if err == nil && p == 0 {
			filters, hint = resp.Filters, resp.EmptyHint
		}
		return resp.Items, resp.HasMore, resp.NextCursor, err
	}, func() {
		vm.filters, vm.emptyHint = filters, hint
		if vm.selID != "" && vm.detail == nil {
			vm.loadDetail(vm.selID, richLoadOpts{updateUI: true})
		}
	})
}

func (vm *diffSurfaceVM) loadDetail(itemID string, opts richLoadOpts) {
	if opts.updateUI {
		clear(vm.files)
	}
	req := pluginapi.DiffWorkspaceDetailRequest{ItemID: strings.TrimSpace(itemID), Refresh: opts.refresh}
	vm.loadOne(itemID, pluginapi.DiffWorkspaceRPCDetail, req, richOneOpts{updateUI: opts.updateUI, keepErr: true})
}

func (vm *diffSurfaceVM) fileInfo(fp string) (f pluginapi.DiffWorkspaceFile, ent *diffPatchEntry, ver string, ok bool) {
	if vm.detail == nil {
		return
	}
	if i := slices.IndexFunc(vm.detail.Files, func(x pluginapi.DiffWorkspaceFile) bool { return x.Path == fp }); i >= 0 {
		f, ent, ok = vm.detail.Files[i], vm.files[fp], true
		ver = firstNonEmptyStr(f.Version, f.PatchRef, "v1")
		if ent != nil {
			ver = firstNonEmptyStr(ent.resp.Version, ent.resp.PatchRef, ver)
		}
	}
	return
}

func diffSourceFor(f pluginapi.DiffWorkspaceFile, ent *diffPatchEntry) (diffstream.DiffSource, bool) {
	if ent != nil && ent.loaded {
		if ent.resp.Binary {
			return diffstream.DiffSource{}, false
		}
		return diffstream.DiffSource{FilePath: f.Path, Patch: ent.resp.Patch, OldText: ent.resp.OldText, NewText: ent.resp.NewText}, true
	}
	if f.InlinePatch != "" {
		return diffstream.DiffSource{FilePath: f.Path, Patch: f.InlinePatch}, true
	}
	return diffstream.DiffSource{}, false
}

func (vm *diffSurfaceVM) toggleFile(itemID, fp string) {
	ent := vm.files[fp]
	if ent == nil {
		ent = &diffPatchEntry{}
		vm.files[fp] = ent
	}
	ent.open = !ent.open
	defer bumpRev(vm.detRev)
	f, _, ver, ok := vm.fileInfo(fp)
	ck := itemID + "\x00" + f.Path
	if !ent.open || !ok || f.Binary || ent.resp.Binary || f.TooLarge || vm.cache.Has(ck, ver) {
		return
	}
	if src, ready := diffSourceFor(f, ent); ready {
		vm.cache.GetOrBuild(ck, ver, func() (diffstream.DiffSource, bool) { return src, true })
		return
	}
	if ent.active || !vm.h.hasRT {
		return
	}
	ent.active, ent.err = true, ""
	req := pluginapi.DiffWorkspacePatchRequest{ItemID: itemID, FilePath: f.Path, PatchRef: f.PatchRef, Version: f.Version}
	vm.h.goGen(&vm.detGen, vm.detGen, func() func() {
		var resp pluginapi.DiffWorkspacePatchResponse
		err := vm.h.rpc(pluginapi.DiffWorkspaceRPCPatch, req, &resp)
		return func() {
			ent.active = false
			if err != nil {
				ent.err = err.Error()
			} else if ent.resp, ent.loaded = resp, true; ent.open && !resp.Binary {
				src := diffstream.DiffSource{FilePath: f.Path, Patch: resp.Patch, OldText: resp.OldText, NewText: resp.NewText}
				vm.cache.GetOrBuild(ck, firstNonEmptyStr(resp.Version, resp.PatchRef, ver), func() (diffstream.DiffSource, bool) { return src, true })
			}
			bumpRev(vm.patchRev)
		}
	})
}

func (vm *diffSurfaceVM) bodySlot(r ui.Reader[theme.Palette]) func(string, bool) {
	return func(fp string, open bool) {
		if !open {
			return
		}
		stMemo := ui.NewMemo(func() string {
			_ = vm.patchRev.Get()
			f, ent, ver, ok := vm.fileInfo(fp)
			_, hasData := diffSourceFor(f, ent)
			switch {
			case !ok:
				return ""
			case ent != nil && ent.err != "":
				return "err:" + ent.err
			case f.Binary || (ent != nil && ent.resp.Binary):
				return "bin"
			case f.TooLarge:
				return "big"
			case vm.cache.Has(vm.detail.Item.ID+"\x00"+fp, ver) || hasData:
				return "ok:" + ver
			case ent != nil && ent.active:
				return "load"
			default:
				return "empty"
			}
		})
		ui.Column().Key("ndiff-body-"+sanitizeSurfaceSegment(fp)).Style(
			s.Width(s.Fill),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.CodeBg })),
		).Children(func() {
			ui.DynamicOn(stMemo.Get, func(st string) {
				ver, isOK := strings.CutPrefix(st, "ok:")
				if !isOK {
					if st == "" {
						return
					}
					msg := diffBodyNotices[st]
					col := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
					if errTxt, isErr := strings.CutPrefix(st, "err:"); isErr {
						msg = func() string { return errTxt }
						col = theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
					}
					ui.Text(msg).Style(s.Padding(theme.Space10, theme.Space16), s.FontSize(theme.FontCaption), s.TextColor(col))
					return
				}
				f, ent, _, ok := vm.fileInfo(fp)
				if !ok {
					return
				}
				// LRU 淘汰后滚回可见时经 GetOrBuild 惰性重建，命中缓存时保持 O(1) 零重建。
				ds, _ := vm.cache.GetOrBuild(vm.detail.Item.ID+"\x00"+fp, ver, func() (diffstream.DiffSource, bool) {
					return diffSourceFor(f, ent)
				})
				if ds == nil {
					return
				}
				applyPal := func(cur theme.Palette) {
					if vm.h.deps.EditorTheme != nil {
						ds.Theme = vm.h.deps.EditorTheme(cur, cur.CodeBg)
					}
				}
				ds.Font, ds.LineHeight = editor.Font{Family: "monospace", Size: 12.5}, 1.45
				applyPal(r.Peek())
				mounted := kit.AcquireDiffState(fmt.Sprintf("win-%p-richdiff-%s-%s", vm.h.c, vm.h.nvCtx.SurfaceID, fp), ds)
				first := true
				ui.Watch(r.Get, func(cur, _ theme.Palette) {
					if !first {
						applyPal(cur)
						kit.RefreshDiffState(ds)
						kit.SyncDiffClones(ds)
					}
					first = false
				})
				dvKey := "ndiff-dv-" + sanitizeSurfaceSegment(fp)
				if mounted.FitContent {
					kit.DiffView(mounted).Key(dvKey).Style(s.Width(s.Fill))
					return
				}
				box := ui.Box().Key(dvKey+"-box").Style(s.Width(s.Fill), s.Height(360), s.Overflow(s.Clip))
				kit.GuardNestedEditorScroll(box, mounted.ScrollY)
				box.Children(func() {
					kit.DiffView(mounted).Key(dvKey).Style(s.Width(s.Fill), s.Height(s.Fill))
				})
			})
		})
	}
}

func (vm *diffSurfaceVM) dispatchAction(itemID, actionID, body string) {
	if !vm.h.hasRT || itemID == "" || actionID == "" {
		return
	}
	vm.h.goGen(nil, 0, func() func() {
		var resp pluginapi.DiffWorkspaceActionResponse
		req := pluginapi.DiffWorkspaceActionRequest{ItemID: itemID, ActionID: actionID, Body: body}
		if err := vm.h.rpc(pluginapi.DiffWorkspaceRPCAction, req, &resp); err != nil {
			vm.h.mgr.reportError(vm.h.nvCtx.PluginID, err)
			return nil
		}
		draft := firstNonEmptyStr(resp.DraftText, resp.PromptText)
		vm.h.applyEffects(draft, resp.OpenURL, resp.OpenSessionID, resp.Message, !resp.OK, resp.AttachMediaRefs)
		return func() {
			if resp.Unread != nil {
				if i := slices.IndexFunc(vm.items, func(it pluginapi.DiffWorkspaceItem) bool { return it.ID == itemID }); i >= 0 {
					vm.items[i].Unread = *resp.Unread
					bumpRev(vm.listRev)
				}
				if vm.detail != nil && vm.detail.Item.ID == itemID {
					vm.detail.Item.Unread = *resp.Unread
					bumpRev(vm.detRev)
				}
			}
			if resp.RefreshList {
				vm.loadList(richLoadOpts{refresh: true, updateUI: true})
			}
			if resp.RefreshDetail {
				vm.loadDetail(itemID, richLoadOpts{refresh: true, updateUI: true})
			}
		}
	})
}

func convertDiffListRow(it pluginapi.DiffWorkspaceItem) pluginsurface.DiffWorkspaceListRowSpec {
	return pluginsurface.DiffWorkspaceListRowSpec{
		ID: it.ID, Title: it.Title, Subtitle: it.Subtitle, Repo: it.Repo, Number: it.Number, State: it.State,
		Author: it.Author, Unread: it.Unread, Added: it.Added, Removed: it.Removed,
		Badges: mapSlice(it.Badges, func(b pluginapi.DiffWorkspaceBadge) pluginsurface.DiffWorkspaceBadgeSpec {
			return pluginsurface.DiffWorkspaceBadgeSpec{Text: b.Text, Tone: b.Tone}
		}),
	}
}

func convertDiffDetail(
	d *pluginapi.DiffWorkspaceDetailResponse, files map[string]*diffPatchEntry, loading bool, errTxt string,
) *pluginsurface.DiffWorkspaceDetailSpec {
	return &pluginsurface.DiffWorkspaceDetailSpec{
		Item: convertDiffListRow(d.Item), BranchHead: d.Item.BranchHead, BranchBase: d.Item.BranchBase,
		Body: d.Body, Untrusted: d.Untrusted || d.Item.Untrusted, TotalFiles: d.TotalFiles,
		Loading: loading, ErrorText: errTxt,
		Files: mapSlice(d.Files, func(f pluginapi.DiffWorkspaceFile) pluginsurface.DiffWorkspaceFileRowSpec {
			return pluginsurface.DiffWorkspaceFileRowSpec{
				Path: f.Path, Status: f.Status, Added: f.Added, Removed: f.Removed,
				Open: files[f.Path] != nil && files[f.Path].open,
			}
		}),
		Actions: mapSlice(d.Actions, func(a pluginapi.DiffWorkspaceAction) pluginsurface.DiffWorkspaceActionSpec {
			return pluginsurface.DiffWorkspaceActionSpec{
				ID: a.ID, Label: a.Label, Icon: a.Icon, Tone: a.Tone, Style: a.Style,
				Disabled: a.Disabled, RequiresBody: a.RequiresBody,
			}
		}),
		Checks: mapSlice(d.Checks, func(c pluginapi.DiffWorkspaceCheck) pluginsurface.DiffWorkspaceBadgeSpec {
			st := firstNonEmptyStr(c.Conclusion, c.Status)
			return pluginsurface.DiffWorkspaceBadgeSpec{Text: strings.TrimSuffix(c.Name+" · "+st, " · "), Tone: st}
		}),
		Comments: mapSlice(d.Comments, func(c pluginapi.DiffWorkspaceComment) string {
			return strings.TrimPrefix(c.Author+": "+strings.TrimSpace(c.Body), ": ")
		}),
	}
}
