// views_device.go 定义 diff_workspace 与 media_gallery 通用宿主原生视图原型、ui.rpc 强类型 DTO、
// media.rw 元数据列表 DTO 及分页与安全边界校验函数（零具体业务/PluginID 绑定）。
package pluginapi

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
)

// NativeViewDiffWorkspace 等常量扩展通用原生视图原型枚举、标准 ui.rpc 方法名及分页与文本安全边界。
const (
	NativeViewDiffWorkspace    NativeViewKind = "diff_workspace"
	NativeViewMediaGallery     NativeViewKind = "media_gallery"
	DiffWorkspaceRPCList                      = "diff_workspace.list"
	DiffWorkspaceRPCDetail                    = "diff_workspace.detail"
	DiffWorkspaceRPCPatch                     = "diff_workspace.patch"
	DiffWorkspaceRPCAction                    = "diff_workspace.action"
	MediaGalleryRPCList                       = "media_gallery.list"
	MediaGalleryRPCDetail                     = "media_gallery.detail"
	MediaGalleryRPCAction                     = "media_gallery.action"
	DefaultViewListLimit                      = 50
	MaxViewListLimit                          = 200
	MaxViewPathBytes                          = 512
	MaxViewURLLen                             = 2048
	MaxDiffWorkspaceFiles                     = 500
	MaxDiffWorkspacePatchBytes                = 192 * 1024
	MaxAttachMediaRefs                        = 16
	MaxViewActions                            = 32
	MaxViewBadges                             = 16
	MaxViewMetaEntries                        = 32
	MaxViewTextBytes                          = 64 * 1024
	MaxViewShortTextRunes                     = 256
	MaxViewTitleRunes                         = 512
)

func isDeviceNativeViewKind(k NativeViewKind) bool {
	return k == NativeViewDiffWorkspace || k == NativeViewMediaGallery || k == NativeViewTerminalSession
}

// DiffWorkspaceBadge 描述差异工作台条目上展示的通用语义徽章。
type DiffWorkspaceBadge struct {
	Text string `json:"text"`
	Tone string `json:"tone,omitempty"`
	Icon string `json:"icon,omitempty"`
}

// DiffWorkspaceAction 描述差异工作台条目或详情页可触发的受控动作按钮。
type DiffWorkspaceAction struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Icon         string `json:"icon,omitempty"`
	Tone         string `json:"tone,omitempty"`
	Style        string `json:"style,omitempty"`
	Disabled     bool   `json:"disabled,omitempty"`
	Confirm      string `json:"confirm,omitempty"`
	RequiresBody bool   `json:"requiresBody,omitempty"`
}

// DiffWorkspaceItem 描述差异工作台列表与详情共用的单条变更条目摘要。
type DiffWorkspaceItem struct {
	ID            string               `json:"id"`
	Title         string               `json:"title"`
	Subtitle      string               `json:"subtitle,omitempty"`
	Repo          string               `json:"repo,omitempty"`
	Number        int                  `json:"number,omitempty"`
	State         string               `json:"state,omitempty"`
	Author        string               `json:"author,omitempty"`
	AvatarURL     string               `json:"avatarUrl,omitempty"`
	BranchHead    string               `json:"branchHead,omitempty"`
	BranchBase    string               `json:"branchBase,omitempty"`
	Draft         bool                 `json:"draft,omitempty"`
	Unread        bool                 `json:"unread,omitempty"`
	UpdatedAtUnix int64                `json:"updatedAtUnix,omitempty"`
	Added         int                  `json:"added,omitempty"`
	Removed       int                  `json:"removed,omitempty"`
	ChangedFiles  int                  `json:"changedFiles,omitempty"`
	Badges        []DiffWorkspaceBadge `json:"badges,omitempty"`
	URL           string               `json:"url,omitempty"`
	Untrusted     bool                 `json:"untrusted,omitempty"`
	Meta          map[string]string    `json:"meta,omitempty"`
}

