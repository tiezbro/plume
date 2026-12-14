// preview_store.go 定义交互网页预览常量、错误哨兵、数据模型与无锁快照存储 PreviewStore，
// 保持与 plugins-data/plume.preview/sessions/<sessionID>.json 的无损持久化兼容。
package web

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"plume/internal/infra/storage/jsonstore"
)

const (
	// PreviewPluginID 是交互网页预览插件的保留标识。
	PreviewPluginID = "plume.preview"
	// PreviewPanelKind 是交互网页移入右侧面板后的面板类型标识。
	PreviewPanelKind = "web-preview"
	// PreviewScheme 是服务交互网页预览与受限桥接通信的自定义 WebView 协议名。
	PreviewScheme = "plume-preview"

	// MaxStateBytes 限制单个交互网页快照的 plume.state JSON 体积（16 KiB）。
	MaxStateBytes = 16 * 1024
	// MaxTweakGroups 限制 plume.tweak 旋钮栏最大分组数量。
	MaxTweakGroups = 12
	// MaxTweakControls 限制每个分组内最大控件数量。
	MaxTweakControls = 12
	// MaxTweakOptions 限制单个下拉控件最大选项数量。
	MaxTweakOptions = 12
	// MaxSendChars 限制 plume.send(text) 单次发送的最大 Unicode 字符数。
	MaxSendChars = 2000
	// MaxSnapshotHeightPx 限制整页分段滚屏拼接 PNG 的最大像素高度。
	MaxSnapshotHeightPx = 32767
	// MaxSnapshotWidthPx 限制整页截图拼接画布的最大像素宽度。
	MaxSnapshotWidthPx = 16384
	// MaxSnapshotPixels 限制整页截图拼接画布的最大总像素面积（防 OOM）。
	MaxSnapshotPixels = 64_000_000
	// MaxSnapshotSlices 限制分段滚屏截屏的最大切片数。
	MaxSnapshotSlices = 64
	// MinSnapshotStepPx 限制分段滚屏截屏的单次最小滚动步长（像素）。
	MinSnapshotStepPx = 100
	// MaxSnapshotIDLen 限制快照 ID 最大长度（配合 ^[a-z0-9-]+$ 杜绝 CSP 头注入）。
	MaxSnapshotIDLen = 64
	// ResizeDebounce 限制卡片/面板拖动改宽时的重排防抖时长（0.14 秒）。
	ResizeDebounce = 140 * time.Millisecond

	// MaxActiveChatCardWebViews 限制对话流中同时存活的预览卡片 WebView 硬上限。
	MaxActiveChatCardWebViews = 4
	// MaxActivePanelWebViews 限制面板/独立窗中同时存活的预览 WebView 硬上限。
	MaxActivePanelWebViews = 6
)

