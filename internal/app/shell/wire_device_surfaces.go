// wire_device_surfaces.go 装配轨道二纯契约内置插件（plume.pull-requests、plume.image 与 plume.ssh）、
// 宿主原生富视图回调（diff_workspace / media_gallery）与跨会话媒体引用授权解析。
package shell

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	_ "golang.org/x/image/webp"

	chatmd "plume/internal/app/chat/markdown"
	deskannotate "plume/internal/app/desktop/annotate"
	deskmedia "plume/internal/app/desktop/media"
	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	opsimage "plume/internal/plugin/builtin/ops/image"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

const clipboardLookupTimeout = 3 * time.Second

// registerDeviceSurfaceContractPlugins 将 plume.pull-requests、plume.image、plume.ssh、plume.preview 与 plume.browser 纯契约内置插件注册进微内核。
// 若 `<DataDir>/image-gallery/index.json` 存在旧索引数据，将其解析为纯 []opsimage.Record 一次性种子迁入插件 KV。
func registerDeviceSurfaceContractPlugins(a *state.App, rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	var errs []error

	prManifest, prRun := vcspr.ContractSpec(pluginapi.Identity{
		ID:      vcspr.PluginID,
		Version: "1.0.0",
	})
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  prManifest,
		RunStream: prRun,
	}); err != nil {
		errs = append(errs, err)
	}

	var dataDir string
	if a != nil {
		dataDir = strings.TrimSpace(a.DataDir)
		if dataDir == "" && a.RT != nil && a.RT.Data != nil {
			dataDir = strings.TrimSpace(a.RT.Data.DataDir)
		}
	}
	imgSeed := loadLegacyImageGallerySeed(dataDir)
	imgManifest, imgRun := opsimage.ContractSpec(
		pluginapi.Identity{
			ID:      opsimage.PluginID,
			Version: "1.0.0",
		},
		imgSeed...,
	)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  imgManifest,
		RunStream: imgRun,
	}); err != nil {
		errs = append(errs, err)
	}
	if err := registerSSHContractPlugin(rt); err != nil {
		errs = append(errs, err)
	}
	if err := registerWebContractPlugins(rt); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

// loadLegacyImageGallerySeed 从旧磁盘索引 `<DataDir>/image-gallery/index.json` 只读提取画廊记录种子。
func loadLegacyImageGallerySeed(dataDir string) []opsimage.Record {
	if strings.TrimSpace(dataDir) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "image-gallery", "index.json"))
	if err != nil {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var wrapped struct {
		Records []opsimage.Record `json:"records"`
	}
	if err := json.Unmarshal(trimmed, &wrapped); err == nil && len(wrapped.Records) > 0 {
		return wrapped.Records
	}
	var direct []opsimage.Record
	if err := json.Unmarshal(trimmed, &direct); err == nil && len(direct) > 0 {
		return direct
	}
	return nil
}

// wireDeviceRichNativeViews 将 diff_workspace 与 media_gallery 通用宿主原生视图回调接入 pluginUIMgr。
func (a *app) wireDeviceRichNativeViews() {
	if a == nil || a.pluginUIMgr == nil {
		return
	}
	pluginui.RegisterRichNativeViews(a.pluginUIMgr, a.deviceRichSurfaceDeps())
}