// DiffWorkspaceListRequest 描述 diff_workspace.list 分页检索请求载荷。
type DiffWorkspaceListRequest struct {
	Filter  string `json:"filter,omitempty"`
	State   string `json:"state,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Query   string `json:"query,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
	Offset  int    `json:"offset,omitempty"`
	Limit   int    `json:"limit,omitempty"`
	Refresh bool   `json:"refresh,omitempty"`
}

// DiffWorkspaceListResponse 描述 diff_workspace.list 分页检索响应载荷。
type DiffWorkspaceListResponse struct {
	Items      []DiffWorkspaceItem `json:"items"`
	Total      int                 `json:"total"`
	Offset     int                 `json:"offset"`
	Limit      int                 `json:"limit"`
	HasMore    bool                `json:"hasMore"`
	NextCursor string              `json:"nextCursor,omitempty"`
	Unread     int                 `json:"unread,omitempty"`
	Filters    []string            `json:"filters,omitempty"`
	EmptyHint  string              `json:"emptyHint,omitempty"`
}

// DiffWorkspaceFile 描述差异工作台详情中单个变更文件的元数据与可选内联补丁。
type DiffWorkspaceFile struct {
	Path        string `json:"path"`
	OldPath     string `json:"oldPath,omitempty"`
	Status      string `json:"status,omitempty"`
	Added       int    `json:"added,omitempty"`
	Removed     int    `json:"removed,omitempty"`
	Binary      bool   `json:"binary,omitempty"`
	TooLarge    bool   `json:"tooLarge,omitempty"`
	PatchRef    string `json:"patchRef,omitempty"`
	Version     string `json:"version,omitempty"`
	InlinePatch string `json:"inlinePatch,omitempty"`
}

// DiffWorkspaceComment 描述差异工作台中的条目级或文件行级评论记录。
type DiffWorkspaceComment struct {
	ID            string `json:"id"`
	Author        string `json:"author,omitempty"`
	AvatarURL     string `json:"avatarUrl,omitempty"`
	Body          string `json:"body"`
	Path          string `json:"path,omitempty"`
	Line          int    `json:"line,omitempty"`
	Side          string `json:"side,omitempty"`
	CreatedAtUnix int64  `json:"createdAtUnix,omitempty"`
	Resolved      bool   `json:"resolved,omitempty"`
	Untrusted     bool   `json:"untrusted,omitempty"`
}

// DiffWorkspaceCheck 描述差异工作台条目关联的单条校验或流水线检查状态。
type DiffWorkspaceCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	Summary    string `json:"summary,omitempty"`
	URL        string `json:"url,omitempty"`
}

// DiffWorkspaceDetailRequest 描述 diff_workspace.detail 详情查询请求载荷。
type DiffWorkspaceDetailRequest struct {
	ItemID  string `json:"itemId"`
	Refresh bool   `json:"refresh,omitempty"`
}

// DiffWorkspaceDetailResponse 描述 diff_workspace.detail 详情响应载荷。
type DiffWorkspaceDetailResponse struct {
	Item           DiffWorkspaceItem      `json:"item"`
	Body           string                 `json:"body,omitempty"`
	Untrusted      bool                   `json:"untrusted,omitempty"`
	Files          []DiffWorkspaceFile    `json:"files"`
	TotalFiles     int                    `json:"totalFiles"`
	TruncatedFiles bool                   `json:"truncatedFiles,omitempty"`
	Comments       []DiffWorkspaceComment `json:"comments,omitempty"`
	Checks         []DiffWorkspaceCheck   `json:"checks,omitempty"`
	Actions        []DiffWorkspaceAction  `json:"actions,omitempty"`
}

// DiffWorkspacePatchRequest 描述 diff_workspace.patch 单文件按需补丁请求载荷。
type DiffWorkspacePatchRequest struct {
	ItemID   string `json:"itemId"`
	FilePath string `json:"filePath"`
	PatchRef string `json:"patchRef,omitempty"`
	Version  string `json:"version,omitempty"`
}

