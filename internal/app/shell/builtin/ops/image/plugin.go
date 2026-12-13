// Package image 实现 plume.image（AI 生图与画廊）内置插件的 L3 原生宿主适配：
// 提供 image_generate 工具、对话流生图卡（流光占位/悬停动作/右键5项/错误卡）、
// 活动栏「画廊」页（按天非子会话汇总、衍生谱系、页内改图回送、停轮、跳回定位闪烁）及会话删除事件订阅。
// plugin.go 定义 Plugin 生命周期、AgentContributor 与 SessionEventSubscriber。
package image

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	imgclient "plume/internal/core/llm/images"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/icons"
)

const (
	imagePluginPriority = 55
	galleryRailPageID   = "gallery"
)

var (
	_ stateplugins.BuiltinPlugin              = (*Plugin)(nil)
	_ stateplugins.Prioritized                = (*Plugin)(nil)
	_ stateplugins.AgentContributor           = (*Plugin)(nil)
	_ stateplugins.ChatCardContributor        = (*Plugin)(nil)
	_ stateplugins.RailPageContributor        = (*Plugin)(nil)
	_ stateplugins.RailPageOverlayContributor = (*Plugin)(nil)
	_ stateplugins.SessionEventSubscriber     = (*Plugin)(nil)
)

type hostConfigSnapshot struct {
	ready          bool
	imageModel     string
	providers      []llm.ProviderConfig
	gatewayBaseURL string
	gatewayAPIKey  string
	sessions       map[string]domain.SessionMeta
}

// Host 定义 AI 生图与画廊插件对主壳层的显式回调依赖。
type Host struct {
	AllDisplayProviders           func() []llm.ProviderConfig
	ApplyComposerDraft            func(sessionID, text string, appendMode bool, attachPaths []string)
	AttachFilePaths               func(paths []string)
	CopyImageToClipboard          func(path string) error
	HasAnnotateOpen               func() bool
	MediaBitmapState              func(path string) (*ui.Bitmap, bool)
	MediaThumbBitmapState         func(path string, maxSide int) (*ui.Bitmap, bool)
	OpenAnnotateWithCallback      func(srcPath, sessionID string, onAttach func(rawPNG []byte))
	OpenFilePreview               func(path string)
	OpenSession                   func(sessionID string)
	RevealPath                    func(path string)
	SendMessageToViewWithDelivery func(
		v *state.SessionView, allowCreate bool, raw string,
		atts []state.PendingAttachment, qs []state.DraftQuote,
		deliver commands.Delivery, later bool,
	)
	StopSession func(sessionID string)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type imageRuntime struct {
	host stateplugins.HostContext
	tool *domain.Tool
}

// Plugin 是 plume.image 内置插件的 L3 宿主适配器。
type Plugin struct {
	app       *state.App
	shellHost *Host
	client    *imgclient.Client

	rt        atomic.Pointer[imageRuntime]
	store     atomic.Pointer[domain.Store]
	hostSnap  atomic.Pointer[hostConfigSnapshot]
	running   sync.Map // sessionID -> struct{}
	enabled   atomic.Bool
	uiMounted atomic.Bool

	// 以下为 UI 主线程独占状态（零锁）。
	galleryScroll     *ui.ScrollState
	detailScroll      *ui.ScrollState
	searchQuery       string
	searchEl          ui.Element
	openMedia         string
	pendingDetailBack bool
	panelWidth        float32
	panelResizer      layout.EdgeResizerState
	detailBackEl      ui.Element
	detailMotion      galleryDetailMotion
	editDraft         string
	editEl            ui.Element
	markedPNG         []byte
	markedBmp         *ui.Bitmap
	awaitEditFrom     string
	awaitEditSince    time.Time
	flashCallID       string
	flashMedia        string
	flashUntil        time.Time
	scrolledCall      string

	// MyGo 1.0 响应式信号（仅 UI 主线程读写）。
	uiRev, markedRev, runningRev, motionRev           *ui.Signal[uint64]
	searchQuerySig, openMediaSig                      *ui.Signal[string]
	editDraftSig                                      *ui.Signal[string]
	panelWidthSig                                     *ui.Signal[float32]
	copiedPromptSig, closingDetailSig, editFocusedSig *ui.Signal[bool]
	motionLoop                                        *ui.FrameLoop
}

// New 构造绑定指定应用状态内核的 AI 生图与画廊内置插件实例。
func New(a *state.App, h *Host) *Plugin {
	return &Plugin{
		app:       a,
		shellHost: h.orEmpty(),
		client:    imgclient.NewClient(nil),
	}
}

// Manifest 声明 plume.image 的保留 ID、双语文案、工作流分类与图标。
func (p *Plugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             domain.PluginID,
		Version:        "1.0.0",
		Name:           func(m locales.Messages) string { return m.ImgGenPluginName() },
		Desc:           func(m locales.Messages) string { return m.ImgGenPluginDesc() },
		Category:       stateplugins.CategoryWorkflow,
		Icon:           icons.FileImage,
		DefaultEnabled: true,
		CanDisable:     true,
		Capabilities:   []string{"agent.tool", "chat.card", "rail.page"},
	}
}

