// entry.go 定义 transcript/cards 原子业务包的最小 Host 契约。
package cards

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	stateplugins "plume/internal/app/state/extensions/plugins"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// Host 定义交付卡片、工具媒体条、协作跳转与待办卡片所需的最小跨大域回调契约。
type Host struct {
	BuildMarkdown               func(key, text, docDir string)
	CarryOnSession              func(sessionID, prompt string)
	ContinueCurrent             func()
	ContinueSession             func(sessionID string)
	MediaThumbBitmapState       func(relPath string, maxSide int) (bmp *ui.Bitmap, loading bool)
	MediaInlineThumbBitmapState func(relOrAbsPath, dataB64, mediaType string, maxSide int) (ui.ImageSource, bool)
	OpenFilePreview             func(filePath string)
	OpenPlanPanel               func(sessionID, reqID, title, filePath, md string)
	OpenReviewPanel             func(sessionID, cwd, turnKey, title, singleFile string, sum filechanges.Summary)
	SyncDeliveryReviewSummary   func(sessionID, turnKey string, sum filechanges.Summary, undoing bool)
	OpenSession                 func(sessionID string)
	PlumeEditorTheme            func(p theme.Palette, bg s.Color) *editor.Theme
	RequestDeliveryUndo         func(sessionID, cwd, turnKey, singlePath string, changeIDs []string)
	ResolvePlanApproval         func(id string, reply statewf.PlanReply)
	RetryTurnFromTodo           func(paneID, sessionID string)
	StopCurrent                 func()
	StopSession                 func(sessionID string)
	MatchToolCard               func(stateplugins.ToolCardReq) bool
	BuildToolCard               func(locales.Messages, stateplugins.ToolCardReq)
	MatchDeliveryRow            func(stateplugins.DeliveryRowReq) bool
	BuildDeliveryRow            func(locales.Messages, stateplugins.DeliveryRowReq)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}