// DiffWorkspacePatchResponse 描述 diff_workspace.patch 单文件补丁或新旧文本对比响应载荷。
type DiffWorkspacePatchResponse struct {
	ItemID    string `json:"itemId"`
	FilePath  string `json:"filePath"`
	PatchRef  string `json:"patchRef,omitempty"`
	Version   string `json:"version,omitempty"`
	Patch     string `json:"patch,omitempty"`
	OldText   string `json:"oldText,omitempty"`
	NewText   string `json:"newText,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	ByteSize  int    `json:"byteSize,omitempty"`
}

// DiffWorkspaceActionRequest 描述 diff_workspace.action 动作执行请求载荷。
type DiffWorkspaceActionRequest struct {
	ItemID   string            `json:"itemId"`
	ActionID string            `json:"actionId"`
	FilePath string            `json:"filePath,omitempty"`
	Line     int               `json:"line,omitempty"`
	Body     string            `json:"body,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
}

// DiffWorkspaceActionResponse 描述 diff_workspace.action 动作执行响应载荷。
type DiffWorkspaceActionResponse struct {
	OK              bool     `json:"ok"`
	Message         string   `json:"message,omitempty"`
	RefreshList     bool     `json:"refreshList,omitempty"`
	RefreshDetail   bool     `json:"refreshDetail,omitempty"`
	Unread          *bool    `json:"unread,omitempty"`
	PromptText      string   `json:"promptText,omitempty"`
	OpenURL         string   `json:"openUrl,omitempty"`
	OpenSessionID   string   `json:"openSessionId,omitempty"`
	DraftText       string   `json:"draftText,omitempty"`
	AttachMediaRefs []string `json:"attachMediaRefs,omitempty"`
}

// MediaGalleryAction 描述媒体画廊条目或详情页可触发的受控动作按钮。
type MediaGalleryAction struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Icon     string `json:"icon,omitempty"`
	Tone     string `json:"tone,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// MediaGalleryLineageEdge 描述媒体画廊谱系图中的有向父子衍生关系边。
type MediaGalleryLineageEdge struct {
	ParentID string `json:"parentId"`
	ChildID  string `json:"childId"`
	Relation string `json:"relation,omitempty"`
}

// MediaGalleryItem 描述媒体画廊中的单条媒体资产、生成元信息与谱系摘要。
type MediaGalleryItem struct {
	ID            string               `json:"id"`
	MediaRef      string               `json:"mediaRef"`
	ThumbRef      string               `json:"thumbRef,omitempty"`
	MIME          string               `json:"mime,omitempty"`
	Width         int                  `json:"width,omitempty"`
	Height        int                  `json:"height,omitempty"`
	Title         string               `json:"title,omitempty"`
	Prompt        string               `json:"prompt,omitempty"`
	Model         string               `json:"model,omitempty"`
	AspectRatio   string               `json:"aspectRatio,omitempty"`
	SessionID     string               `json:"sessionId,omitempty"`
	SessionTitle  string               `json:"sessionTitle,omitempty"`
	CreatedAtUnix int64                `json:"createdAtUnix,omitempty"`
	BatchIndex    int                  `json:"batchIndex,omitempty"`
	Kind          string               `json:"kind,omitempty"`
	FamilySize    int                  `json:"familySize,omitempty"`
	ParentIDs     []string             `json:"parentIds,omitempty"`
	ChildIDs      []string             `json:"childIds,omitempty"`
	Actions       []MediaGalleryAction `json:"actions,omitempty"`
}

// MediaGalleryListRequest 描述 media_gallery.list 分页检索请求载荷。
type MediaGalleryListRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Query     string `json:"query,omitempty"`
	Cursor    string `json:"cursor,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	Refresh   bool   `json:"refresh,omitempty"`
}

// MediaGalleryListResponse 描述 media_gallery.list 分页检索响应载荷。
type MediaGalleryListResponse struct {
	Items        []MediaGalleryItem `json:"items"`
	Total        int                `json:"total"`
	Offset       int                `json:"offset"`
	Limit        int                `json:"limit"`
	HasMore      bool               `json:"hasMore"`
	NextCursor   string             `json:"nextCursor,omitempty"`
	EmptyLibrary bool               `json:"emptyLibrary,omitempty"`
}