// Priority 返回插件贡献派发优先级。
func (p *Plugin) Priority() int { return imagePluginPriority }

// Activate 激活生图与画廊插件：打开持久化谱系索引并构建 image_generate 原生工具。
func (p *Plugin) Activate(ctx stateplugins.HostContext) error {
	dataDir := p.resolveDataDir(ctx)
	st, err := domain.NewStore(dataDir)
	if err != nil {
		return err
	}
	cli := p.client
	if cli == nil {
		cli = imgclient.NewClient(nil)
		p.client = cli
	}
	tool := domain.NewTool(domain.ToolHost{
		DataDir:        dataDir,
		Store:          st,
		Client:         cli,
		ResolveModel:   p.resolveModelEndpoint,
		SessionMetaFor: p.sessionMetaFor,
		OnSaved: func([]domain.Record) {
			p.requestRepaint()
		},
	})
	p.store.Store(st)
	p.rt.Store(&imageRuntime{host: ctx, tool: tool})
	p.syncHostSnapshotOnUI()
	p.enabled.Store(true)
	p.requestRepaint()
	return nil
}

// Deactivate 停用插件并清理瞬态 UI 状态。
func (p *Plugin) Deactivate(context.Context) error {
	p.enabled.Store(false)
	p.uiMounted.Store(false)
	old := p.rt.Swap(nil)
	p.hostSnap.Store(nil)
	p.running.Range(func(k, _ any) bool {
		p.running.Delete(k)
		return true
	})

	p.openMedia = ""
	p.detailMotion.reset()
	p.pendingDetailBack = false
	p.searchQuery = ""
	p.editDraft = ""
	p.clearDetailTransient()
	p.awaitEditFrom = ""
	p.awaitEditSince = time.Time{}
	p.flashCallID = ""
	p.flashMedia = ""
	if p.motionLoop != nil {
		p.motionLoop.Stop()
		p.motionLoop = nil
	}

	if p.app != nil && p.app.MainWindow().ActivePluginRailPage == galleryRailPageID {
		p.app.MainWindow().ActivePluginRailPage = ""
	}
	if old != nil && old.host != nil {
		old.host.RequestRepaint()
	}
	return nil
}

// Store 返回当前画廊谱系存储句柄（未 Activate 时按 DataDir 惰性打开）。
func (p *Plugin) Store() *domain.Store {
	if p == nil {
		return nil
	}
	if st := p.store.Load(); st != nil {
		return st
	}
	loaded, err := domain.NewStore(p.resolveDataDir(nil))
	if err != nil {
		return nil
	}
	if p.store.CompareAndSwap(nil, loaded) {
		return loaded
	}
	return p.store.Load()
}

// AgentTools 向核心 Agent 注册 image_generate 工具。
func (p *Plugin) AgentTools() []agent.Tool {
	if p == nil || !p.enabled.Load() {
		return nil
	}
	rt := p.rt.Load()
	if rt == nil || rt.tool == nil {
		return nil
	}
	return []agent.Tool{rt.tool}
}

// AgentHooks 返回空列表（生图插件无需额外循环钩子）。
func (p *Plugin) AgentHooks() []agent.Hook { return nil }

// AllowToolForSession 允许所有会话调用 image_generate。
func (p *Plugin) AllowToolForSession(string, string) bool {
	return p != nil && p.enabled.Load()
}