// deviceRichSurfaceDeps 构造零 PluginID 硬编码的富视图宿主回调集合。
func (a *app) deviceRichSurfaceDeps() pluginui.RichSurfaceDeps {
	return pluginui.RichSurfaceDeps{
		LoadBitmap: func(_, _, mediaRef string) *ui.Bitmap {
			absPath, _, err := (sessionops.PluginMediaStore{DataDir: a.DataDir}).ResolveMediaFile(mediaRef)
			if err != nil {
				return nil
			}
			bmp, _ := deskmedia.MediaBitmapState(&a.App, absPath)
			return bmp
		},
		LoadThumbBitmap: func(_, _, mediaRef string, maxSide int) *ui.Bitmap {
			absPath, _, err := (sessionops.PluginMediaStore{DataDir: a.DataDir}).ResolveMediaFile(mediaRef)
			if err != nil {
				return nil
			}
			bmp, _ := deskmedia.MediaThumbBitmapState(&a.App, absPath, maxSide)
			return bmp
		},
		OpenAnnotate: func(_, _, mediaRef, sessionID string, onSaved func(derivedMediaRef string, rawPNG []byte)) {
			absPath, _, err := (sessionops.PluginMediaStore{DataDir: a.DataDir}).ResolveMediaFile(mediaRef)
			if err != nil {
				return
			}
			sid := cmp.Or(strings.TrimSpace(sessionID), a.ActiveSessionID())
			saveSID := cmp.Or(sid, sessionops.ImageGenMediaSessionID)
			store := sessionops.PluginMediaStore{DataDir: a.DataDir}
			deskannotate.OpenWithCallback(&a.App, &a.desktop.annotate, absPath, sid, func(rawPNG []byte) {
				if len(rawPNG) == 0 || onSaved == nil {
					return
				}
				derivedRef, saveErr := store.Save(context.Background(), saveSID, "image/png", rawPNG)
				if saveErr != nil {
					return
				}
				onSaved(derivedRef, rawPNG)
			})
		},
		CopyImage: func(_, _, mediaRef string) error {
			return a.copyAuthorizedDeviceMediaImage(mediaRef)
		},
		CopyText: func(text string) {
			if a.Host.WriteClipboardText != nil {
				a.Host.WriteClipboardText(text)
			}
		},
		EditorTheme: bind2R(&a.App, chatmd.PlumeEditorTheme),
		OpenSettings: func(section string) {
			sec := state.SettingsSectionID(strings.TrimSpace(section))
			if sec == "" {
				sec = state.SecHosting
			}
			a.OpenSettings(sec)
		},
		NewChatInProject: func(projectID string) {
			sidebarproj.NewChatInProject(&a.App, &a.sidebar.projects, projectID)
		},
	}
}

// copyAuthorizedDeviceMediaImage 在前置跨会话授权与图片扩展名校验通过后，将目标媒体编码为 PNG 写入剪贴板。
// 因为 media_gallery.action 回调运行在受控后台协程，所以此处通过线程安全的 Runtime.CurrentSessionID 取活跃会话，
// 并经 Runtime.CallUI 读取主线程剪贴板写入句柄，避免后台越界碰触 *state.App。
func (a *app) copyAuthorizedDeviceMediaImage(mediaRef string) error {
	if a == nil {
		return errors.New("host app unavailable")
	}
	rt := a.RT
	var callerSID, dataDir string
	if rt != nil {
		callerSID = strings.TrimSpace(rt.CurrentSessionID())
		if rt.Data != nil {
			dataDir = strings.TrimSpace(rt.Data.DataDir)
		}
	}
	if dataDir == "" {
		dataDir = strings.TrimSpace(a.DataDir)
	}
	canonicalRef, err := capext.ValidateClipboardMediaRef(callerSID, mediaRef)
	if err != nil {
		return err
	}
	absPath, _, err := (sessionops.PluginMediaStore{DataDir: dataDir}).ResolveMediaFile(canonicalRef)
	if err != nil {
		return err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return err
	}
	if info.Size() > sessionops.MaxPluginMediaBytes {
		return errors.New("media object exceeds 16 MiB limit")
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return err
	}
	pngBytes, err := encodeClipboardPNGBytes(raw)
	if err != nil {
		return err
	}
	var writeImg func([]byte) error
	if rt != nil && rt.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), clipboardLookupTimeout)
		defer cancel()
		if !rt.CallUI(ctx, func() { writeImg = a.Host.WriteClipboardImage }) {
			return uiDispatchErr(ctx)
		}
	} else {
		writeImg = a.Host.WriteClipboardImage
	}
	if writeImg == nil {
		return errors.New("clipboard image writer unavailable")
	}
	return writeImg(pngBytes)
}