var (
	// ErrSnapshotNotFound 表示目标交互网页快照不存在或归属其他会话。
	ErrSnapshotNotFound = errors.New("preview: snapshot not found")
	// ErrInvalidSnapshotID 表示快照 ID 非法（仅允许 ^[a-z0-9-]+$ 且长度 <= 64）。
	ErrInvalidSnapshotID = errors.New("preview: snapshot id must match ^[a-z0-9-]+$ (max 64 chars)")
	// ErrInvalidSource 表示快照来源缺失或同时冲突。
	ErrInvalidSource = errors.New("preview: specify html, files, path, or a checked id")
	// ErrLocalHTMLRejected 表示本地文件不是受允许的单 .html/.htm 文件或触及敏感路径限制。
	ErrLocalHTMLRejected = errors.New("preview: only single local .html/.htm files are allowed")
	// ErrStateTooLarge 表示 plume.state JSON 体积超过 16 KiB 硬上限。
	ErrStateTooLarge = errors.New("preview: plume.state exceeds 16 KB limit")
	// ErrInvalidStateJSON 表示 plume.state 不是合法 JSON。
	ErrInvalidStateJSON = errors.New("preview: plume.state must be valid JSON")
	// ErrTweakLimitExceeded 表示 plume.tweak 超出 12x12x12 限额或定义非法。
	ErrTweakLimitExceeded = errors.New("preview: plume.tweak exceeds 12x12x12 limits or has invalid control")
	// ErrSendTooLong 表示 plume.send(text) 超过 2000 字符上限。
	ErrSendTooLong = errors.New("preview: plume.send exceeds 2000 character limit")
	// ErrSendUntrusted 表示 plume.send(text) 未由真实用户点击或表单提交触发。
	ErrSendUntrusted = errors.New("preview: plume.send requires a real user click or submit gesture")
	// ErrSendReadOnly 表示当前会话处于只读状态，禁止通过 plume.send 发起新消息。
	ErrSendReadOnly = errors.New("preview: plume.send is disabled in read-only sessions")
	// ErrPublishUnchecked 表示仅传 id 发布时目标快照尚未通过无异常的 check:true 预检。
	ErrPublishUnchecked = errors.New("preview: snapshot must pass check:true with zero errors before publishing by id")
	// ErrSnapshotTooTall 表示整页截图拼接高度超过 32767 px 上限。
	ErrSnapshotTooTall = errors.New("preview: full-page snapshot exceeds 32767 px height limit")
	// ErrSnapshotTooLarge 表示整页截图宽度、总像素面积或切片数超出安全上限。
	ErrSnapshotTooLarge = errors.New("preview: full-page snapshot exceeds safe width, pixel area, or slice limit")
	// ErrLeaseRevoked 表示请求的插件实例租约无效或已撤销。
	ErrLeaseRevoked = errors.New("web: plugin lease is inactive or revoked")
)

// PoolStats 描述当前活跃 WebView 池的占用与硬上限统计。
type PoolStats struct {
	ActiveChatCards int `json:"activeChatCards"`
	ActivePanels    int `json:"activePanels"`
	MaxChatCards    int `json:"maxChatCards"`
	MaxPanels       int `json:"maxPanels"`
}

// PreviewSourceKind 标识预览快照的内容来源。
type PreviewSourceKind string

const (
	SourceHTML      PreviewSourceKind = "html"
	SourceFiles     PreviewSourceKind = "files"
	SourceLocalPath PreviewSourceKind = "path"
)

// TweakControlType 枚举 plume.tweak 支持的原生旋钮控件类型。
type TweakControlType string

const (
	TweakSlider TweakControlType = "slider"
	TweakNumber TweakControlType = "number"
	TweakToggle TweakControlType = "toggle"
	TweakSelect TweakControlType = "select"
	TweakColor  TweakControlType = "color"
	TweakText   TweakControlType = "text"
)

// TweakOption 描述下拉控件的单个选项。
type TweakOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// TweakControl 描述单个可调参数控件定义与当前值。
type TweakControl struct {
	Key     string           `json:"key"`
	Label   string           `json:"label"`
	Type    TweakControlType `json:"type"`
	Value   any              `json:"value,omitempty"`
	Min     float64          `json:"min,omitempty"`
	Max     float64          `json:"max,omitempty"`
	Step    float64          `json:"step,omitempty"`
	Options []TweakOption    `json:"options,omitempty"`
}

// TweakGroup 描述 plume.tweak 旋钮栏的一个参数分组。
type TweakGroup struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Controls []TweakControl `json:"controls"`
}

// TweakSchema 是完整校验后的旋钮栏定义。
type TweakSchema struct {
	Groups []TweakGroup `json:"groups"`
}