// MediaGalleryDetailRequest 描述 media_gallery.detail 单条详情与谱系查询请求载荷。
type MediaGalleryDetailRequest struct {
	ItemID string `json:"itemId"`
}

// MediaGalleryDetailResponse 描述 media_gallery.detail 单条详情、谱系家族成员与边集合响应载荷。
type MediaGalleryDetailResponse struct {
	Item    MediaGalleryItem          `json:"item"`
	Family  []MediaGalleryItem        `json:"family,omitempty"`
	Edges   []MediaGalleryLineageEdge `json:"edges,omitempty"`
	Actions []MediaGalleryAction      `json:"actions,omitempty"`
}

// MediaGalleryActionRequest 描述 media_gallery.action 动作执行请求载荷。
type MediaGalleryActionRequest struct {
	ItemID   string            `json:"itemId"`
	ActionID string            `json:"actionId"`
	Params   map[string]string `json:"params,omitempty"`
}

// MediaGalleryActionResponse 描述 media_gallery.action 动作执行响应载荷。
type MediaGalleryActionResponse struct {
	OK               bool     `json:"ok"`
	Message          string   `json:"message,omitempty"`
	SelectItemID     string   `json:"selectItemId,omitempty"`
	Refresh          bool     `json:"refresh,omitempty"`
	AttachMediaRefs  []string `json:"attachMediaRefs,omitempty"`
	DraftText        string   `json:"draftText,omitempty"`
	CopyMediaRef     string   `json:"copyMediaRef,omitempty"`
	AnnotateMediaRef string   `json:"annotateMediaRef,omitempty"`
	OpenSessionID    string   `json:"openSessionId,omitempty"`
}

