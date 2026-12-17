// markdown_state.go 定义 Markdown 主题键、窗格级回调绑定、工作区文件引用模型及多槽 LRU 解析缓存。
package pane

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

// MdAnimPaletteKey 标识明暗主题过渡期间量化色板的缓存键。
type MdAnimPaletteKey struct {
	Q        float32
	Accent   s.Color
	Contrast float64
	Base     theme.BaseColors
}

// MdThemeKey 标识正文/气泡/思考区 Markdown 主题实例的复用键。
type MdThemeKey struct {
	Palette         theme.Palette
	UiFont          string
	CodeFont        string
	FontSize        float32
	CodeFontSize    float32
	CodeLineHeight  float32
	CodeLightTheme  string
	CodeDarkTheme   string
	InlineCode      codetheme.InlineSpec
	InlineBorder    bool
	LetterSpacingEm float32
	MarkdownProfile markdownstyle.Profile
}

const (
	// FileRefCacheLimit 是单个 (cwd, sessionID) 槽位允许保留的最大文件签解析条目数。
	FileRefCacheLimit = 512
	// FileRefCacheSlotLimit 是 WorkspaceFileRefCache 同时保留的最大 (cwd, sessionID) 槽位数（LRU 淘汰）。
	FileRefCacheSlotLimit = 8
)

type fileRefSlotKey struct {
	cwd       string
	sessionID string
}

type fileRefSlot struct {
	key     fileRefSlotKey
	rev     uint64
	touched int
	entries map[string]WorkspaceFileRef
	stamp   uint64
}

// WorkspaceFileRefCache 在 UI 线程按 (cwd, sessionID) 多槽 LRU 缓存 Markdown 文件签解析结果，
// 消除双分屏同帧交替渲染两个不同会话/工作区时反复清空驱逐缓存的抖动问题。
type WorkspaceFileRefCache struct {
	// Cwd、Rev、SessionID、Touched、Entries 保留最近一次写入/命中槽位的只读镜像，兼容既有诊断与回归测试。
	Cwd       string
	Rev       uint64
	SessionID string
	Touched   int
	Entries   map[string]WorkspaceFileRef

	slots     map[fileRefSlotKey]*fileRefSlot
	clock     uint64
	evictions int
}

// Reset 清空所有槽位与镜像状态。
func (c *WorkspaceFileRefCache) Reset() {
	c.Cwd = ""
	c.Rev = 0
	c.SessionID = ""
	c.Touched = 0
	c.Entries = nil
	c.slots = nil
	c.clock = 0
	c.evictions = 0
}

// ResetForCWD 仅清理与指定工作目录匹配的槽位，避免一个项目的工具改动清掉另一分屏项目的热缓存。
func (c *WorkspaceFileRefCache) ResetForCWD(cwd string) {
	if c.slots != nil {
		for k := range c.slots {
			if k.cwd == cwd {
				delete(c.slots, k)
			}
		}
	}
	if c.Cwd == cwd {
		c.Cwd = ""
		c.Rev = 0
		c.SessionID = ""
		c.Touched = 0
		c.Entries = nil
	}
}

// Lookup 按 (cwd, sessionID) 槽位与 (rev, touched) 一致性签名查询已解析的文件引用。
func (c *WorkspaceFileRefCache) Lookup(cwd string, rev uint64, sessionID string, touched int, raw string) (WorkspaceFileRef, bool) {
	if c.slots == nil {
		return WorkspaceFileRef{}, false
	}
	slot := c.slots[fileRefSlotKey{cwd: cwd, sessionID: sessionID}]
	if slot == nil || slot.entries == nil || slot.rev != rev || slot.touched != touched {
		return WorkspaceFileRef{}, false
	}
	ref, ok := slot.entries[raw]
	if ok {
		c.clock++
		slot.stamp = c.clock
		c.mirror(slot)
	}
	return ref, ok
}

// Store 将文件引用写入对应 (cwd, sessionID) 槽位；槽位满时按 LRU 淘汰最久未用槽位，单槽超 512 仅清空该槽。
func (c *WorkspaceFileRefCache) Store(cwd string, rev uint64, sessionID string, touched int, raw string, ref WorkspaceFileRef) {
	if c.slots == nil {
		c.slots = make(map[fileRefSlotKey]*fileRefSlot, FileRefCacheSlotLimit)
	}
	key := fileRefSlotKey{cwd: cwd, sessionID: sessionID}
	slot := c.slots[key]
	if slot == nil {
		if len(c.slots) >= FileRefCacheSlotLimit {
			c.evictOldestSlot()
		}
		slot = &fileRefSlot{
			key:     key,
			rev:     rev,
			touched: touched,
			entries: make(map[string]WorkspaceFileRef, 32),
		}
		c.slots[key] = slot
	} else if slot.rev != rev || slot.touched != touched || slot.entries == nil {
		slot.rev = rev
		slot.touched = touched
		slot.entries = make(map[string]WorkspaceFileRef, 32)
	}
	if len(slot.entries) >= FileRefCacheLimit {
		clear(slot.entries)
	}
	c.clock++
	slot.stamp = c.clock
	slot.entries[raw] = ref
	c.mirror(slot)
}

