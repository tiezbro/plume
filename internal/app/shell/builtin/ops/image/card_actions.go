// card_actions.go 实现对话流生图卡片专属交互：多图灯箱、悬停直达标注与血缘回传、
// 右键 5 项（在新标签页打开 / 添加到聊天 / 复制 / 在文件管理器显示 / 下载副本）。
package image

import (
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (p *Plugin) fullMediaPath(mediaPath string) string {
	base := filepath.Base(strings.TrimSpace(mediaPath))
	if base == "" || base == "." {
		return ""
	}
	dir := domain.MediaDir(p.resolveDataDir(nil))
	if dir == "" {
		return base
	}
	return filepath.Join(dir, base)
}

func cardRevealMenuLabel(m locales.Messages) string {
	switch runtime.GOOS {
	case "darwin":
		return m.ImgGenMenuRevealFinder()
	case "windows":
		return m.ImgGenMenuRevealExplorer()
	default:
		return m.ImgGenMenuRevealOther()
	}
}

// openCardLightbox 将本次调用的全部图片一并送入全屏灯箱（支持多图翻页与灯箱内标注回传血缘）。
func (p *Plugin) openCardLightbox(m locales.Messages, recs []domain.Record, index int) {
	p.openCardLightboxFor("", m, recs, index, ui.Rect{}, 0)
}

func (p *Plugin) openCardLightboxFrom(m locales.Messages, recs []domain.Record, index int, originRect ui.Rect, originRadius float32) {
	p.openCardLightboxFor("", m, recs, index, originRect, originRadius)
}

// openCardLightboxFor 按触发窗格归属打开生图卡片多图灯箱（独立会话窗内自动归属独立窗，不串弹到主窗）。
func (p *Plugin) openCardLightboxFor(paneID string, m locales.Messages, recs []domain.Record, index int, originRect ui.Rect, originRadius float32) {
	if p.app == nil || len(recs) == 0 {
		return
	}
	if index < 0 || index >= len(recs) {
		index = 0
	}
	imgs := make([]state.LightboxImage, 0, len(recs))
	for _, item := range recs {
		rec := item
		if strings.TrimSpace(rec.MediaPath) == "" {
			continue
		}
		title := strings.TrimSpace(rec.Prompt)
		if title == "" {
			title = filepath.Base(rec.MediaPath)
		}
		imgs = append(imgs, state.LightboxImage{
			Title:      title,
			Path:       rec.MediaPath,
			FromBubble: true,
			OnAttach: func(rawPNG []byte) {
				p.attachAnnotatedCardImage(m, rec, rawPNG)
			},
		})
	}
	if len(imgs) == 0 {
		return
	}
	if index >= len(imgs) {
		index = 0
	}
	imgs[index].OriginRect = originRect
	imgs[index].OriginRadius = originRadius
	targetPane := strings.TrimSpace(paneID)
	if targetPane == "" {
		targetPane = p.app.WindowPopoutPaneID()
	}
	p.app.OpenImageLightboxFor(targetPane, imgs, index)
}

// editCardImageWithAnnotate 点击卡片悬停「编辑」时直达原图标注浮层；标注完成后回填来源会话输入框并建立谱系。
func (p *Plugin) editCardImageWithAnnotate(m locales.Messages, rec domain.Record) {
	if p.app == nil || strings.TrimSpace(rec.MediaPath) == "" {
		return
	}
	full := p.fullMediaPath(rec.MediaPath)
	if p.shellHost.OpenAnnotateWithCallback != nil {
		targetRec := rec
		p.shellHost.OpenAnnotateWithCallback(full, rec.SessionID, func(rawPNG []byte) {
			p.attachAnnotatedCardImage(m, targetRec, rawPNG)
		})
		return
	}
	// 无标注弹窗接线时安全降级为将原图附加到来源会话输入框（不覆盖用户已有草稿）。
	p.addCardImageToChat(m, rec)
}

// attachAnnotatedCardImage 将标注导出的 PNG 内容寻址存盘、登记 given 血缘节点，并附加到来源会话输入框。
func (p *Plugin) attachAnnotatedCardImage(m locales.Messages, origin domain.Record, rawPNG []byte) {
	if p.app == nil || len(rawPNG) == 0 {
		return
	}
	dataDir := p.resolveDataDir(nil)
	savedName, w, h, mimeType, err := domain.SaveContentAddressed(dataDir, rawPNG, "image/png")
	if err != nil {
		p.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	if st := p.Store(); st != nil {
		_ = st.EnsureGiven(domain.Record{
			Kind:            domain.RecordKindGiven,
			SessionID:       origin.SessionID,
			ParentSessionID: origin.ParentSessionID,
			SessionTitle:    origin.SessionTitle,
			MediaPath:       savedName,
			MediaType:       mimeType,
			Width:           w,
			Height:          h,
			FromMedia:       origin.MediaPath,
			CreatedAt:       time.Now(),
		})
	}
	p.attachPathToSessionComposer(m, origin.SessionID, p.fullMediaPath(savedName))
}

// addCardImageToChat 将生图原图附加到所属会话输入框（保护用户已有草稿，绝不覆写）。
func (p *Plugin) addCardImageToChat(m locales.Messages, rec domain.Record) {
	if p.app == nil || strings.TrimSpace(rec.MediaPath) == "" {
		return
	}
	p.attachPathToSessionComposer(m, rec.SessionID, p.fullMediaPath(rec.MediaPath))
}

func (p *Plugin) attachPathToSessionComposer(m locales.Messages, sessionID, fullPath string) {
	if p.app == nil || strings.TrimSpace(fullPath) == "" {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid != "" {
		p.app.MainWindow().ActivePluginRailPage = ""
		if p.shellHost.OpenSession != nil {
			p.shellHost.OpenSession(sid)
		}
	}
	if p.shellHost.ApplyComposerDraft != nil {
		p.shellHost.ApplyComposerDraft(sid, "", true, []string{fullPath})
	} else if p.shellHost.AttachFilePaths != nil {
		p.shellHost.AttachFilePaths([]string{fullPath})
	}
	p.app.PushToast(ui.Toast{Title: m.ImgGenEditDraftSent(), Type: "success"})
}

// openCardImageInTab 在所属会话的文件预览标签页中打开托管图片。
func (p *Plugin) openCardImageInTab(m locales.Messages, rec domain.Record) {
	if p.app == nil || strings.TrimSpace(rec.MediaPath) == "" {
		return
	}
	full := p.fullMediaPath(rec.MediaPath)
	if sid := strings.TrimSpace(rec.SessionID); sid != "" && p.shellHost.OpenSession != nil {
		p.app.MainWindow().ActivePluginRailPage = ""
		p.shellHost.OpenSession(sid)
	}
	if p.shellHost.OpenFilePreview != nil {
		p.shellHost.OpenFilePreview(full)
		return
	}
	p.openCardLightboxFor("", m, []domain.Record{rec}, 0, ui.Rect{}, 0)
}

// revealCardImageInFileManager 在系统文件管理器（访达/资源管理器）中定位托管图片。
func (p *Plugin) revealCardImageInFileManager(rec domain.Record) {
	full := p.fullMediaPath(rec.MediaPath)
	if full == "" {
		return
	}
	if p.shellHost.RevealPath != nil {
		p.shellHost.RevealPath(full)
		return
	}
	mygo.Shell.ShowItemInFolder(full)
}

func buildCardHoverActionBar(m locales.Messages, rec domain.Record, onEdit, onDownload func()) {
	c := ui.Current()
	r := theme.Reader()
	ui.Row().Key("imggen-hover-acts-"+rec.ID).Style(
		s.Position(s.Absolute), s.Left(10), s.Right(10), s.Bottom(10),
		s.Align(s.End), s.Justify(s.SpaceBetween),
	).PassThrough(true).Children(func() {
		editLbl := func() string { return liveMessages(c, m).ImgGenEditBtn() }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "imggen-h-edit-" + rec.ID,
			Label:   editLbl,
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusBtn,
			Height:  32,
			Padding: s.Padding(0, 12),
			Align:   s.Center,
			ExtraStyle: []s.Attr{
				s.Background(s.RGBA(0, 0, 0, 0.42)),
				s.Hover(s.Background(s.RGBA(0, 0, 0, 0.58))),
				theme.HoverOf(r),
			},
			OnClick: onEdit,
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					action.AnimatedIconGroup("imggen-h-edit-ic-"+rec.ID, icons.Pencil, 14, s.RGBA(255, 255, 255, 0.96))
					ui.Text(editLbl).Style(
						s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
						s.TextColor(s.RGBA(255, 255, 255, 0.96)), s.SingleLine(true),
					)
				})
			},
		})

		dlLbl := func() string { return liveMessages(c, m).ImgGenDownloadBtn() }
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "imggen-h-dl-" + rec.ID,
			Label:   dlLbl,
			Tooltip: dlLbl,
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusBtn,
			Width:   32,
			Height:  32,
			Align:   s.Center,
			Justify: s.Center,
			ExtraStyle: []s.Attr{
				s.Background(s.RGBA(0, 0, 0, 0.42)),
				s.Hover(s.Background(s.RGBA(0, 0, 0, 0.58))),
				theme.HoverOf(r),
			},
			OnClick: onDownload,
			Children: func(_ primitive.InteractiveState) {
				action.AnimatedIconGroup("imggen-h-dl-ic-"+rec.ID, icons.Download, 15, s.RGBA(255, 255, 255, 0.96))
			},
		})
	})
}