// MediaMetaItem 描述 media.rw/list_meta 返回的单条媒体对象元数据摘要。
type MediaMetaItem struct {
	MediaRef      string `json:"mediaRef"`
	ThumbRef      string `json:"thumbRef,omitempty"`
	SessionID     string `json:"sessionId,omitempty"`
	MIME          string `json:"mime,omitempty"`
	Size          int64  `json:"size,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
}

// MediaListMetaRequest 描述分页查询会话媒体元数据的请求载荷（media.rw/list_meta）。
type MediaListMetaRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// MediaListMetaResponse 描述分页查询会话媒体元数据的响应载荷（media.rw/list_meta）。
type MediaListMetaResponse struct {
	SessionID string          `json:"sessionId,omitempty"`
	Items     []MediaMetaItem `json:"items"`
	Total     int             `json:"total"`
	Offset    int             `json:"offset"`
	Limit     int             `json:"limit"`
	HasMore   bool            `json:"hasMore"`
}

// IsSafeMediaRef 校验 media:// 引用是否安全（拒绝路径穿越、反斜杠、冒号与控制字符）。
func IsSafeMediaRef(ref string) bool {
	return strings.HasPrefix(ref, "media://") && manifestcheck.IsSafeRelativePath(ref[8:])
}

// IsSafeViewFilePath 校验视图相对文件路径（≤ 512 字节且禁止越界、绝对路径与控制字符）。
func IsSafeViewFilePath(p string) bool {
	if len(p) == 0 || p[0] == '/' || p[len(p)-1] == '/' || strings.ContainsAny(p, `\:`) || !validViewChars(p, MaxViewPathBytes, false) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// IsSafeHTTPURL 校验外部链接仅允许无凭证 http:// 或 https:// 且无控制字符与空白。
func IsSafeHTTPURL(raw string) bool {
	if len(raw) == 0 || !validViewChars(raw, MaxViewURLLen, false) || strings.ContainsRune(raw, ' ') {
		return false
	}
	rest, ok := strings.CutPrefix(raw, "https://")
	if !ok {
		if rest, ok = strings.CutPrefix(raw, "http://"); !ok {
			return false
		}
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if rest == "" || strings.ContainsAny(rest, `@\`) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// ValidateViewPage 校验分页参数范围（offset >= 0，limit ∈ [0, MaxViewListLimit]）。
func ValidateViewPage(offset, limit int) error {
	if offset < 0 || limit < 0 || limit > MaxViewListLimit {
		return NewError(CodeInvalidArgument, fmt.Sprintf("offset must be >= 0 and limit in 0..%d", MaxViewListLimit))
	}
	return nil
}

func validViewChars(s string, maxBytes int, allowCRLF bool) bool {
	if len(s) > maxBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r < 0x20 && (!allowCRLF || (r != '\n' && r != '\r' && r != '\t'))) {
			return false
		}
	}
	return true
}

func isOptID(s string) bool            { return s == "" || manifestcheck.IsValidOpaqueRef(s) }
func isOptURL(s string) bool           { return s == "" || IsSafeHTTPURL(s) }
func isOptMedia(s string) bool         { return s == "" || IsSafeMediaRef(s) }
func isOptText(s string, max int) bool { return s == "" || validViewChars(s, max, true) }
func isViewTone(t string) bool {
	return t == "" || t == "neutral" || t == "info" || t == "success" || t == "warning" || t == "danger"
}

type viewValidatable interface{ Validate() error }
type viewCheck struct{ err error }

func (v *viewCheck) ok(cond bool, msg string) {
	if v.err == nil && !cond {
		v.err = NewError(CodeInvalidArgument, msg)
	}
}
func (v *viewCheck) page(offset, limit int, cursor string) {
	if v.err == nil {
		v.err = ValidateViewPage(offset, limit)
	}
	v.ok(len(cursor) <= MaxViewShortTextRunes && (cursor == "" || manifestcheck.IsValidDisplayText(cursor, 1, MaxViewShortTextRunes)), "invalid cursor")
}
func (v *viewCheck) lines(maxRunes int, vals ...string) {
	for _, s := range vals {
		v.ok(s == "" || manifestcheck.IsValidDisplayText(s, 1, maxRunes), "invalid text field")
	}
}
func (v *viewCheck) meta(m map[string]string) {
	v.ok(len(m) <= MaxViewMetaEntries, "meta exceeds max entries")
	for k, val := range m {
		v.ok(manifestcheck.IsValidDisplayText(k, 1, 64) && (val == "" || manifestcheck.IsValidDisplayText(val, 1, MaxViewShortTextRunes)), "invalid meta")
	}
}
func (v *viewCheck) actions(diff []DiffWorkspaceAction, gal []MediaGalleryAction) {
	v.ok(len(diff) <= MaxViewActions && len(gal) <= MaxViewActions, "actions exceeds max items")
	for _, a := range diff {
		okStyle := a.Style == "" || a.Style == "primary" || a.Style == "secondary" || a.Style == "ghost" || a.Style == "danger"
		v.ok(manifestcheck.IsValidOpaqueRef(a.ID) && manifestcheck.IsValidDisplayText(a.Label, 1, 80) && isViewTone(a.Tone) && okStyle, "invalid action")
		v.lines(MaxViewShortTextRunes, a.Icon, a.Confirm)
	}
	for _, a := range gal {
		v.ok(manifestcheck.IsValidOpaqueRef(a.ID) && manifestcheck.IsValidDisplayText(a.Label, 1, 80) && isViewTone(a.Tone), "invalid action")
		v.lines(64, a.Icon)
	}
}
func checkViewSlice[T viewValidatable](v *viewCheck, items []T, max int) {
	v.ok(len(items) <= max, "items exceeds max length")
	for _, item := range items {
		if v.err == nil {
			v.err = item.Validate()
		}
	}
}
func checkReqViewID(id string) error {
	if !manifestcheck.IsValidOpaqueRef(id) {
		return NewError(CodeInvalidArgument, "invalid itemId")
	}
	return nil
}
func validateListReq(offset, limit int, cursor, sessionID string, fields ...string) error {
	var v viewCheck
	v.page(offset, limit, cursor)
	v.ok(isOptID(sessionID), "invalid sessionId")
	v.lines(MaxViewShortTextRunes, fields...)
	return v.err
}
func validateListResp[T viewValidatable](offset, limit, total, unread int, cursor, sessionID, emptyHint string, filters []string, items []T) error {
	var v viewCheck
	v.ok(isOptID(sessionID) && total >= 0 && unread >= 0 && len(filters) <= 32, "invalid list metadata")
	v.page(offset, limit, cursor)
	v.lines(MaxViewShortTextRunes, emptyHint)
	for _, f := range filters {
		v.ok(manifestcheck.IsValidDisplayText(f, 1, 64), "invalid filters entry")
	}
	checkViewSlice(&v, items, MaxViewListLimit)
	return v.err
}
func validatePatch(itemID, filePath, patchRef, version, patch, oldText, newText string, byteSize int) error {
	var v viewCheck
	v.ok(manifestcheck.IsValidOpaqueRef(itemID) && IsSafeViewFilePath(filePath), "invalid itemId or filePath")
	v.ok(isOptID(patchRef) && isOptID(version) && byteSize >= 0, "invalid patch metadata")
	// 单次补丁响应合并文本不得超过 192 KiB，确保封包后安全落在 256 KiB 线协议载荷上限内。
	v.ok(len(patch)+len(oldText)+len(newText) <= MaxDiffWorkspacePatchBytes, "patch payload exceeds max bytes")
	v.ok(isOptText(patch, MaxDiffWorkspacePatchBytes) && isOptText(oldText, MaxDiffWorkspacePatchBytes), "invalid patch text")
	v.ok(isOptText(newText, MaxDiffWorkspacePatchBytes), "invalid patch newText")
	return v.err
}
func validateActionReq(itemID, actionID, filePath string, line int, body string, params map[string]string) error {
	var v viewCheck
	v.ok(manifestcheck.IsValidOpaqueRef(itemID) && manifestcheck.IsValidOpaqueRef(actionID), "invalid itemId/actionId")
	v.ok((filePath == "" || IsSafeViewFilePath(filePath)) && line >= 0 && isOptText(body, MaxViewTextBytes), "invalid action args")
	v.meta(params)
	return v.err
}
func validateActionResp(msg, promptText, draftText, openURL, openSess, selectID, copyRef, annRef string, refs []string) error {
	var v viewCheck
	v.lines(MaxViewShortTextRunes, msg)
	v.ok(isOptText(promptText, MaxViewTextBytes) && isOptText(draftText, MaxViewTextBytes), "invalid response text")
	v.ok(isOptURL(openURL) && isOptID(openSess) && isOptID(selectID), "invalid response target")
	v.ok(isOptMedia(copyRef) && isOptMedia(annRef) && len(refs) <= MaxAttachMediaRefs, "invalid mediaRef")
	for _, ref := range refs {
		v.ok(IsSafeMediaRef(ref), "invalid attachMediaRefs entry")
	}
	return v.err
}

// Validate 校验差异工作台变更条目摘要的全部字段与嵌套徽章/元数据边界。
func (it DiffWorkspaceItem) Validate() error {
	var v viewCheck
	v.ok(manifestcheck.IsValidOpaqueRef(it.ID) && manifestcheck.IsValidDisplayText(it.Title, 1, MaxViewTitleRunes), "invalid item")
	v.lines(MaxViewShortTextRunes, it.Subtitle, it.Repo, it.State, it.Author, it.BranchHead, it.BranchBase)
	v.ok((isOptURL(it.AvatarURL) || IsSafeMediaRef(it.AvatarURL)) && isOptURL(it.URL) && it.UpdatedAtUnix >= 0, "invalid item url")
	v.ok(it.Number >= 0 && it.Added >= 0 && it.Removed >= 0 && it.ChangedFiles >= 0 && len(it.Badges) <= MaxViewBadges, "invalid item stats")
	for _, b := range it.Badges {
		v.ok(manifestcheck.IsValidDisplayText(b.Text, 1, 64) && isViewTone(b.Tone), "invalid badge")
		v.lines(64, b.Icon)
	}
	v.meta(it.Meta)
	return v.err
}

// Validate 校验 diff_workspace.list 请求的分页与查询参数边界。
func (r DiffWorkspaceListRequest) Validate() error {
	return validateListReq(r.Offset, r.Limit, r.Cursor, "", r.Filter, r.State, r.Repo, r.Query)
}

// Validate 校验 diff_workspace.list 响应的分页元数据与条目安全边界。
func (r DiffWorkspaceListResponse) Validate() error {
	return validateListResp(r.Offset, r.Limit, r.Total, r.Unread, r.NextCursor, "", r.EmptyHint, r.Filters, r.Items)
}

// Validate 校验 diff_workspace.detail 请求的条目 ID 合法性。
func (r DiffWorkspaceDetailRequest) Validate() error { return checkReqViewID(r.ItemID) }

// Validate 校验 diff_workspace.detail 响应的条目、文件、评论、检查与动作边界。
func (r DiffWorkspaceDetailResponse) Validate() error {
	var v viewCheck
	v.err = r.Item.Validate()
	v.ok(isOptText(r.Body, MaxViewTextBytes) && r.TotalFiles >= 0 && (r.TotalFiles == 0 || r.TotalFiles >= len(r.Files)), "invalid detail")
	v.ok(len(r.Files) <= MaxDiffWorkspaceFiles && len(r.Comments) <= MaxDiffWorkspaceFiles && len(r.Checks) <= MaxViewListLimit, "detail overflow")
	for _, f := range r.Files {
		v.ok(IsSafeViewFilePath(f.Path) && (f.OldPath == "" || IsSafeViewFilePath(f.OldPath)) && f.Added >= 0 && f.Removed >= 0, "invalid file")
		v.ok(isOptID(f.PatchRef) && isOptID(f.Version) && isOptText(f.InlinePatch, MaxDiffWorkspacePatchBytes), "invalid file patch")
		v.lines(32, f.Status)
	}
	for _, c := range r.Comments {
		v.ok(manifestcheck.IsValidOpaqueRef(c.ID) && c.Body != "" && isOptText(c.Body, MaxViewTextBytes), "invalid comment")
		v.ok((isOptURL(c.AvatarURL) || IsSafeMediaRef(c.AvatarURL)) && (c.Path == "" || IsSafeViewFilePath(c.Path)), "invalid comment path")
		v.ok(c.Line >= 0 && c.CreatedAtUnix >= 0 && (c.Side == "" || c.Side == "left" || c.Side == "right"), "invalid comment meta")
		v.lines(128, c.Author)
	}
	for _, chk := range r.Checks {
		v.ok(manifestcheck.IsValidDisplayText(chk.Name, 1, 128) && manifestcheck.IsValidDisplayText(chk.Status, 1, 64) && isOptURL(chk.URL), "invalid check")
		v.lines(MaxViewShortTextRunes, chk.Conclusion, chk.Summary)
	}
	v.actions(r.Actions, nil)
	return v.err
}

// Validate 校验 diff_workspace.patch 请求的条目 ID 与文件路径安全边界。
func (r DiffWorkspacePatchRequest) Validate() error {
	return validatePatch(r.ItemID, r.FilePath, r.PatchRef, r.Version, "", "", "", 0)
}

// Validate 校验 diff_workspace.patch 响应的路径、体积上限与多行文本安全边界。
func (r DiffWorkspacePatchResponse) Validate() error {
	return validatePatch(r.ItemID, r.FilePath, r.PatchRef, r.Version, r.Patch, r.OldText, r.NewText, r.ByteSize)
}

// Validate 校验 diff_workspace.action 请求的标识、可选文件路径与参数边界。
func (r DiffWorkspaceActionRequest) Validate() error {
	return validateActionReq(r.ItemID, r.ActionID, r.FilePath, r.Line, r.Body, r.Params)
}

// Validate 校验 diff_workspace.action 响应的链接、会话引用、草稿文本与媒体附件安全边界。
func (r DiffWorkspaceActionResponse) Validate() error {
	return validateActionResp(r.Message, r.PromptText, r.DraftText, r.OpenURL, r.OpenSessionID, "", "", "", r.AttachMediaRefs)
}

// Validate 校验媒体画廊单条媒体资产的 media:// 引用、尺寸与谱系字段边界。
func (it MediaGalleryItem) Validate() error {
	var v viewCheck
	v.ok(manifestcheck.IsValidOpaqueRef(it.ID) && IsSafeMediaRef(it.MediaRef) && isOptMedia(it.ThumbRef), "invalid mediaRef")
	v.lines(MaxViewShortTextRunes, it.MIME, it.Model, it.AspectRatio, it.SessionTitle, it.Kind)
	v.lines(MaxViewTitleRunes, it.Title)
	v.ok(isOptText(it.Prompt, MaxViewTextBytes) && isOptID(it.SessionID) && it.CreatedAtUnix >= 0, "invalid item metadata")
	v.ok(it.Width >= 0 && it.Height >= 0 && it.BatchIndex >= 0 && it.FamilySize >= 0 && len(it.ParentIDs) <= 64 && len(it.ChildIDs) <= 64, "invalid item stats")
	for _, id := range append(append([]string(nil), it.ParentIDs...), it.ChildIDs...) {
		v.ok(manifestcheck.IsValidOpaqueRef(id), "invalid lineage id")
	}
	v.actions(nil, it.Actions)
	return v.err
}

// Validate 校验 media_gallery.list 请求的分页与查询参数边界。
func (r MediaGalleryListRequest) Validate() error {
	return validateListReq(r.Offset, r.Limit, r.Cursor, r.SessionID, r.Kind, r.Query)
}

// Validate 校验 media_gallery.list 响应的分页元数据与媒体条目边界。
func (r MediaGalleryListResponse) Validate() error {
	return validateListResp(r.Offset, r.Limit, r.Total, 0, r.NextCursor, "", "", nil, r.Items)
}

// Validate 校验 media_gallery.detail 请求的条目 ID 合法性。
func (r MediaGalleryDetailRequest) Validate() error { return checkReqViewID(r.ItemID) }

// Validate 校验 media_gallery.detail 响应的条目、谱系成员、边集合与动作边界。
func (r MediaGalleryDetailResponse) Validate() error {
	var v viewCheck
	v.err = r.Item.Validate()
	checkViewSlice(&v, r.Family, MaxViewListLimit)
	v.ok(len(r.Edges) <= MaxViewListLimit*2, "edges exceeds max items")
	for _, e := range r.Edges {
		v.ok(e.ParentID != e.ChildID && manifestcheck.IsValidOpaqueRef(e.ParentID) && manifestcheck.IsValidOpaqueRef(e.ChildID), "invalid edge")
		v.lines(64, e.Relation)
	}
	v.actions(nil, r.Actions)
	return v.err
}

// Validate 校验 media_gallery.action 请求的标识与参数边界。
func (r MediaGalleryActionRequest) Validate() error {
	return validateActionReq(r.ItemID, r.ActionID, "", 0, "", r.Params)
}

// Validate 校验 media_gallery.action 响应的媒体引用、草稿文本与会话跳转边界。
func (r MediaGalleryActionResponse) Validate() error {
	return validateActionResp(r.Message, "", r.DraftText, "", r.OpenSessionID, r.SelectItemID, r.CopyMediaRef, r.AnnotateMediaRef, r.AttachMediaRefs)
}

// Validate 校验 media.rw/list_meta 单条媒体元数据的引用路径与数值边界。
func (m MediaMetaItem) Validate() error {
	var v viewCheck
	v.ok(IsSafeMediaRef(m.MediaRef) && isOptMedia(m.ThumbRef) && isOptID(m.SessionID), "invalid media meta ref")
	v.ok(m.Size >= 0 && m.UpdatedAtUnix >= 0 && m.Width >= 0 && m.Height >= 0, "invalid media meta stats")
	v.lines(128, m.MIME)
	return v.err
}

// Validate 校验 media.rw/list_meta 请求的会话过滤与分页边界。
func (r MediaListMetaRequest) Validate() error {
	return validateListReq(r.Offset, r.Limit, "", r.SessionID)
}

// Validate 校验 media.rw/list_meta 响应的分页字段与元数据条目边界。
func (r MediaListMetaResponse) Validate() error {
	return validateListResp(r.Offset, r.Limit, r.Total, 0, "", r.SessionID, "", nil, r.Items)
}
