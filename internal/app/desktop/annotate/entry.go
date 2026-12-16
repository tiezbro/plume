// entry.go 定义 annotate 原子业务包的最小 Host 契约（含主线程独占标注会话）与对外公开入口。
package annotate

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

// Host 定义看图器标注模态浮层所需的最小跨大域回调契约，并持有主线程独占的当前标注会话（零锁、零全局 map）。
type Host struct {
	Signals            *kit.UISignals
	ApplyComposerDraft func(sessionID, text string, appendMode bool, attachPaths []string)
	AttachFallbackPNG  func(sessionID, outName string, raw []byte) error
	PushToast          func(ui.Toast)
	CloseLightbox      func()
	MediaDir           func() string
	SaveFileDialog     func(mygo.SaveDialogOptions) (string, error)
	PostUI             func(func())

	session    *Session
	sessionSig *ui.Signal[*Session]
}

func (h *Host) ensureSignal() *ui.Signal[*Session] {
	if h.sessionSig == nil {
		h.sessionSig = ui.NewSignal(h.session)
	}
	return h.sessionSig
}

func (h *Host) setSession(sess *Session) {
	if h == nil {
		return
	}
	h.session = sess
	if h.sessionSig != nil {
		h.sessionSig.Set(sess)
	}
	if h.Signals != nil {
		h.Signals.Notify(kit.DomainOverlays)
	}
}

func (h *Host) pushToast(toast ui.Toast) {
	if h != nil && h.PushToast != nil {
		h.PushToast(toast)
	}
}

func (h *Host) postUI(fn func()) {
	if fn == nil {
		return
	}
	if h != nil && h.PostUI != nil {
		h.PostUI(fn)
		return
	}
	fn()
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

// Active 返回当前打开的标注会话（未打开或宿主为空时返回 nil）。
func Active(h *Host) *Session {
	if h == nil {
		return nil
	}
	return h.session
}

// HasOpen 报告当前是否存在打开的看图器标注模态层。
func HasOpen(h *Host) bool {
	return Active(h) != nil
}

// Close 关闭当前看图器标注模态层并释放位图引用。
func Close(h *Host) {
	if h == nil {
		return
	}
	h.setSession(nil)
}

// Open 读取目标图片并打开看图器标注模态浮层。
func Open(h *Host, srcPath string, fromBubble bool, sessionID string) {
	openAnnotate(h, srcPath, fromBubble, sessionID)
}

// OpenWithCallback 读取目标图片并打开标注模态浮层，完成时把合成 PNG 直接交回 onAttach 而非回填对话输入框。
func OpenWithCallback(h *Host, srcPath, sessionID string, onAttach func(rawPNG []byte)) {
	openAnnotateWithCallback(h, srcPath, sessionID, onAttach)
}

// CommitInsertToComposer 将当前标注合成导出 PNG，并以「标注图.png」回填至输入框附件。
func CommitInsertToComposer(h *Host, m locales.Messages) error {
	return commitInsertToComposer(h, m)
}

// CommitSaveOriginal 将标注合成 PNG 原子覆盖保存回原文件路径（仅气泡外本地文件）。
func CommitSaveOriginal(h *Host, m locales.Messages) error {
	return commitSaveOriginal(h, m)
}

// CommitSaveAs 导出合成 PNG 并通过系统另存为对话框原子写盘。
func CommitSaveAs(h *Host, m locales.Messages) error {
	return commitSaveAs(h, m)
}

// BuildOverlay 渲染全屏深色标注模态浮层（严禁同时检查 PressedOutside 与 backdrop.Pressed）。
func BuildOverlay(h *Host) {
	buildOverlay(h)
}