// PreviewSnapshot 描述交互网页的完整快照与持久状态（JSON 字段与历史落盘格式完全一致）。
type PreviewSnapshot struct {
	ID              string            `json:"id"`
	SessionID       string            `json:"sessionId"`
	Title           string            `json:"title"`
	SourceKind      PreviewSourceKind `json:"sourceKind"`
	HTML            string            `json:"html,omitempty"`
	Files           map[string]string `json:"files,omitempty"`
	LocalPath       string            `json:"localPath,omitempty"`
	AllowedRoots    []string          `json:"allowedRoots,omitempty"`
	Height          int               `json:"height,omitempty"`
	Checked         bool              `json:"checked"`
	CheckedOK       bool              `json:"checkedOk"`
	LastCheckErrors []string          `json:"lastCheckErrors,omitempty"`
	Published       bool              `json:"published"`
	State           json.RawMessage   `json:"state,omitempty"`
	Tweak           *TweakSchema      `json:"tweak,omitempty"`
	StateVersion    int64             `json:"stateVersion,omitempty"`
	DirtyForModel   bool              `json:"dirtyForModel,omitempty"`
	UpdatedAt       time.Time         `json:"updatedAt"`
}

// PreviewCheckResult 描述离屏预检（check:true）采集到的运行期诊断与渲染快照。
type PreviewCheckResult struct {
	ScreenshotPNG []byte   `json:"-"`
	Exceptions    []string `json:"exceptions,omitempty"`
	ConsoleErrors []string `json:"consoleErrors,omitempty"`
	Height        int      `json:"height"`
	Width         int      `json:"width,omitempty"`
}

// AllErrors 合并未捕获异常与控制台错误，用于判断是否允许无异常发布。
func (r PreviewCheckResult) AllErrors() []string {
	total := len(r.Exceptions) + len(r.ConsoleErrors)
	if total == 0 {
		return nil
	}
	out := make([]string, 0, total)
	out = append(out, r.Exceptions...)
	out = append(out, r.ConsoleErrors...)
	return out
}

// OK 返回离屏预检是否零异常且零控制台错误。
func (r PreviewCheckResult) OK() bool {
	return len(r.Exceptions) == 0 && len(r.ConsoleErrors) == 0
}

// PreviewStateChangeSummary 描述单条待下轮用户消息注入给模型的 plume.state 变更摘要。
type PreviewStateChangeSummary struct {
	SnapshotID string          `json:"snapshotId"`
	Title      string          `json:"title"`
	State      json.RawMessage `json:"state"`
	Version    int64           `json:"version"`
}

// PreviewCreateRequest 描述创建、更新、预检或发布预览快照的参数。
type PreviewCreateRequest struct {
	ID         string            `json:"id,omitempty"`
	SessionID  string            `json:"sessionId,omitempty"`
	Title      string            `json:"title,omitempty"`
	HTML       string            `json:"html,omitempty"`
	Files      map[string]string `json:"files,omitempty"`
	Path       string            `json:"path,omitempty"`
	Height     int               `json:"height,omitempty"`
	Check      bool              `json:"check,omitempty"`
	State      json.RawMessage   `json:"state,omitempty"`
	CWD        string            `json:"-"`
	ExtraRoots []string          `json:"-"`
}

type persistedPreviewSessionFile struct {
	SessionID string             `json:"sessionId"`
	Snapshots []*PreviewSnapshot `json:"snapshots"`
}

type previewStoreState struct {
	byID   map[string]*PreviewSnapshot
	bySess map[string][]string
}

func newPreviewStoreState() *previewStoreState {
	return &previewStoreState{byID: map[string]*PreviewSnapshot{}, bySess: map[string][]string{}}
}

func (s *previewStoreState) clone() *previewStoreState {
	out := &previewStoreState{
		byID:   maps.Clone(s.byID),
		bySess: make(map[string][]string, len(s.bySess)),
	}
	if out.byID == nil {
		out.byID = map[string]*PreviewSnapshot{}
	}
	for k, ids := range s.bySess {
		out.bySess[k] = append([]string(nil), ids...)
	}
	return out
}

// PreviewStore 无互斥锁维护全会话交互网页快照与 16 KiB 状态，按会话原子落盘。
type PreviewStore struct {
	dataDir  string
	dir      string
	st       atomic.Pointer[previewStoreState]
	ioSem    chan struct{}
	onChange atomic.Pointer[func(sessionID, snapshotID string)]
}