// SlotCount 返回当前活跃的 (cwd, sessionID) 缓存槽位数量。
func (c *WorkspaceFileRefCache) SlotCount() int {
	return len(c.slots)
}

// SlotEvictions 返回累计发生的 LRU 槽位淘汰次数。
func (c *WorkspaceFileRefCache) SlotEvictions() int {
	return c.evictions
}

// SlotEntries 返回指定 (cwd, sessionID) 槽位当前缓存的条目数。
func (c *WorkspaceFileRefCache) SlotEntries(cwd, sessionID string) int {
	if c.slots == nil {
		return 0
	}
	slot := c.slots[fileRefSlotKey{cwd: cwd, sessionID: sessionID}]
	if slot == nil {
		return 0
	}
	return len(slot.entries)
}

func (c *WorkspaceFileRefCache) evictOldestSlot() {
	var oldestKey fileRefSlotKey
	var oldestStamp uint64
	found := false
	for k, s := range c.slots {
		if !found || s.stamp < oldestStamp {
			oldestKey = k
			oldestStamp = s.stamp
			found = true
		}
	}
	if found {
		delete(c.slots, oldestKey)
		c.evictions++
	}
}

func (c *WorkspaceFileRefCache) mirror(slot *fileRefSlot) {
	c.Cwd = slot.key.cwd
	c.Rev = slot.rev
	c.SessionID = slot.key.sessionID
	c.Touched = slot.touched
	c.Entries = slot.entries
}

// FileCandidatesMenuState 保存同名模糊文件签被点击后的候选路径浮层状态。
type FileCandidatesMenuState struct {
	PaneID     string
	Raw        string
	Line       int
	Candidates []string
}

// WorkspaceFileRef 描述一条已解析的工作区或本机只读文件链接目标。
type WorkspaceFileRef struct {
	AbsPath    string
	RelPath    string
	Written    string
	Cwd        string
	Line       int
	EndLine    int
	IsDir      bool
	External   bool
	Candidates []string
	Choices    []WorkspacePathMatch
	Ok         bool
}

// WithChoice 将多候选文件引用收敛为指定的单个候选路径。
func (ref WorkspaceFileRef) WithChoice(choice WorkspacePathMatch) WorkspaceFileRef {
	ref.AbsPath = choice.AbsPath
	ref.RelPath = choice.RelPath
	ref.IsDir = choice.Kind == WorkspacePathDir
	ref.Choices = nil
	return ref
}

// WorkspacePathKind 是磁盘上一个路径的类型，文件签按它决定画文件还是文件夹图标。
type WorkspacePathKind int

const (
	WorkspacePathMissing WorkspacePathKind = iota
	WorkspacePathFile
	WorkspacePathDir
)

// WorkspacePathMatch 表示工作区索引命中的单个路径候选。
type WorkspacePathMatch struct {
	AbsPath string
	RelPath string
	Kind    WorkspacePathKind
}

// MdOptionBinding 复用挂载在指定 markdown.Options 上的回调上下文，
// 按窗格/会话独立持有 Cwd、SessionID、PaneID 与 MsgID，避免双分屏同帧渲染互相覆写。
// Ctx 在 UI 线程通过 ui.Current() 捕获（替代 0.x ui.Services），供链接回调与后台工作区索引通过 Post 回推 UI 线程。
type MdOptionBinding struct {
	Bound        bool
	P            theme.Palette
	Cwd          string
	SessionID    string
	PaneID       string
	ChildMode    bool
	MsgID        int
	Msgs         locales.Messages
	Ctx          *ui.Context
	Opts         *markdown.Options
	OpenImageFn  func(markdown.ImageInfo)
	LoadImageDir string
	LoadImageFn  func(url string) (ui.ImageSource, error)
}

// PaneMarkdownState 封装单个聊天窗格独立持有的正文/气泡/思考区 Markdown 选项与回调绑定。
type PaneMarkdownState struct {
	Md             markdown.Options
	BubbleMD       markdown.Options
	ThinkingMD     markdown.Options
	MdBind         MdOptionBinding
	BubbleMDBind   MdOptionBinding
	ThinkingMDBind MdOptionBinding
}
