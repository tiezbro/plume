// desktop_ops.go 实现 v2.2 全局快捷键、原生屏幕采集/贴图、剪贴板写入与受控目录导出能力处理器。
package capext

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

// ShortcutStatus 描述宿主侧单条全局快捷键的注册与冲突状态。
type ShortcutStatus struct {
	Registered  bool   `json:"registered"`
	Conflict    bool   `json:"conflict,omitempty"`
	Invalid     bool   `json:"invalid,omitempty"`
	Suspended   bool   `json:"suspended,omitempty"`
	Accelerator string `json:"accelerator,omitempty"`
	Message     string `json:"message,omitempty"`
}

// ScreenPermission 描述宿主录屏系统权限检测结果。
type ScreenPermission struct {
	Granted   bool   `json:"granted"`
	Platform  string `json:"platform,omitempty"`
	GuideText string `json:"guideText,omitempty"`
}

// ScreenRect 描述屏幕逻辑坐标矩形。
type ScreenRect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// CaptureInteractiveRequest 描述原生交互式截屏会话选项。
type CaptureInteractiveRequest struct {
	ShowLoupe     *bool `json:"showLoupe,omitempty"`
	AllowAnnotate *bool `json:"allowAnnotate,omitempty"`
	AllowPin      *bool `json:"allowPin,omitempty"`
	AllowSave     *bool `json:"allowSave,omitempty"`
}

// CaptureInteractiveResult 描述原生交互式截屏会话结果。
type CaptureInteractiveResult struct {
	Action       string      `json:"action"`
	MediaRef     string      `json:"mediaRef,omitempty"`
	Width        int         `json:"width,omitempty"`
	Height       int         `json:"height,omitempty"`
	Bounds       *ScreenRect `json:"bounds,omitempty"`
	ColorHex     string      `json:"colorHex,omitempty"`
	GestureToken string      `json:"gestureToken,omitempty"`
}

// OverlayToastRequest 描述桌面居中穿透确认浮卡请求。
type OverlayToastRequest struct {
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	Icon       string `json:"icon,omitempty"`
	DurationMs int    `json:"durationMs,omitempty"`
}