// NewPreviewStore 创建绑定指定 dataDir 的交互网页存储。
func NewPreviewStore(dataDir string) *PreviewStore {
	dir := ""
	cleanDataDir := strings.TrimSpace(dataDir)
	if cleanDataDir != "" {
		dir = filepath.Join(cleanDataDir, "plugins-data", PreviewPluginID, "sessions")
	}
	s := &PreviewStore{dataDir: cleanDataDir, dir: dir, ioSem: make(chan struct{}, 1)}
	initSt := newPreviewStoreState()
	s.loadAllFromDisk(initSt)
	s.st.Store(initSt)
	return s
}

// SetOnChange 注册快照或状态变更监听回调。
func (s *PreviewStore) SetOnChange(fn func(sessionID, snapshotID string)) {
	if s == nil {
		return
	}
	if fn == nil {
		s.onChange.Store(nil)
		return
	}
	cp := fn
	s.onChange.Store(&cp)
}

func (s *PreviewStore) notifyChange(sid, id string) {
	if ptr := s.onChange.Load(); ptr != nil && *ptr != nil {
		(*ptr)(sid, id)
	}
}

func (s *PreviewStore) loadState() *previewStoreState {
	if cur := s.st.Load(); cur != nil {
		return cur
	}
	return newPreviewStoreState()
}

func (s *PreviewStore) mutate(fn func(next *previewStoreState) bool) {
	for {
		cur := s.st.Load()
		base := newPreviewStoreState()
		if cur != nil {
			base = cur.clone()
		}
		if !fn(base) {
			return
		}
		if s.st.CompareAndSwap(cur, base) {
			return
		}
	}
}

// Upsert 保存或更新一条快照记录，防跨会话劫持并原子落盘对应会话文件。
func (s *PreviewStore) Upsert(snap PreviewSnapshot) (PreviewSnapshot, error) {
	snap.ID = strings.TrimSpace(snap.ID)
	if snap.ID == "" {
		snap.ID = newSnapshotID()
	} else if err := ValidateSnapshotID(snap.ID); err != nil {
		return PreviewSnapshot{}, err
	}
	snap.SessionID = normalizeSessionID(snap.SessionID)
	if strings.TrimSpace(snap.Title) == "" {
		snap.Title = "Interactive Preview"
	}
	normState, err := ValidateStateJSON(snap.State)
	if err != nil {
		return PreviewSnapshot{}, err
	}
	snap.State = normState
	snap.UpdatedAt = time.Now().UTC()
	cp := clonePreviewSnapshot(&snap)

	conflict := false
	s.mutate(func(next *previewStoreState) bool {
		conflict = false
		if existing := next.byID[cp.ID]; existing != nil && existing.SessionID != cp.SessionID {
			conflict = true
			return false
		}
		next.byID[cp.ID] = cp
		if !slices.Contains(next.bySess[cp.SessionID], cp.ID) {
			next.bySess[cp.SessionID] = append(next.bySess[cp.SessionID], cp.ID)
		}
		return true
	})
	if conflict {
		return PreviewSnapshot{}, ErrSnapshotNotFound
	}
	persistErr := s.persistSession(cp.SessionID)
	s.notifyChange(cp.SessionID, cp.ID)
	return *clonePreviewSnapshot(cp), persistErr
}

// Get 按快照 ID 返回深拷贝副本。
func (s *PreviewStore) Get(id string) (PreviewSnapshot, bool) {
	snap, ok := s.loadState().byID[strings.TrimSpace(id)]
	if !ok || snap == nil {
		return PreviewSnapshot{}, false
	}
	return *clonePreviewSnapshot(snap), true
}

// ListForSession 返回指定会话的全部快照列表副本。
func (s *PreviewStore) ListForSession(sessionID string) []PreviewSnapshot {
	sid := normalizeSessionID(sessionID)
	st := s.loadState()
	ids := st.bySess[sid]
	out := make([]PreviewSnapshot, 0, len(ids))
	for _, id := range ids {
		if snap := st.byID[id]; snap != nil {
			out = append(out, *clonePreviewSnapshot(snap))
		}
	}
	return out
}

