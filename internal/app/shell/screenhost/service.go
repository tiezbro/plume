// Package screenhost 为外部插件提供通用的无状态原生桌面交互宿主原语：
// 全局快捷键（global.shortcut）、全屏交互式选区/取色/标注采集与居中确认浮卡（screen.capture）、
// 桌面无边框置顶贴图窗口（screen.pin）、受控剪贴板写入（clipboard.write）及用户授权目录导出（files.export）。
//
// service.go 定义 Service 结构体、窗口适配句柄、权限检测、居中穿透确认浮卡与按插件生命周期清理。
package screenhost

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/platform/screencap"
	"plume/internal/plugin/runtime/capext"
)

var _ capext.DesktopOps = (*Service)(nil)

// WindowHandle 抽象截屏覆盖窗、确认浮卡与贴图窗句柄，生产由 *mygo.Window 满足，单测可注入轻替身。
type WindowHandle interface {
	Close()
	Focus()
	OnClosed(fn func()) func()
}

// WindowFactory 抽象窗口创建函数，默认走 mygo.NewWindow。
type WindowFactory func(opts mygo.WindowOptions) WindowHandle

// HotkeyBinder 抽象底层全局热键注册器（生产默认走 mygo.GlobalShortcut，单测可注入替身）。
type HotkeyBinder interface {
	Register(accelerator string, fn func()) error
	Unregister(accelerator string)
}

// Config 配置通用 screenhost 服务对主壳层与平台能力的显式回调依赖。
type Config struct {
	DataDir             string
	LifeCtx             func() context.Context
	PostUI              func(fn func())
	ReduceMotion        func() bool
	UsePointerCursor    func() bool
	SaveMedia           func(ctx context.Context, mime string, data []byte) (string, error)
	ReadMedia           func(ctx context.Context, mediaRef string) (string, []byte, error)
	WriteClipboardText  func(text string)
	WriteClipboardImage func(png []byte) error
	OnShortcutTriggered func(pluginID string, ev pluginapi.ShortcutTriggeredEvent)
	// IssueGesture 由宿主单源手势登记表签发一次性手势令牌（未注入时返回空串，绝不伪造本地假令牌）。
	IssueGesture func(pluginID, actionID string) string

	// 以下为可选测试钩子，留空时走生产平台实现。
	HotkeyBinder        HotkeyBinder
	WindowFactory       WindowFactory
	CaptureScreenFn     func(ctx context.Context) (*screencap.CaptureResult, error)
	PermissionAllowedFn func() bool
	PermissionGuideFn   func(ctx context.Context) bool
}

type windowHandleRef struct {
	win WindowHandle
}

type pinEntry struct {
	pluginID string
	win      WindowHandle
}

// Service 实现 capext.DesktopOps，向外部插件提供无状态原生屏幕采集、贴图、全局热键、剪贴板与授权导出服务。
type Service struct {
	cfg Config

	// shortcutMu 仅短持保护内存快捷键映射表，绝不跨 HotkeyBinder 或 PostUI 调用持有。
	shortcutMu    sync.RWMutex
	shortcuts     map[shortcutKey]*shortcutEntry
	boundByAcc    map[string]shortcutKey
	suspended     atomic.Bool
	whenReadyOnce sync.Once

	// exportMu 串行化授权导出目录的懒加载、候选深拷贝、原子写盘与内存提交。
	exportMu     sync.Mutex
	exportDirs   map[string][]string
	exportLoaded bool

	capturing     atomic.Bool
	activeCapture atomic.Pointer[captureSession]
	captureWin    atomic.Pointer[windowHandleRef]
	toastWin      atomic.Pointer[windowHandleRef]
	guideRunning  atomic.Bool

	pinSeq     atomic.Uint64
	gestureSeq atomic.Uint64
	pinWins    sync.Map // string -> pinEntry
}

// New 构造通用 screenhost 服务实例。
func New(cfg Config) *Service {
	if cfg.HotkeyBinder == nil {
		cfg.HotkeyBinder = mygoHotkeyBinder{}
	}
	if cfg.WindowFactory == nil {
		cfg.WindowFactory = defaultWindowFactory
	}
	return &Service{
		cfg:        cfg,
		shortcuts:  make(map[shortcutKey]*shortcutEntry),
		boundByAcc: make(map[string]shortcutKey),
		exportDirs: make(map[string][]string),
	}
}

// ClosePlugin 回收指定插件占用的全部全局热键、贴图窗口及活跃采集覆盖窗（插件停用或退出时调用）。
func (s *Service) ClosePlugin(pluginID string) {
	if s == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return
	}
	s.unregisterPluginShortcuts(pid)
	_ = s.CloseAllPins(context.Background(), pid)
	if sess := s.activeCapture.Load(); sess != nil && sess.ownerPlugin == pid {
		s.postUI(func() {
			if cur := s.activeCapture.Load(); cur == sess {
				s.closeCaptureWindow(captureOutcome{action: "cancel"})
			}
		})
	}
}

// CloseAll 在宿主退出前统一释放全部全局热键、采集覆盖窗、确认浮卡与贴图窗口。
func (s *Service) CloseAll() {
	if s == nil {
		return
	}
	s.unregisterAllShortcuts()
	s.closeCaptureWindow(captureOutcome{action: "cancel"})
	if old := s.toastWin.Swap(nil); old != nil && old.win != nil {
		old.win.Close()
	}
	s.closeAllPinsAny()
}