// OnSessionEvent 跟踪会话运行态并在会话删除时自动清理对应画廊索引记录。
func (p *Plugin) OnSessionEvent(ev stateplugins.SessionEvent) {
	if p == nil || !p.enabled.Load() || strings.TrimSpace(ev.SessionID) == "" {
		return
	}
	p.syncHostSnapshotOnUI()
	sid := strings.TrimSpace(ev.SessionID)
	switch ev.Kind {
	case stateplugins.EventTurnStarted:
		p.running.Store(sid, struct{}{})
		p.dispatchUI(p.bumpRunning)
		p.requestRepaint()
	case stateplugins.EventTurnFinished:
		p.running.Delete(sid)
		p.dispatchUI(p.bumpRunning)
		p.requestRepaint()
	case stateplugins.EventSessionDeleted:
		p.running.Delete(sid)
		if st := p.Store(); st != nil {
			_, _ = st.DeleteBySession(sid)
		}
		p.dispatchUI(func() {
			if p.openMedia != "" {
				if st := p.Store(); st != nil {
					idx := domain.IndexRecords(st.ListTopLevelRecords())
					if _, ok := idx.ByMedia[p.openMedia]; !ok {
						p.closeGalleryDetail()
					}
				}
			}
			p.bumpRunning()
		})
		p.requestRepaint()
	}
}

func (p *Plugin) isSessionRunning(sessionID string) bool {
	if sid := strings.TrimSpace(sessionID); sid != "" {
		if _, on := p.running.Load(sid); on {
			return true
		}
		if p.app != nil && p.app.Views != nil {
			if v := p.app.Views[sid]; v != nil && v.Cancel != nil {
				return true
			}
		}
	}
	return false
}

func (p *Plugin) resolveDataDir(ctx stateplugins.HostContext) string {
	if ctx != nil && strings.TrimSpace(ctx.DataDir()) != "" {
		return ctx.DataDir()
	}
	if p.app != nil {
		return p.app.DataDir
	}
	return ""
}

// syncHostSnapshotOnUI 仅在 UI 主线程抓取生图所需的配置、供应商与会话元数据只读快照，
// 彻底避免 Tool.Execute 后台 goroutine 无锁读 p.app 引发 Data Race。
func (p *Plugin) syncHostSnapshotOnUI() {
	if p == nil || p.app == nil {
		return
	}
	var all []llm.ProviderConfig
	if p.shellHost.AllDisplayProviders != nil {
		all = p.shellHost.AllDisplayProviders()
	} else {
		all = make([]llm.ProviderConfig, 0, len(p.app.Providers)+len(p.app.ChatgptProviders))
		all = append(all, p.app.Providers...)
		all = append(all, p.app.ChatgptProviders...)
	}
	sessMap := make(map[string]domain.SessionMeta, len(p.app.Sessions))
	for _, s := range p.app.Sessions {
		projName := ""
		if s.ProjectID != "" {
			if proj, _ := p.app.FindProject(s.ProjectID); proj != nil {
				projName = proj.Name
			}
		}
		sessMap[s.ID] = domain.SessionMeta{Title: s.Title, ProjectName: projName, ParentID: s.ParentID()}
	}
	snap := &hostConfigSnapshot{
		ready:          true,
		imageModel:     strings.TrimSpace(p.app.Prefs.ImageModel),
		providers:      cloneProviderConfigs(all),
		gatewayBaseURL: strings.TrimSpace(p.app.Gateway.BaseURL),
		gatewayAPIKey:  p.app.Gateway.APIKey,
		sessions:       sessMap,
	}
	p.hostSnap.Store(snap)
}

func (p *Plugin) readHostSnapshot() hostConfigSnapshot {
	if snap := p.hostSnap.Load(); snap != nil {
		return *snap
	}
	return hostConfigSnapshot{}
}

func (p *Plugin) sampleHostSnapshot(ctx context.Context) hostConfigSnapshot {
	if p == nil || p.app == nil {
		return hostConfigSnapshot{}
	}
	if p.app.RT != nil {
		base := ctx
		if base == nil {
			base = context.Background()
		}
		tCtx, cancel := context.WithTimeout(base, 250*time.Millisecond)
		defer cancel()
		_ = p.app.RT.CallUI(tCtx, func() {
			p.syncHostSnapshotOnUI()
		})
		return p.readHostSnapshot()
	}
	snap := p.readHostSnapshot()
	if !snap.ready {
		p.syncHostSnapshotOnUI()
		snap = p.readHostSnapshot()
	}
	return snap
}

func (p *Plugin) sessionMetaFor(sessionID string) domain.SessionMeta {
	if p == nil || p.app == nil || strings.TrimSpace(sessionID) == "" {
		return domain.SessionMeta{}
	}
	snap := p.readHostSnapshot()
	if snap.ready {
		if meta, ok := snap.sessions[sessionID]; ok {
			return meta
		}
	}
	snap = p.sampleHostSnapshot(nil)
	if meta, ok := snap.sessions[sessionID]; ok {
		return meta
	}
	return domain.SessionMeta{}
}
