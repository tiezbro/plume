// views_device_web.go 定义 web.preview 受控能力枚举与动作名、web_surface
// 通用 ui.rpc 方法、预览与表面脱敏 DTO 及快照 ID、状态 JSON、调参 12×12×12 与 URL/文本边界校验。
package pluginapi

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// CapWebPreview 与预览/web_surface 常量定义能力位、预览动作名、通用 RPC 方法及核心安全上限。
const (
	CapWebPreview                 Capability = "web.preview"
	WebPreviewActionCreate                   = "create"
	WebPreviewActionGet                      = "get"
	WebPreviewActionList                     = "list"
	WebPreviewActionSetTweaks                = "set_tweaks"
	WebPreviewActionCapture                  = "capture"
	WebPreviewActionDrainDirty               = "drain_dirty"
	WebPreviewActionControl                  = "control"
	WebPreviewActionDeleteSession            = "delete_session"
	WebSurfaceRPCState                       = "web_surface.state"
	WebSurfaceRPCAction                      = "web_surface.action"
	WebSurfaceRPCSyncMount                   = "web_surface.sync_mount"
	WebSurfaceRPCTweaks                      = "web_surface.tweaks"
	WebSurfaceRPCNavigate                    = "web_surface.navigate"
	MaxWebPreviewSnapshotIDLen               = 64
	MaxWebPreviewStateBytes                  = 16 * 1024
	MaxWebPreviewTweakLimit                  = 12
	MaxWebPreviewHTMLBytes                   = 192 * 1024
	MaxWebPreviewVirtualFiles                = 64
)

