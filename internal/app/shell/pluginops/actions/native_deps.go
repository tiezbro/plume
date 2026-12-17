// native_deps.go 构造并导出 PR（V15/V15b/V16）、图像（V17/V18）与用量设置（V25）原生视图所需的受控 Deps 工厂。
package actions

import (
	"cmp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/shell/turnhost/sessionops"
	viewsimage "plume/internal/app/state/extensions/views/ops/image"
	viewsusage "plume/internal/app/state/extensions/views/ops/usage"
	viewspr "plume/internal/app/state/extensions/views/vcs/pullrequests"
	"plume/internal/app/state/kit"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

// PullRequestsDeps 构造 plume.pull-requests 主舞台视图（V15）所需的受控回调集合（须在 UI 渲染期调用）。
func (h *Host) PullRequestsDeps(v pluginsurface.View) viewspr.Deps {
	return viewspr.Deps{
		NewDiffCache: func() *diffstream.DiffStateCache {
			return diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
		},
		EditorTheme: func(p theme.Palette) *editor.Theme {
			if h != nil && h.deps.EditorTheme != nil {
				return h.deps.EditorTheme(p)
			}
			return nil
		},
		ApplyResult: func(resp pluginapi.DiffWorkspaceActionResponse) error {
			return h.ApplyPullRequestsActionResult(v, resp)
		},
		WindowFocused: func() bool {
			if h == nil || h.deps.App == nil {
				return false
			}
			_ = h.deps.App.Signals.Watch(kit.DomainPlugins)
			return h.deps.App.Host.IsWindowFocused != nil && h.deps.App.Host.IsWindowFocused()
		},
		HandoffToAgent: h.HandoffPRToAgent,
	}
}

// PullRequestsSidebarDeps 构造 plume.pull-requests 自定义侧栏（V15b）所需的窄回调集合（须在 UI 渲染期调用）。
func (h *Host) PullRequestsSidebarDeps() viewspr.SidebarDeps {
	return viewspr.SidebarDeps{
		CloseDrawer: func() {
			if h != nil && h.deps.App != nil && h.deps.App.SidebarOpen {
				h.deps.App.SidebarOpen = false
				h.deps.App.Signals.Notify(kit.DomainSidebar, kit.DomainLayout)
			}
		},
	}
}

// PullRequestsAccountsDeps 构造 plume.pull-requests 账号设置页（V16）的企业实例域名临时放行回调。
func (h *Host) PullRequestsAccountsDeps() viewspr.AccountsDeps {
	return viewspr.AccountsDeps{
		AuthorizeVerifyHost: func(baseURL string) func() {
			if rt := h.pluginRT(); rt != nil && rt.CapRouter() != nil {
				rel, _ := rt.CapRouter().AuthorizeNetFetchDomain(vcspr.PluginID, baseURL)
				if rel != nil {
					return rel
				}
			}
			return func() {}
		},
	}
}

// ImageDeps 构造 plume.image 画廊页（V17，isGallery=true）与生图工具卡（V18，isGallery=false）所需的受控回调集合。
// 须在 UI 渲染期调用。
func (h *Host) ImageDeps(v pluginsurface.View, isGallery bool) viewsimage.Deps {
	c := currentUIContext()
	store := sessionops.PluginMediaStore{DataDir: h.resolveDataDirOnUI()}
	resolveMedia := func(ref string) string {
		if absPath, _, err := store.ResolveMediaFile(ref); err == nil {
			return absPath
		}
		return ""
	}
	return viewsimage.Deps{
		Bitmap: func(mediaRef string, maxSide int) (*ui.Bitmap, bool) {
			if h == nil || h.deps.App == nil {
				return nil, false
			}
			absPath := resolveMedia(mediaRef)
			if absPath == "" {
				return nil, false
			}
			if maxSide > 0 {
				return deskmedia.MediaThumbBitmapState(h.deps.App, absPath, maxSide)
			}
			return deskmedia.MediaBitmapState(h.deps.App, absPath)
		},
		Annotate: func(mediaRef string, saved func(string)) {
			if h == nil || h.deps.OpenAnnotate == nil {
				return
			}
			absPath := resolveMedia(mediaRef)
			if absPath == "" {
				return
			}
			sid := cmp.Or(strings.TrimSpace(v.SessionID), h.activeSessionIDOnUI())
			saveSID := cmp.Or(sid, sessionops.ImageGenMediaSessionID)
			workCtx := h.workCtx()
			h.deps.OpenAnnotate(absPath, sid, func(rawPNG []byte) {
				if len(rawPNG) == 0 || saved == nil || h.closed.Load() || workCtx.Err() != nil {
					return
				}
				if derivedRef, err := store.Save(workCtx, saveSID, "image/png", rawPNG); err == nil {
					saved(derivedRef)
				}
			})
		},
		ApplyResult: func(resp pluginapi.MediaGalleryActionResponse) (viewsimage.ActionOutcome, error) {
			return h.ApplyImageNativeActionOutcome(v, isGallery, resp)
		},
		SetLightboxOwned: newImageLightboxOwnerSync(c, resolveMedia),
		LocateInSession: func(sessionID, callID, mediaRef string) {
			h.DispatchImageCardLocate(c, sessionID, callID, mediaRef)
		},
		SaveMedia: func(mediaRef string) error {
			return h.SaveAuthorizedDeviceMediaImage(v, mediaRef)
		},
		RevealMedia: func(mediaRef string) error {
			return h.RevealAuthorizedDeviceMediaImage(v, mediaRef)
		},
	}
}

// UsageDeps 构造 plume.usage 使用统计设置页（V25）所需的导出目录选择回调集合。
func (h *Host) UsageDeps() viewsusage.Deps {
	return viewsusage.Deps{
		PickExportDir: h.PickUsageExportDir,
	}
}