// ScreenPinOpenRequest 描述在桌面指定逻辑位置打开无边框置顶贴图窗口的请求。
type ScreenPinOpenRequest struct {
	MediaRef string `json:"mediaRef"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Title    string `json:"title,omitempty"`
}

// ExportFileResult 描述受控目录导出结果。
type ExportFileResult struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// DesktopOps 抽象 v2.2 桌面快捷键、原生屏幕采集/贴图、剪贴板写入与受控目录导出能力。
type DesktopOps interface {
	RegisterShortcut(ctx context.Context, pluginID, id, accelerator string, instanceGen uint64) (ShortcutStatus, error)
	UnregisterShortcut(ctx context.Context, pluginID, id string, instanceGen uint64) error
	ReleaseShortcut(pluginID, id string, instanceGen uint64)
	ShortcutStatus(ctx context.Context, pluginID, id string) (ShortcutStatus, error)

	ScreenPermissionCheck(ctx context.Context) (ScreenPermission, error)
	ScreenPermissionGuide(ctx context.Context) (ScreenPermission, error)
	CaptureInteractive(ctx context.Context, pluginID string, req CaptureInteractiveRequest) (CaptureInteractiveResult, error)
	ShowOverlayToast(ctx context.Context, req OverlayToastRequest) error

	OpenPin(ctx context.Context, pluginID string, req ScreenPinOpenRequest) (string, error)
	ClosePin(ctx context.Context, pluginID, pinID string) error
	CloseAllPins(ctx context.Context, pluginID string) error

	WriteClipboardText(ctx context.Context, text string) error
	WriteClipboardImage(ctx context.Context, mediaRef string) error

	ExportMediaFile(ctx context.Context, pluginID, mediaRef, dir, filename string) (ExportFileResult, error)
	ExportFileBytes(ctx context.Context, pluginID, dir, filename string, data []byte) (ExportFileResult, error)
}

func registerDesktopHandlers(r *capimpl.Router, deps Deps) {
	ops := deps.DesktopOps
	regCleanup := deps.RegisterInstanceCleanup
	registerAudited(r, deps, pluginapi.CapGlobalShortcut, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		return handleGlobalShortcut(ctx, ops, regCleanup, req)
	})
	registerAudited(r, deps, pluginapi.CapScreenCapture, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		return handleScreenCapture(ctx, ops, req)
	})
	registerAudited(r, deps, pluginapi.CapScreenPin, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		return handleScreenPin(ctx, ops, regCleanup, req)
	})
	registerAudited(r, deps, pluginapi.CapClipboardWrite, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		return handleClipboardWrite(ctx, ops, req)
	})
	registerAudited(r, deps, pluginapi.CapFilesExport, func(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
		return handleFilesExport(ctx, ops, req)
	})
}

func handleGlobalShortcut(
	ctx context.Context,
	ops DesktopOps,
	regCleanup func(pluginID string, instanceGen uint64, key string, cleanup func()) bool,
	req capgate.Request,
) (json.RawMessage, error) {
	if ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "global.shortcut host service unavailable")
	}
	pid := strings.TrimSpace(req.Caller.PluginID)
	gen := req.Caller.InstanceGen
	switch strings.TrimSpace(req.Action) {
	case "register":
		var in struct {
			ID          string `json:"id"`
			Accelerator string `json:"accelerator"`
		}
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		id := strings.TrimSpace(in.ID)
		if !IsSafeID(id) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "global.shortcut register requires valid id")
		}
		cleanupKey := "screenhost.shortcut:" + id
		var cleanup func()
		if gen > 0 && regCleanup != nil {
			cleanup = func() {
				// 因为租约撤销可能在 UI 主线程停用插件时同步触发，所以必须走非阻塞且按代际精确校验的 ReleaseShortcut。
				ops.ReleaseShortcut(pid, id, gen)
			}
			// 因为已撤销实例不得再触及主线程快捷键表，所以先预登记租约清理闭包作为准入守卫。
			if !regCleanup(pid, gen, cleanupKey, cleanup) {
				return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance stopped")
			}
		}
		res, err := ops.RegisterShortcut(ctx, pid, id, strings.TrimSpace(in.Accelerator), gen)
		if err != nil {
			return nil, MapErr(ctx, err)
		}
		if gen > 0 && regCleanup != nil {
			// 注册完成后复检租约（活跃态按 key 原地更新幂等，撤销态返回 false）：
			// 若注册在途期间实例恰被撤销，立即补投非阻塞 ReleaseShortcut 回滚，防止已停用代际遗留热键。
			if !regCleanup(pid, gen, cleanupKey, cleanup) {
				ops.ReleaseShortcut(pid, id, gen)
				return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance stopped")
			}
		}
		return marshalResult(ctx, res, `{}`, nil)
	case "unregister":
		var in struct {
			ID string `json:"id"`
		}
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		id := strings.TrimSpace(in.ID)
		if !IsSafeID(id) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "global.shortcut unregister requires valid id")
		}
		if err := ops.UnregisterShortcut(ctx, pid, id, gen); err != nil {
			return nil, MapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	case "status":
		var in struct {
			ID string `json:"id"`
		}
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		if !IsSafeID(strings.TrimSpace(in.ID)) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "global.shortcut status requires valid id")
		}
		res, err := ops.ShortcutStatus(ctx, pid, strings.TrimSpace(in.ID))
		return marshalResult(ctx, res, `{}`, err)
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported global.shortcut action")
	}
}

func handleScreenCapture(ctx context.Context, ops DesktopOps, req capgate.Request) (json.RawMessage, error) {
	if ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "screen.capture host service unavailable")
	}
	pid := strings.TrimSpace(req.Caller.PluginID)
	switch strings.TrimSpace(req.Action) {
	case "permission_check":
		res, err := ops.ScreenPermissionCheck(ctx)
		return marshalResult(ctx, res, `{}`, err)
	case "permission_guide":
		res, err := ops.ScreenPermissionGuide(ctx)
		return marshalResult(ctx, res, `{}`, err)
	case "interactive":
		var in CaptureInteractiveRequest
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		res, err := ops.CaptureInteractive(ctx, pid, in)
		return marshalResult(ctx, res, `{}`, err)
	case "toast":
		var in OverlayToastRequest
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		in.Title = strings.TrimSpace(in.Title)
		if in.Title == "" {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "screen.capture toast requires non-empty title")
		}
		if err := ops.ShowOverlayToast(ctx, in); err != nil {
			return nil, MapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported screen.capture action")
	}
}

func handleScreenPin(
	ctx context.Context,
	ops DesktopOps,
	regCleanup func(pluginID string, instanceGen uint64, key string, cleanup func()) bool,
	req capgate.Request,
) (json.RawMessage, error) {
	if ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "screen.pin host service unavailable")
	}
	pid := strings.TrimSpace(req.Caller.PluginID)
	switch strings.TrimSpace(req.Action) {
	case "open":
		var in ScreenPinOpenRequest
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		in.MediaRef = strings.TrimSpace(in.MediaRef)
		if !strings.HasPrefix(in.MediaRef, "media://") {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "screen.pin open requires media:// mediaRef")
		}
		pinID, err := ops.OpenPin(ctx, pid, in)
		if err != nil {
			return nil, MapErr(ctx, err)
		}
		if gen := req.Caller.InstanceGen; gen > 0 && regCleanup != nil {
			closedPinID := pinID
			if !regCleanup(pid, gen, "screenhost.pin:"+closedPinID, func() {
				// 租约撤销时关闭该实例代际打开的贴图窗；若用户已提前手动关闭则按幂等忽略。
				_ = ops.ClosePin(context.Background(), pid, closedPinID)
			}) {
				// 目标实例租约已撤销，立即回收刚创建的贴图窗防止窗口泄漏。
				_ = ops.ClosePin(context.Background(), pid, closedPinID)
				return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance stopped")
			}
		}
		return MarshalJSON(map[string]string{"pinId": pinID})
	case "close":
		var in struct {
			PinID string `json:"pinId"`
		}
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		if !IsSafeID(strings.TrimSpace(in.PinID)) {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "screen.pin close requires valid pinId")
		}
		if err := ops.ClosePin(ctx, pid, strings.TrimSpace(in.PinID)); err != nil {
			return nil, MapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	case "close_all":
		if err := ops.CloseAllPins(ctx, pid); err != nil {
			return nil, MapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported screen.pin action")
	}
}

func handleClipboardWrite(ctx context.Context, ops DesktopOps, req capgate.Request) (json.RawMessage, error) {
	if ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "clipboard.write host service unavailable")
	}
	switch strings.TrimSpace(req.Action) {
	case "text":
		var in struct {
			Text string `json:"text"`
		}
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		if err := ops.WriteClipboardText(ctx, in.Text); err != nil {
			return nil, MapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	case "image":
		var in struct {
			MediaRef string `json:"mediaRef"`
		}
		if err := DecodePayload(req.Payload, &in); err != nil {
			return nil, err
		}
		ref := strings.TrimSpace(in.MediaRef)
		if !strings.HasPrefix(ref, "media://") {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "clipboard.write image requires media:// mediaRef")
		}
		if err := ops.WriteClipboardImage(ctx, ref); err != nil {
			return nil, MapErr(ctx, err)
		}
		return json.RawMessage(`{"ok":true}`), nil
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported clipboard.write action")
	}
}

func handleFilesExport(ctx context.Context, ops DesktopOps, req capgate.Request) (json.RawMessage, error) {
	if ops == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "files.export host service unavailable")
	}
	if strings.TrimSpace(req.Action) != "save" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported files.export action")
	}
	var in struct {
		MediaRef      string `json:"mediaRef"`
		ContentBase64 string `json:"contentBase64"`
		Dir           string `json:"dir"`
		Filename      string `json:"filename"`
	}
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(in.MediaRef)
	rawB64 := strings.TrimSpace(in.ContentBase64)
	if (ref == "") == (rawB64 == "") {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "files.export save requires exactly one of mediaRef or contentBase64")
	}
	pid := strings.TrimSpace(req.Caller.PluginID)
	dir := strings.TrimSpace(in.Dir)
	filename := strings.TrimSpace(in.Filename)
	if ref != "" {
		if !strings.HasPrefix(ref, "media://") {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "files.export save requires media:// mediaRef")
		}
		res, err := ops.ExportMediaFile(ctx, pid, ref, dir, filename)
		return marshalResult(ctx, res, `{}`, err)
	}
	if filename == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "files.export save with contentBase64 requires filename")
	}
	data, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil || len(data) == 0 {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "files.export save requires valid non-empty contentBase64")
	}
	res, err := ops.ExportFileBytes(ctx, pid, dir, filename, data)
	return marshalResult(ctx, res, `{}`, err)
}