func (p *Plugin) checkCardFlash(now time.Time, callID string, recs []domain.Record) (flashing, needScroll bool) {
	if p.flashUntil.IsZero() || now.After(p.flashUntil) {
		return false, false
	}
	matched := p.flashCallID != "" && callID == p.flashCallID
	if !matched && p.flashMedia != "" {
		for _, r := range recs {
			if r.MediaPath == p.flashMedia {
				matched = true
				break
			}
		}
	}
	if !matched {
		return false, false
	}
	if p.scrolledCall != callID {
		p.scrolledCall = callID
		needScroll = true
	}
	return true, needScroll
}

func (p *Plugin) galleryTargetSessionExists(sid string) bool {
	if sid == "" {
		return false
	}
	if p.app != nil && p.app.RT != nil && p.app.RT.Data != nil && p.app.RT.Data.Store != nil && len(p.app.Sessions) > 0 {
		if _, ok := p.app.FindSession(sid); ok {
			return true
		}
		if p.app.Views != nil {
			if _, ok := p.app.Views[sid]; ok {
				return true
			}
		}
		return false
	}
	return true
}

func galleryMediaMIME(mediaPath, hint string) string {
	if h := strings.TrimSpace(hint); h != "" {
		return h
	}
	switch strings.ToLower(filepath.Ext(mediaPath)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/png"
	}
}