func encodeClipboardPNGBytes(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty image payload")
	}
	if http.DetectContentType(raw) == "image/png" {
		return raw, nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// openDevicePullRequestSlot 复用主壳插件槽位导航打开 plume.pull-requests 差异工作台独立页。
func (a *app) openDevicePullRequestSlot(_ string) {
	a.openPluginSlot(vcspr.PluginID, vcspr.RailPageID)
}

// openHostRailPageIfRegistered 在 HostActionOpenPanel 目标命中已注册插件独立页（且非面板标签）时导航至该独立页。
func (a *app) openHostRailPageIfRegistered(pluginID, target string) bool {
	slot := strings.TrimSpace(target)
	if slot == "" || a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return false
	}
	if _, isBuiltinPanel := hostPanelKindByName[strings.ToLower(slot)]; isBuiltinPanel {
		return false
	}
	extKey := slot
	if pid := strings.TrimSpace(pluginID); pid != "" && !strings.HasPrefix(slot, "ext:") {
		extKey = "ext:" + pid + ":" + slot
	}
	reg := a.RT.Ext.Plugins
	if reg.PanelTabContributorFor(extKey, locales.Messages{}) != nil ||
		reg.PanelTabContributorFor(slot, locales.Messages{}) != nil {
		return false
	}
	if reg.RailPageContributorFor(extKey, locales.Messages{}) != nil {
		shellbuiltin.OpenRailPage(&a.App, extKey)
		return true
	}
	if reg.RailPageContributorFor(slot, locales.Messages{}) != nil {
		shellbuiltin.OpenRailPage(&a.App, slot)
		return true
	}
	return false
}

// resolveAuthorizedAttachMediaPaths 对宿主草稿动作携带的 media:// 引用执行跨会话授权校验并解析本地绝对路径。
// 任一引用越权、非法或超限时整体拒绝并返回 nil，严禁未授权跨会话媒体附加到输入框。
func resolveAuthorizedAttachMediaPaths(dataDir, sessionID string, rawRefs []any) []string {
	if len(rawRefs) == 0 {
		return nil
	}
	refs := make([]string, 0, len(rawRefs))
	for _, item := range rawRefs {
		ref, ok := item.(string)
		if !ok {
			continue
		}
		if trimmed := strings.TrimSpace(ref); trimmed != "" {
			refs = append(refs, trimmed)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	validated, err := capext.ValidateAttachMediaRefs(strings.TrimSpace(sessionID), refs, 0)
	if err != nil {
		return nil
	}
	store := sessionops.PluginMediaStore{DataDir: strings.TrimSpace(dataDir)}
	paths := make([]string, 0, len(validated))
	for _, ref := range validated {
		absPath, _, resolveErr := store.ResolveMediaFile(ref)
		if resolveErr == nil && absPath != "" {
			paths = append(paths, absPath)
		}
	}
	return paths
}

// attachDeviceWebRuntime 挂载桌面 WebView 宿主的会话删除清理、回合结束通知与后台搜索渲染器同步，返回幂等反注册闭包。
func (a *app) attachDeviceWebRuntime(store *session.Store) func() {
	if a == nil {
		return func() {}
	}
	rt := a.RT
	unsubWebStore := func() {}
	unregWebClose := func() {}
	if store != nil {
		unsubWebStore = store.OnDeleted(func(sessionID string) {
			a.cancelWebInspectPoller(sessionID)
			if svc := a.webHost.Load(); svc != nil {
				svc.OnSessionDeleted(sessionID)
			}
		})
		if rt != nil {
			unregWebClose = rt.OnClose(unsubWebStore)
		}
	}
	unsubWebTurn := func() {}
	if rt != nil && rt.Ext != nil && rt.Ext.Plugins != nil {
		unsubWebTurn = rt.Ext.Plugins.Subscribe(func(ev stateplugins.SessionEvent) {
			if ev.Kind == stateplugins.EventTurnFinished {
				if svc := a.webHost.Load(); svc != nil {
					svc.BrowserManager().OnTurnFinished(ev.SessionID)
				}
			}
		})
	}
	a.syncBrowserSearchRunner()
	return func() {
		unsubWebTurn()
		unregWebClose()
		unsubWebStore()
	}
}