// UpdateState 校验并持久化快照的 plume.state（<=16 KiB JSON），可选标记 DirtyForModel。
func (s *PreviewStore) UpdateState(id string, raw json.RawMessage, markDirty bool) (PreviewSnapshot, error) {
	norm, err := ValidateStateJSON(raw)
	if err != nil {
		return PreviewSnapshot{}, err
	}
	return s.updateSnapshotByID(id, func(cp *PreviewSnapshot) {
		if !bytes.Equal(cp.State, norm) {
			cp.State = norm
			cp.StateVersion++
			if markDirty {
				cp.DirtyForModel = true
			}
			cp.UpdatedAt = time.Now().UTC()
		}
	})
}

// UpdateTweak 校验并保存快照的 plume.tweak 旋钮栏定义。
func (s *PreviewStore) UpdateTweak(id string, schema TweakSchema) (PreviewSnapshot, error) {
	valid, err := ValidateTweakSchema(schema)
	if err != nil {
		return PreviewSnapshot{}, err
	}
	return s.updateSnapshotByID(id, func(cp *PreviewSnapshot) {
		v := valid
		cp.Tweak = &v
		cp.UpdatedAt = time.Now().UTC()
	})
}

// RecordCheckResult 按 ID 原地合并离屏预检结果，绝不覆盖预检期间由 /__plume_bridge 写入的 Tweak 与 State。
func (s *PreviewStore) RecordCheckResult(id string, checkedOK bool, checkErrs []string, height int) (PreviewSnapshot, error) {
	return s.updateSnapshotByID(id, func(cp *PreviewSnapshot) {
		cp.Checked = true
		cp.CheckedOK = checkedOK
		cp.LastCheckErrors = append([]string(nil), checkErrs...)
		if height > 0 {
			cp.Height = clampPreviewHeight(height)
		}
		cp.UpdatedAt = time.Now().UTC()
	})
}

func (s *PreviewStore) updateSnapshotByID(id string, edit func(cp *PreviewSnapshot)) (PreviewSnapshot, error) {
	targetID := strings.TrimSpace(id)
	var (
		found bool
		out   PreviewSnapshot
	)
	s.mutate(func(next *previewStoreState) bool {
		found = false
		existing := next.byID[targetID]
		if existing == nil {
			return false
		}
		found = true
		cp := clonePreviewSnapshot(existing)
		edit(cp)
		next.byID[targetID] = cp
		out = *clonePreviewSnapshot(cp)
		return true
	})
	if !found {
		return PreviewSnapshot{}, ErrSnapshotNotFound
	}
	persistErr := s.persistSession(out.SessionID)
	s.notifyChange(out.SessionID, out.ID)
	return out, persistErr
}

// DrainDirtyStates 原子取出并清空指定会话中待注入模型的 plume.state 变更列表。
func (s *PreviewStore) DrainDirtyStates(sessionID string) []PreviewStateChangeSummary {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	var changes []PreviewStateChangeSummary
	s.mutate(func(next *previewStoreState) bool {
		changes = changes[:0]
		for _, id := range next.bySess[sid] {
			snap := next.byID[id]
			if snap == nil || !snap.DirtyForModel {
				continue
			}
			changes = append(changes, PreviewStateChangeSummary{
				SnapshotID: snap.ID,
				Title:      snap.Title,
				State:      append(json.RawMessage(nil), snap.State...),
				Version:    snap.StateVersion,
			})
			cp := clonePreviewSnapshot(snap)
			cp.DirtyForModel = false
			next.byID[id] = cp
		}
		return len(changes) > 0
	})
	if len(changes) > 0 {
		_ = s.persistSession(sid)
	}
	return changes
}