// ScreenPermissionCheck 检查当前操作系统是否已授予屏幕录制权限。
func (s *Service) ScreenPermissionCheck(_ context.Context) (capext.ScreenPermission, error) {
	if s == nil {
		return capext.ScreenPermission{}, pluginapi.NewError(pluginapi.CodeProcessExited, "screenhost unavailable")
	}
	return capext.ScreenPermission{
		Granted:  s.isPermissionAllowed(),
		Platform: runtime.GOOS,
	}, nil
}

// ScreenPermissionGuide 打开系统录屏权限设置引导并返回当前授权状态。
func (s *Service) ScreenPermissionGuide(ctx context.Context) (capext.ScreenPermission, error) {
	if s == nil {
		return capext.ScreenPermission{}, pluginapi.NewError(pluginapi.CodeProcessExited, "screenhost unavailable")
	}
	if s.cfg.PermissionGuideFn != nil {
		return capext.ScreenPermission{
			Granted:  s.cfg.PermissionGuideFn(ctx),
			Platform: runtime.GOOS,
		}, nil
	}
	if runtime.GOOS != "darwin" {
		return capext.ScreenPermission{Granted: true, Platform: runtime.GOOS}, nil
	}
	if s.guideRunning.CompareAndSwap(false, true) {
		go func() {
			defer s.guideRunning.Store(false)
			gctx, cancel := context.WithTimeout(s.lifeContext(), 2*time.Minute)
			defer cancel()
			_, _ = permissionflow.Guide(gctx, permissionflow.ScreenRecording, permissionflow.GuideOptions{Name: "Plume"})
		}()
	}
	return capext.ScreenPermission{
		Granted:  permissionflow.Allowed(permissionflow.ScreenRecording),
		Platform: runtime.GOOS,
	}, nil
}

// ShowOverlayToast 在桌面居中短暂展示穿透毛玻璃确认卡片（不阻塞调用方，不抢占焦点）。
func (s *Service) ShowOverlayToast(_ context.Context, req capext.OverlayToastRequest) error {
	if s == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "screenhost unavailable")
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "overlay toast requires title")
	}
	hold := time.Duration(req.DurationMs) * time.Millisecond
	if hold <= 0 {
		hold = 900 * time.Millisecond
	}
	if hold < 300*time.Millisecond {
		hold = 300 * time.Millisecond
	}
	if hold > 6*time.Second {
		hold = 6 * time.Second
	}
	toast := &overlayToast{
		text:   title,
		detail: strings.TrimSpace(req.Subtitle),
		failed: strings.EqualFold(strings.TrimSpace(req.Icon), "error") || strings.EqualFold(strings.TrimSpace(req.Icon), "warning"),
	}
	s.postUI(func() { s.openOverlayToastWindow(toast, hold) })
	return nil
}

func (s *Service) isPermissionAllowed() bool {
	if s.cfg.PermissionAllowedFn != nil {
		return s.cfg.PermissionAllowedFn()
	}
	if runtime.GOOS != "darwin" || isTestBinary() {
		return true
	}
	return permissionflow.Allowed(permissionflow.ScreenRecording)
}

func isTestBinary() bool {
	return os.Getenv("GO_TEST") != "" || strings.HasSuffix(filepath.Base(os.Args[0]), ".test")
}

func (s *Service) lifeContext() context.Context {
	if s != nil && s.cfg.LifeCtx != nil {
		if ctx := s.cfg.LifeCtx(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func (s *Service) postUI(fn func()) {
	if fn == nil {
		return
	}
	if s != nil && s.cfg.PostUI != nil {
		s.cfg.PostUI(fn)
		return
	}
	fn()
}

// runOnMain 供后台协程经 PostUI 在 UI 主线程同步执行 fn 并等待完成；无头单测（PostUI == nil）时同步内联执行。
// 因为插件 RPC 后台协程触发的快捷键注册/注销会调用 mygo.GlobalShortcut（内部同步切主线程），
// 经此入口把热键操作统一序列化到主线程并遵循 ctx/lifeCtx 取消，避免取消后迟发执行或数据竞态。
func (s *Service) runOnMain(ctx context.Context, fn func()) error {
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	lifeCtx := s.lifeContext()
	if err := lifeCtx.Err(); err != nil {
		return err
	}
	if s == nil || s.cfg.PostUI == nil {
		fn()
		return nil
	}
	done := make(chan struct{}, 1)
	var execState atomic.Int32 // 0=pending, 1=running, 2=canceled
	s.cfg.PostUI(func() {
		if !execState.CompareAndSwap(0, 1) {
			return
		}
		defer func() { done <- struct{}{} }()
		fn()
	})
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		if execState.CompareAndSwap(0, 2) {
			return ctx.Err()
		}
		<-done
		return nil
	case <-lifeCtx.Done():
		if execState.CompareAndSwap(0, 2) {
			return lifeCtx.Err()
		}
		<-done
		return nil
	}
}

func (s *Service) reduceMotion() bool {
	if s != nil && s.cfg.ReduceMotion != nil {
		return s.cfg.ReduceMotion()
	}
	return ui.Current().Preferences().ReduceMotion
}

// issueGesture 委托宿主单源手势签发器为插件生成一次性手势令牌；未配置时返回空串。
func (s *Service) issueGesture(pluginID, actionID string) string {
	if s == nil || s.cfg.IssueGesture == nil {
		return ""
	}
	return strings.TrimSpace(s.cfg.IssueGesture(pluginID, actionID))
}