type (
	// PreviewTweakOption 描述下拉调参控件的单个可选项。
	PreviewTweakOption struct {
		Label string `json:"label"`
		Value string `json:"value"`
	}
	// PreviewTweakControl 描述单个交互网页可调参数控件定义与当前值。
	PreviewTweakControl struct {
		Key     string               `json:"key"`
		Label   string               `json:"label,omitempty"`
		Type    string               `json:"type"`
		Value   any                  `json:"value,omitempty"`
		Min     float64              `json:"min,omitempty"`
		Max     float64              `json:"max,omitempty"`
		Step    float64              `json:"step,omitempty"`
		Options []PreviewTweakOption `json:"options,omitempty"`
	}
	// PreviewTweakGroup 描述交互网页调参面板中的单个参数分组。
	PreviewTweakGroup struct {
		ID       string                `json:"id,omitempty"`
		Title    string                `json:"title,omitempty"`
		Controls []PreviewTweakControl `json:"controls"`
	}
	// PreviewTweakSchema 描述交互网页完整调参面板定义（严格满足 12×12×12 上限）。
	PreviewTweakSchema struct {
		Groups []PreviewTweakGroup `json:"groups"`
	}
	// PreviewStateChangeView 描述单条待注入模型的交互网页状态变更摘要。
	PreviewStateChangeView struct {
		SnapshotID string          `json:"snapshotId"`
		Title      string          `json:"title,omitempty"`
		State      json.RawMessage `json:"state,omitempty"`
		Version    int64           `json:"version,omitempty"`
	}
	// PreviewArtifactView 描述交互网页快照的脱敏制品视图（不含原生 WebView 句柄或私有路径）。
	PreviewArtifactView struct {
		SnapshotID      string              `json:"snapshotId"`
		SessionID       string              `json:"sessionId,omitempty"`
		Title           string              `json:"title"`
		SourceKind      string              `json:"sourceKind,omitempty"`
		Height          int                 `json:"height,omitempty"`
		Checked         bool                `json:"checked,omitempty"`
		CheckedOK       bool                `json:"checkedOk,omitempty"`
		Published       bool                `json:"published,omitempty"`
		LastCheckErrors []string            `json:"lastCheckErrors,omitempty"`
		State           json.RawMessage     `json:"state,omitempty"`
		Tweak           *PreviewTweakSchema `json:"tweak,omitempty"`
		StateVersion    int64               `json:"stateVersion,omitempty"`
		DirtyForModel   bool                `json:"dirtyForModel,omitempty"`
		TweakDirty      bool                `json:"tweakDirty,omitempty"`
		ReadOnly        bool                `json:"readOnly,omitempty"`
		PosterMediaRef  string              `json:"posterMediaRef,omitempty"`
		InPanel         bool                `json:"inPanel,omitempty"`
		UpdatedAtUnix   int64               `json:"updatedAtUnix,omitempty"`
	}
	// WebPreviewCreateRequest 描述创建、离屏预检或凭 ID 发布交互网页快照的请求载荷。
	WebPreviewCreateRequest struct {
		SnapshotID string            `json:"snapshotId,omitempty"`
		SessionID  string            `json:"sessionId,omitempty"`
		Title      string            `json:"title,omitempty"`
		HTML       string            `json:"html,omitempty"`
		Files      map[string]string `json:"files,omitempty"`
		Path       string            `json:"path,omitempty"`
		Height     int               `json:"height,omitempty"`
		Check      bool              `json:"check,omitempty"`
		State      json.RawMessage   `json:"state,omitempty"`
	}
	// WebPreviewCreateResponse 描述交互网页创建、预检诊断与发布回执的脱敏响应载荷。
	WebPreviewCreateResponse struct {
		Artifact      PreviewArtifactView `json:"artifact"`
		OK            bool                `json:"ok"`
		Exceptions    []string            `json:"exceptions,omitempty"`
		ConsoleErrors []string            `json:"consoleErrors,omitempty"`
		ScreenshotRef string              `json:"screenshotRef,omitempty"`
		Width         int                 `json:"width,omitempty"`
	}
	// WebPreviewGetRequest 描述按快照 ID 获取单个交互网页脱敏制品视图的请求载荷。
	WebPreviewGetRequest struct {
		SnapshotID string `json:"snapshotId"`
	}
	// WebPreviewListRequest 描述分页列举交互网页快照列表的请求载荷。
	WebPreviewListRequest struct {
		SessionID string `json:"sessionId,omitempty"`
		Offset    int    `json:"offset,omitempty"`
		Limit     int    `json:"limit,omitempty"`
	}
	// WebPreviewListResponse 描述交互网页快照分页检索响应载荷。
	WebPreviewListResponse struct {
		Items    []PreviewArtifactView `json:"items"`
		Total    int                   `json:"total"`
		Offset   int                   `json:"offset"`
		Limit    int                   `json:"limit"`
		HasMore  bool                  `json:"hasMore"`
		ReadOnly bool                  `json:"readOnly,omitempty"`
	}
	// WebPreviewSetTweaksRequest 描述更新交互网页调参定义、实时参数值或持久化状态的请求载荷。
	WebPreviewSetTweaksRequest struct {
		SnapshotID string              `json:"snapshotId"`
		Schema     *PreviewTweakSchema `json:"schema,omitempty"`
		Values     map[string]any      `json:"values,omitempty"`
		State      json.RawMessage     `json:"state,omitempty"`
		Reset      bool                `json:"reset,omitempty"`
		MarkDirty  bool                `json:"markDirty,omitempty"`
		SendText   string              `json:"sendText,omitempty"`
	}
	// WebPreviewCaptureRequest 描述对指定交互网页执行海报或整页拼接截图的请求载荷。
	WebPreviewCaptureRequest struct {
		SnapshotID string `json:"snapshotId"`
		FullPage   bool   `json:"fullPage,omitempty"`
		Width      int    `json:"width,omitempty"`
		Height     int    `json:"height,omitempty"`
	}
	// WebPreviewCaptureResponse 描述交互网页截图落盘后的媒体引用与尺寸响应载荷。
	WebPreviewCaptureResponse struct {
		SnapshotID string `json:"snapshotId"`
		MediaRef   string `json:"mediaRef"`
		MIME       string `json:"mime,omitempty"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		Bytes      int64  `json:"bytes,omitempty"`
	}
	// WebPreviewDrainDirtyRequest 描述原子取出指定会话待注入模型状态变更的请求载荷。
	WebPreviewDrainDirtyRequest struct {
		SessionID string `json:"sessionId"`
	}
	// WebPreviewDrainDirtyResponse 描述指定会话已取出的状态变更列表响应载荷。
	WebPreviewDrainDirtyResponse struct {
		SessionID string                   `json:"sessionId"`
		Changes   []PreviewStateChangeView `json:"changes"`
	}
	// WebPreviewControlRequest 描述交互网页激活、移入/移出面板、重载与关闭控制请求载荷。
	WebPreviewControlRequest struct {
		SnapshotID string `json:"snapshotId"`
		SurfaceID  string `json:"surfaceId,omitempty"`
		MountSeq   uint64 `json:"mountSeq,omitempty"`
		Op         string `json:"op"`
		Width      int    `json:"width,omitempty"`
		Height     int    `json:"height,omitempty"`
	}
	// WebPreviewDeleteSessionRequest 描述级联清理指定会话全部交互网页快照的请求载荷。
	WebPreviewDeleteSessionRequest struct {
		SessionID string `json:"sessionId"`
	}
	// WebSurfaceApprovalView 描述 web_surface 通用视图中待确认审批或验证墙条目的脱敏视图。
	WebSurfaceApprovalView struct {
		ApprovalID  string `json:"approvalId"`
		Kind        string `json:"kind"`
		Title       string `json:"title"`
		Summary     string `json:"summary,omitempty"`
		Origin      string `json:"origin,omitempty"`
		AllowAlways bool   `json:"allowAlways,omitempty"`
		CreatedAt   int64  `json:"createdAt,omitempty"`
	}
	// WebSurfaceStateRequest 描述 web_surface.state 通用脱敏视图状态拉取请求载荷。
	WebSurfaceStateRequest struct {
		ResourceID string `json:"resourceId,omitempty"`
		MountSeq   uint64 `json:"mountSeq,omitempty"`
		Offset     int    `json:"offset,omitempty"`
		Limit      int    `json:"limit,omitempty"`
	}
	// WebSurfaceStateResponse 描述 web_surface.state 返回的预览制品、标签、审批与运行状态汇总。
	WebSurfaceStateResponse struct {
		Mode          string                     `json:"mode"`
		MountSeq      uint64                     `json:"mountSeq,omitempty"`
		ActiveID      string                     `json:"activeId,omitempty"`
		Artifacts     []PreviewArtifactView      `json:"artifacts"`
		Tabs          []BrowserTabView           `json:"tabs"`
		Approvals     []WebSurfaceApprovalView   `json:"approvals"`
		AgentLock     *BrowserAgentLockView      `json:"agentLock,omitempty"`
		Inspect       *BrowserInspectCaptureView `json:"inspect,omitempty"`
		Settings      *BrowserSettingsView       `json:"settings,omitempty"`
		Wall          *BrowserWallInfo           `json:"wall,omitempty"`
		InspectActive bool                       `json:"inspectActive,omitempty"`
		TweakOpen     bool                       `json:"tweakOpen,omitempty"`
		TweakDirty    bool                       `json:"tweakDirty,omitempty"`
		ReadOnly      bool                       `json:"readOnly,omitempty"`
		Blurred       bool                       `json:"blurred,omitempty"`
		Notice        string                     `json:"notice,omitempty"`
	}
	// WebSurfaceActionRequest 描述 web_surface.action 通用受控视图动作请求载荷。
	WebSurfaceActionRequest struct {
		ActionID     string            `json:"actionId"`
		ResourceID   string            `json:"resourceId,omitempty"`
		MountSeq     uint64            `json:"mountSeq,omitempty"`
		Text         string            `json:"text,omitempty"`
		GestureToken string            `json:"gestureToken,omitempty"`
		Params       map[string]string `json:"params,omitempty"`
	}
	// WebSurfaceActionResponse 描述 web_surface.* 写动作与导航变更的标准确认响应载荷。
	WebSurfaceActionResponse struct {
		OK              bool     `json:"ok"`
		Message         string   `json:"message,omitempty"`
		Refresh         bool     `json:"refresh,omitempty"`
		ActiveID        string   `json:"activeId,omitempty"`
		OpenURL         string   `json:"openUrl,omitempty"`
		OpenSessionID   string   `json:"openSessionId,omitempty"`
		DraftText       string   `json:"draftText,omitempty"`
		AppendDraft     bool     `json:"appendDraft,omitempty"`
		AttachMediaRefs []string `json:"attachMediaRefs,omitempty"`
	}
	// WebSurfaceSyncMountRequest 描述 web_surface.sync_mount 挂载、移窗与可见性同步请求载荷。
	WebSurfaceSyncMountRequest struct {
		ResourceID string `json:"resourceId,omitempty"`
		MountSeq   uint64 `json:"mountSeq"`
		WindowID   string `json:"windowId,omitempty"`
		Popout     bool   `json:"popout,omitempty"`
		IsPanel    bool   `json:"isPanel,omitempty"`
		Visible    bool   `json:"visible,omitempty"`
		Focused    bool   `json:"focused,omitempty"`
		Width      int    `json:"width,omitempty"`
		Height     int    `json:"height,omitempty"`
	}
	// WebSurfaceSyncMountResponse 描述 web_surface.sync_mount 确认与最新 MountSeq 响应载荷。
	WebSurfaceSyncMountResponse struct {
		OK           bool   `json:"ok"`
		MountSeq     uint64 `json:"mountSeq"`
		ResourceID   string `json:"resourceId,omitempty"`
		ReloadNeeded bool   `json:"reloadNeeded,omitempty"`
		Message      string `json:"message,omitempty"`
	}
	// WebSurfaceTweaksRequest 描述 web_surface.tweaks 实时参数调节、重置与发送修改请求载荷。
	WebSurfaceTweaksRequest struct {
		ResourceID string         `json:"resourceId"`
		MountSeq   uint64         `json:"mountSeq,omitempty"`
		Values     map[string]any `json:"values,omitempty"`
		Reset      bool           `json:"reset,omitempty"`
		Send       bool           `json:"send,omitempty"`
	}
	// WebSurfaceNavigateRequest 描述 web_surface.navigate 地址栏导航、搜索与标签切换请求载荷。
	WebSurfaceNavigateRequest struct {
		ResourceID string `json:"resourceId,omitempty"`
		MountSeq   uint64 `json:"mountSeq,omitempty"`
		Op         string `json:"op"`
		URL        string `json:"url,omitempty"`
		Query      string `json:"query,omitempty"`
		NewTab     bool   `json:"newTab,omitempty"`
	}
)

// IsValidWebPreviewSnapshotID 校验交互网页快照 ID 仅由小写字母、数字和连字符构成（^[a-z0-9-]+$，长度 1..64）。
func IsValidWebPreviewSnapshotID(id string) bool {
	if len(id) == 0 || len(id) > MaxWebPreviewSnapshotIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func isWebOptSnap(id string) bool { return id == "" || IsValidWebPreviewSnapshotID(id) }
func isWebDims(w, h int) bool     { return w >= 0 && w <= 16384 && h >= 0 && h <= 32767 }
func isWebFinite(f float64) bool  { return !math.IsNaN(f) && !math.IsInf(f, 0) }
func isWebZoom(z, lo, hi float64) bool {
	return z == 0 || (isWebFinite(z) && z >= lo && z <= hi)
}

func isWebLocalHTML(p string) bool {
	low := strings.ToLower(p)
	return isSafeSSHPath(p, 4096, true) && (strings.HasSuffix(low, ".html") || strings.HasSuffix(low, ".htm"))
}

func isWebState(raw json.RawMessage, maxBytes int) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true
	}
	var buf bytes.Buffer
	return json.Valid(trimmed) && json.Compact(&buf, trimmed) == nil && buf.Len() <= maxBytes
}

func isWebURL(raw string, openMode bool) bool {
	if raw == "" {
		return !openMode
	}
	if raw == "about:blank" || IsSafeHTTPURL(raw) {
		return true
	}
	if !validViewChars(raw, MaxViewURLLen, false) || strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//") {
		return false
	}
	if strings.Contains("/"+strings.ReplaceAll(raw, "\\", "/")+"/", "/../") {
		return false
	}
	low := strings.ToLower(raw)
	if rest, ok := strings.CutPrefix(low, "file://"); ok {
		return strings.HasSuffix(rest, ".html") || strings.HasSuffix(rest, ".htm")
	}
	if openMode {
		for _, bad := range []string{"javascript:", "data:", "vbscript:", "smb:"} {
			if strings.HasPrefix(low, bad) {
				return false
			}
		}
		return true
	}
	if strings.ContainsRune(raw, ' ') {
		return false
	}
	for _, pfx := range []string{"plume-local://", "plume-preview://"} {
		if rest, ok := strings.CutPrefix(low, pfx); ok {
			host, _, _ := strings.Cut(rest, "/")
			return IsValidWebPreviewSnapshotID(host)
		}
	}
	return false
}

func isWebTweakVal(v any) bool {
	switch x := v.(type) {
	case nil, bool, int, int64:
		return true
	case float64:
		return isWebFinite(x)
	case string:
		return validViewChars(x, 512, true)
	default:
		return false
	}
}

func isWebTweakMap(m map[string]any) bool {
	if len(m) > MaxWebPreviewTweakLimit*MaxWebPreviewTweakLimit {
		return false
	}
	for k, v := range m {
		if !isDisp(k, 64) || !isWebTweakVal(v) {
			return false
		}
	}
	return true
}

func isWebStrList(vals []string, maxN, maxB int) bool {
	if len(vals) > maxN {
		return false
	}
	for _, s := range vals {
		if !validViewChars(s, maxB, true) {
			return false
		}
	}
	return true
}

func isWebFiles(files map[string]string) bool {
	if len(files) > MaxWebPreviewVirtualFiles {
		return false
	}
	total := 0
	for k, v := range files {
		total += len(v)
		if !IsSafeViewFilePath(k) || !utf8.ValidString(v) || strings.ContainsRune(v, 0) || total > MaxWebPreviewHTMLBytes {
			return false
		}
	}
	return true
}

// Validate 校验单个调参控件的类型、范围与下拉选项 12 项上限。
func (c PreviewTweakControl) Validate() error {
	okTyp := slices.Contains([]string{"slider", "number", "toggle", "select", "color", "text"}, c.Type)
	okOpt := len(c.Options) <= MaxWebPreviewTweakLimit && (c.Type != "select" || len(c.Options) > 0)
	v := noSSHV.
		ok(isDisp(c.Key, 64) && isOptDisp(c.Label, 128) && okTyp && okOpt && isWebTweakVal(c.Value), "bad tweak control").
		ok(isWebFinite(c.Min) && isWebFinite(c.Max) && isFinitePos(c.Step), "bad tweak bounds")
	for _, o := range c.Options {
		v = v.ok(isDisp(o.Label, 128) && isDisp(o.Value, 128), "bad tweak option")
	}
	return v.err
}

// Validate 校验单个调参分组的标识、标题与最多 12 个控件边界。
func (g PreviewTweakGroup) Validate() error {
	v := noSSHV.ok(isOptDisp(g.ID, 64) && isOptDisp(g.Title, 128), "bad tweak group")
	return checkSSHSlice(v, g.Controls, MaxWebPreviewTweakLimit).err
}

// Validate 校验完整调参定义满足 12×12×12 上限且全表控件键唯一。
func (s PreviewTweakSchema) Validate() error {
	v := checkSSHSlice(noSSHV, s.Groups, MaxWebPreviewTweakLimit)
	seen := make(map[string]struct{}, len(s.Groups)*4)
	for _, g := range s.Groups {
		for _, c := range g.Controls {
			_, dup := seen[c.Key]
			v = v.ok(!dup, "duplicate tweak control key")
			seen[c.Key] = struct{}{}
		}
	}
	return v.err
}

// Validate 校验单条待注入状态变更摘要的快照 ID、状态 JSON 体积与版本号。
func (c PreviewStateChangeView) Validate() error {
	okMeta := IsValidWebPreviewSnapshotID(c.SnapshotID) && isOptDisp(c.Title, 256)
	return sshOK(okMeta && isWebState(c.State, MaxWebPreviewStateBytes) && isSafeNonNeg(c.Version), "bad state change")
}

// Validate 校验交互网页脱敏制品视图的快照 ID、状态 JSON、调参与媒体引用边界。
func (a PreviewArtifactView) Validate() error {
	okSrc := slices.Contains([]string{"", "html", "files", "path"}, a.SourceKind)
	return noSSHV.
		ok(IsValidWebPreviewSnapshotID(a.SnapshotID) && isOptID(a.SessionID) && isDisp(a.Title, 256) && okSrc, "bad artifact").
		ok(a.Height >= 0 && a.Height <= 32767 && isWebStrList(a.LastCheckErrors, 64, 1024), "bad artifact errors").
		ok(isWebState(a.State, MaxWebPreviewStateBytes) && isSafeNonNeg(a.StateVersion), "bad artifact state").
		ok(isOptMedia(a.PosterMediaRef) && isSafeNonNeg(a.UpdatedAtUnix), "bad artifact meta").
		sub(a.Tweak != nil, a.Tweak).err
}

// Validate 校验预览创建/预检请求来源互斥、HTML/虚拟文件大小与 16 KiB 状态边界。
func (r WebPreviewCreateRequest) Validate() error {
	src := 0
	if r.HTML != "" {
		src++
	}
	if len(r.Files) > 0 {
		src++
	}
	if r.Path != "" {
		src++
	}
	okSrc := src <= 1 && (src == 1 || r.SnapshotID != "")
	okHTML := len(r.HTML) <= MaxWebPreviewHTMLBytes && utf8.ValidString(r.HTML) && !strings.ContainsRune(r.HTML, 0)
	okPath := r.Path == "" || isWebLocalHTML(r.Path)
	return noSSHV.
		ok(isWebOptSnap(r.SnapshotID) && isOptID(r.SessionID) && isOptDisp(r.Title, 256) && okSrc, "bad create source").
		ok(okHTML && isWebFiles(r.Files) && okPath, "bad create payload").
		ok(r.Height >= 0 && r.Height <= 2400 && isWebState(r.State, MaxWebPreviewStateBytes), "bad create state").err
}

// Validate 校验预览创建/预检响应的制品、诊断错误列表与媒体截图引用。
func (r WebPreviewCreateResponse) Validate() error {
	okDiag := isWebStrList(r.Exceptions, 64, 1024) && isWebStrList(r.ConsoleErrors, 64, 1024)
	return noSSHV.sub(true, r.Artifact).
		ok(okDiag && isOptMedia(r.ScreenshotRef) && r.Width >= 0 && r.Width <= 16384, "bad create resp").err
}

// Validate 校验预览获取请求的快照 ID 合法性。
func (r WebPreviewGetRequest) Validate() error {
	return sshOK(IsValidWebPreviewSnapshotID(r.SnapshotID), "bad snapshotId")
}

// Validate 校验预览列表分页请求的会话 ID 与分页参数。
func (r WebPreviewListRequest) Validate() error {
	return validateListReq(r.Offset, r.Limit, "", r.SessionID)
}

// Validate 校验预览列表分页响应与全部脱敏制品条目。
func (r WebPreviewListResponse) Validate() error {
	return validateListResp(r.Offset, r.Limit, r.Total, 0, "", "", "", nil, r.Items)
}

// Validate 校验更新调参请求的目标快照、12×12×12 定义、参数值映射、发送文案与 16 KiB 状态。
func (r WebPreviewSetTweaksRequest) Validate() error {
	okReq := IsValidWebPreviewSnapshotID(r.SnapshotID) && isWebTweakMap(r.Values) &&
		isWebState(r.State, MaxWebPreviewStateBytes) && isOptText(r.SendText, MaxViewTextBytes)
	return noSSHV.ok(okReq, "bad set_tweaks").sub(r.Schema != nil, r.Schema).err
}

// Validate 校验交互网页截图请求的快照 ID 与目标尺寸上限。
func (r WebPreviewCaptureRequest) Validate() error {
	return sshOK(IsValidWebPreviewSnapshotID(r.SnapshotID) && isWebDims(r.Width, r.Height), "bad capture")
}

// Validate 校验交互网页截图响应的快照 ID、media:// 引用与尺寸字节边界。
func (r WebPreviewCaptureResponse) Validate() error {
	okRef := IsValidWebPreviewSnapshotID(r.SnapshotID) && IsSafeMediaRef(r.MediaRef) && isOptDisp(r.MIME, 128)
	return sshOK(okRef && isWebDims(r.Width, r.Height) && isSafeNonNeg(r.Bytes), "bad capture resp")
}

// Validate 校验取出脏状态请求的 sessionId 合法性。
func (r WebPreviewDrainDirtyRequest) Validate() error { return sshID(r.SessionID) }

// Validate 校验取出脏状态响应的 sessionId 与变更列表。
func (r WebPreviewDrainDirtyResponse) Validate() error {
	return checkSSHSlice(noSSHV.ok(isRef(r.SessionID), "bad sessionId"), r.Changes, MaxViewListLimit).err
}

// Validate 校验预览生命周期控制请求的快照 ID、操作枚举、MountSeq 与尺寸。
func (r WebPreviewControlRequest) Validate() error {
	okOp := slices.Contains([]string{
		"activate", "deactivate", "move_to_panel", "return_from_panel",
		"reload", "resize", "toggle_tweaks", "close",
	}, r.Op)
	okIDs := IsValidWebPreviewSnapshotID(r.SnapshotID) && isOptID(r.SurfaceID) && isSafeUint(r.MountSeq)
	return sshOK(okIDs && okOp && isWebDims(r.Width, r.Height), "bad control")
}

// Validate 校验清理会话预览快照请求的 sessionId 合法性。
func (r WebPreviewDeleteSessionRequest) Validate() error { return sshID(r.SessionID) }

// Validate 校验 web_surface 审批/墙提示视图的身份与文案边界。
func (a WebSurfaceApprovalView) Validate() error {
	okKind := slices.Contains([]string{"navigation", "eval", "local_file", "wall", "custom"}, a.Kind)
	okText := isDisp(a.Title, 256) && isOptDisp(a.Summary, 512) && isOptDisp(a.Origin, MaxViewURLLen)
	return sshOK(isRef(a.ApprovalID) && okKind && okText && isSafeNonNeg(a.CreatedAt), "bad approval")
}

// Validate 校验 web_surface.state 请求的资源 ID、MountSeq 与分页边界。
func (r WebSurfaceStateRequest) Validate() error {
	return sshOK(isOptID(r.ResourceID) && isSafeUint(r.MountSeq) && isSSHPage(r.Offset, r.Limit), "bad surface state")
}

// Validate 校验 web_surface.state 汇总响应的全部嵌套脱敏子结构。
func (r WebSurfaceStateResponse) Validate() error {
	okMode := slices.Contains([]string{"preview", "browser", "generic"}, r.Mode)
	v := noSSHV.
		ok(okMode && isSafeUint(r.MountSeq) && isOptID(r.ActiveID) && isOptDisp(r.Notice, 256), "bad surface resp").
		sub(r.AgentLock != nil, r.AgentLock).
		sub(r.Inspect != nil, r.Inspect).
		sub(r.Settings != nil, r.Settings).
		sub(r.Wall != nil, r.Wall)
	v = checkSSHSlice(v, r.Artifacts, MaxViewListLimit)
	v = checkSSHSlice(v, r.Tabs, MaxWebBrowserTabs)
	return checkSSHSlice(v, r.Approvals, MaxViewListLimit).err
}

// Validate 校验 web_surface.action 请求的动作 ID、资源 ID、MountSeq 与参数边界。
func (r WebSurfaceActionRequest) Validate() error {
	okReq := isRef(r.ActionID) && isOptID(r.ResourceID) && isSafeUint(r.MountSeq) &&
		isOptText(r.Text, MaxViewTextBytes) && isOptID(r.GestureToken)
	v := viewCheck{err: sshOK(okReq, "bad surface action")}
	v.meta(r.Params)
	return v.err
}

// Validate 校验 web_surface.* 标准动作确认响应的链接、草稿与媒体附件边界。
func (r WebSurfaceActionResponse) Validate() error {
	return validateActionResp(r.Message, "", r.DraftText, r.OpenURL, r.OpenSessionID, r.ActiveID, "", "", r.AttachMediaRefs)
}

// Validate 校验 web_surface.sync_mount 请求的资源、窗口、MountSeq 与尺寸边界。
func (r WebSurfaceSyncMountRequest) Validate() error {
	okIDs := isOptID(r.ResourceID) && isSafeUint(r.MountSeq) && isOptID(r.WindowID)
	return sshOK(okIDs && isWebDims(r.Width, r.Height), "bad sync mount")
}

// Validate 校验 web_surface.sync_mount 响应的 MountSeq、资源 ID 与消息边界。
func (r WebSurfaceSyncMountResponse) Validate() error {
	return sshOK(isSafeUint(r.MountSeq) && isOptID(r.ResourceID) && isOptDisp(r.Message, 256), "bad sync resp")
}

// Validate 校验 web_surface.tweaks 请求的快照 ID、MountSeq 与参数值映射。
func (r WebSurfaceTweaksRequest) Validate() error {
	return sshOK(IsValidWebPreviewSnapshotID(r.ResourceID) && isSafeUint(r.MountSeq) && isWebTweakMap(r.Values), "bad surface tweaks")
}

// Validate 校验 web_surface.navigate 请求的导航操作、目标地址与搜索词边界。
func (r WebSurfaceNavigateRequest) Validate() error {
	okOp := slices.Contains([]string{
		"goto", "search", "back", "forward", "reload", "stop", "new_tab", "switch_tab", "close_tab",
	}, r.Op)
	okURL := (r.Op != "goto" && r.URL == "") || isWebURL(r.URL, true)
	okQ := (r.Op != "search" && isOptDisp(r.Query, 1024)) || isDisp(r.Query, 1024)
	return sshOK(isOptID(r.ResourceID) && isSafeUint(r.MountSeq) && okOp && okURL && okQ, "bad navigate")
}