// DeleteSession 级联清理指定会话的全部快照内存索引与磁盘文件。
func (s *PreviewStore) DeleteSession(sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	s.mutate(func(next *previewStoreState) bool {
		ids, ok := next.bySess[sid]
		if !ok {
			return false
		}
		delete(next.bySess, sid)
		for _, id := range ids {
			delete(next.byID, id)
		}
		return true
	})
	path := s.sessionFilePath(sid)
	if path == "" {
		return nil
	}
	s.ioSem <- struct{}{}
	defer func() { <-s.ioSem }()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ResolveEntryHTML 读取快照入口 HTML 内容（支持 html/files/本地单 .html 现读盘与 TOCTOU 复核）。
func (s *PreviewStore) ResolveEntryHTML(snap PreviewSnapshot) (string, error) {
	switch snap.SourceKind {
	case SourceHTML:
		return snap.HTML, nil
	case SourceFiles:
		for _, name := range []string{"index.html", "index.htm"} {
			if body, ok := snap.Files[name]; ok {
				return body, nil
			}
		}
		for name, body := range snap.Files {
			lower := strings.ToLower(name)
			if strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm") {
				return body, nil
			}
		}
		return "", ErrInvalidSource
	case SourceLocalPath:
		if strings.TrimSpace(snap.LocalPath) == "" {
			return "", ErrLocalHTMLRejected
		}
		raw, err := RevalidateLocalHTMLFile(snap.LocalPath, s.dataDir, snap.AllowedRoots)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	default:
		return "", ErrInvalidSource
	}
}

func (s *PreviewStore) sessionFilePath(sid string) string {
	if s.dir == "" || sid == "" {
		return ""
	}
	safe := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(sid)
	return filepath.Join(s.dir, safe+".json")
}

func (s *PreviewStore) persistSession(sid string) error {
	path := s.sessionFilePath(sid)
	if path == "" {
		return nil
	}
	s.ioSem <- struct{}{}
	defer func() { <-s.ioSem }()
	st := s.loadState()
	ids := st.bySess[sid]
	payload := persistedPreviewSessionFile{
		SessionID: sid,
		Snapshots: make([]*PreviewSnapshot, 0, len(ids)),
	}
	for _, id := range ids {
		if snap := st.byID[id]; snap != nil {
			payload.Snapshots = append(payload.Snapshots, clonePreviewSnapshot(snap))
		}
	}
	return jsonstore.New(jsonstore.Options[persistedPreviewSessionFile]{Path: path, Indent: true}).Save(payload)
}

func (s *PreviewStore) loadAllFromDisk(dst *previewStoreState) {
	if s.dir == "" {
		return
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, ent.Name()))
		if err != nil {
			continue
		}
		var file persistedPreviewSessionFile
		if json.Unmarshal(raw, &file) != nil {
			continue
		}
		for _, snap := range file.Snapshots {
			if snap == nil || snap.ID == "" {
				continue
			}
			if norm, vErr := ValidateStateJSON(snap.State); vErr == nil {
				snap.State = norm
			}
			cp := clonePreviewSnapshot(snap)
			dst.byID[cp.ID] = cp
			dst.bySess[cp.SessionID] = append(dst.bySess[cp.SessionID], cp.ID)
		}
	}
}

func clonePreviewSnapshot(src *PreviewSnapshot) *PreviewSnapshot {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.Files) > 0 {
		cp.Files = maps.Clone(src.Files)
	}
	if len(src.AllowedRoots) > 0 {
		cp.AllowedRoots = append([]string(nil), src.AllowedRoots...)
	}
	if len(src.LastCheckErrors) > 0 {
		cp.LastCheckErrors = append([]string(nil), src.LastCheckErrors...)
	}
	if len(src.State) > 0 {
		cp.State = append(json.RawMessage(nil), src.State...)
	}
	if src.Tweak != nil {
		t := TweakSchema{Groups: make([]TweakGroup, len(src.Tweak.Groups))}
		for i, g := range src.Tweak.Groups {
			ng := g
			ng.Controls = make([]TweakControl, len(g.Controls))
			for j, c := range g.Controls {
				nc := c
				if len(c.Options) > 0 {
					nc.Options = append([]TweakOption(nil), c.Options...)
				}
				ng.Controls[j] = nc
			}
			t.Groups[i] = ng
		}
		cp.Tweak = &t
	}
	return &cp
}

func newSnapshotID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "prv-" + hex.EncodeToString(b[:])
}
