// entry.go 定义 media 原子业务包的控制器视图壳与对外公开入口。
package media

import (
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

type view struct {
	rt                   *state.Runtime
	signals              *kit.UISignals
	composer             *state.ComposerUIState
	dataDir              string
	draft                *state.SessionView
	views                func() map[string]*state.SessionView
	currentSessionCWD    func() string
	currentProject       func() *project.Project
	currentView          func() *state.SessionView
	visitDraftMediaPaths func(func(string))
	openMarkdownLocal    func(paneID, baseDir, mdText, clickedDest, clickedAlt string)
}

func newView(a *state.App) *view {
	if a == nil {
		return &view{}
	}
	return &view{
		rt:                   a.RT,
		signals:              &a.Signals,
		composer:             &a.Composer,
		dataDir:              a.DataDir,
		draft:                a.Draft,
		views:                func() map[string]*state.SessionView { return a.Views },
		currentSessionCWD:    a.CurrentSessionCWD,
		currentProject:       func() *project.Project { return a.ProjectForSession(a.CurrentID) },
		currentView:          a.CurrentView,
		visitDraftMediaPaths: a.VisitDraftMediaPaths,
		openMarkdownLocal: func(paneID, baseDir, mdText, clickedDest, clickedAlt string) {
			OpenMarkdownLocalImageLightbox(a, paneID, baseDir, mdText, clickedDest, clickedAlt)
		},
	}
}

// FinishMediaBitmapLoad 将后台解码完成的媒体位图写回缓存并刷新界面。
func FinishMediaBitmapLoad(a *state.App, key string, bmp *ui.Bitmap, err error) {
	newView(a).finishMediaBitmapLoad(key, bmp, err)
}

func ForgetSessionScratchAsync(a *state.App, ids ...string) {
	newView(a).forgetSessionScratchAsync(ids...)
}

func GarbageCollectMediaAsync(a *state.App) {
	newView(a).garbageCollectMediaAsync()
}

func LoadFileAttachment(a *state.App, path string) (state.PendingAttachment, error) {
	return newView(a).loadFileAttachment(path)
}

func MediaBitmapState(a *state.App, relOrAbs string) (bmp *ui.Bitmap, loading bool) {
	return newView(a).mediaBitmapState(relOrAbs)
}

func MediaDir(a *state.App) string {
	return newView(a).mediaDir()
}

func MediaThumbBitmapState(a *state.App, relPath string, maxSide int) (bmp *ui.Bitmap, loading bool) {
	return newView(a).mediaThumbBitmapState(relPath, maxSide)
}

// OpenMarkdownImageLightbox 打开目标会话与窗格中点击的回复本地图片灯箱，收集同消息多图支持左右翻阅。
func OpenMarkdownImageLightbox(a *state.App, sessionID, paneID, cwd string, msgID int, clickedDest, clickedAlt string) {
	newView(a).openMarkdownImageLightbox(sessionID, paneID, cwd, msgID, clickedDest, clickedAlt)
}

func PruneOrphanScratchAsync(a *state.App) {
	newView(a).pruneOrphanScratchAsync()
}

func SaveImageAttachment(a *state.App, name string, raw []byte, mediaType string) (state.PendingAttachment, error) {
	return newView(a).saveImageAttachment(name, raw, mediaType)
}

// CopyMediaImageToClipboard 读取 session-media 中的图片并写入系统剪贴板。
func CopyMediaImageToClipboard(a *state.App, cb ui.Clipboard, relPath string) error {
	return newView(a).copyMediaImageToClipboard(cb, relPath)
}

// BuildMessageClipboardData 为含图消息构造多格式剪贴板数据（纯单图 PNG / 纯多图 FileList+PNG / 图文混排 Text+HTML+私有载荷）。
func BuildMessageClipboardData(
	a *state.App,
	spoken string,
	images []llm.Content,
	fileRefs []llm.FileAttachment,
	rawText string,
	msgs locales.Messages,
) (transfer.Data, bool) {
	return newView(a).buildMessageClipboardData(spoken, images, fileRefs, rawText, msgs)
}

// DecodeClipboardMessage 解析系统剪贴板中的 Plume 图文消息私有载荷并还原安全有效的待发图片附件。
func DecodeClipboardMessage(a *state.App, data transfer.Data) (text string, atts []state.PendingAttachment, oldLabels []string, ok bool) {
	return newView(a).decodeClipboardMessage(data)
}
