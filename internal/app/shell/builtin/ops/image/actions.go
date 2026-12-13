// actions.go 实现生图模型路由解析及卡片/画廊共用的灯箱、复制、下载、改图回送与定位动作。
package image

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
)

func cloneProviderConfigs(src []llm.ProviderConfig) []llm.ProviderConfig {
	if len(src) == 0 {
		return nil
	}
	out := make([]llm.ProviderConfig, len(src))
	for i, prov := range src {
		cp := prov
		if len(prov.Models) > 0 {
			cp.Models = append([]llm.ProviderModel(nil), prov.Models...)
		}
		out[i] = cp
	}
	return out
}

func (p *Plugin) resolveModelEndpoint(ctx context.Context, requested string) (domain.ModelEndpoint, error) {
	if p.app == nil {
		return domain.ModelEndpoint{}, errors.New("app unavailable")
	}
	snap := p.sampleHostSnapshot(ctx)
	wanted := strings.TrimSpace(requested)
	if wanted == "" {
		wanted = snap.imageModel
	}
	all := snap.providers

	matchProvider := func(prov llm.ProviderConfig, mdl llm.ProviderModel) (domain.ModelEndpoint, error) {
		key := strings.TrimSpace(prov.APIKey)
		if key == "" && prov.TokenSource != nil {
			tok, err := prov.TokenSource(ctx)
			if err != nil {
				return domain.ModelEndpoint{}, err
			}
			key = tok
		}
		return domain.ModelEndpoint{
			BaseURL: prov.BaseURL,
			APIKey:  key,
			ModelID: mdl.ModelID,
			Name:    mdl.Name,
		}, nil
	}

	// 1. 精确匹配 <provider>/<modelId> 或 <modelId>
	if wanted != "" {
		for _, prov := range all {
			if !prov.Enabled || strings.TrimSpace(prov.BaseURL) == "" {
				continue
			}
			for _, mdl := range prov.Models {
				full := prov.ID + "/" + mdl.ModelID
				if strings.EqualFold(wanted, full) || strings.EqualFold(wanted, mdl.ModelID) {
					return matchProvider(prov, mdl)
				}
			}
		}
	}
	// 2. 自动回退到首个已启用的生图模型
	for _, prov := range all {
		if !prov.Enabled || strings.TrimSpace(prov.BaseURL) == "" {
			continue
		}
		for _, mdl := range prov.Models {
			if llm.IsImageModel(mdl) {
				return matchProvider(prov, mdl)
			}
		}
	}
	// 3. 若配置了 Magpie 网关则按 Magpie 网关兜底
	if snap.gatewayBaseURL != "" {
		mid := wanted
		if mid == "" {
			mid = "gpt-image-1"
		}
		return domain.ModelEndpoint{BaseURL: snap.gatewayBaseURL, APIKey: snap.gatewayAPIKey, ModelID: mid, Name: mid}, nil
	}
	return domain.ModelEndpoint{}, errors.New("no image generation model configured in Settings > Models")
}

func (p *Plugin) openLightboxForRecord(rec domain.Record) {
	if p.app == nil || strings.TrimSpace(rec.MediaPath) == "" {
		return
	}
	title := strings.TrimSpace(rec.Prompt)
	if title == "" {
		title = filepath.Base(rec.MediaPath)
	}
	p.app.OpenImageLightbox([]state.LightboxImage{{
		Title: title,
		Path:  rec.MediaPath,
	}}, 0)
}

func (p *Plugin) copyRecordImage(m locales.Messages, rec domain.Record) {
	if p.app == nil || strings.TrimSpace(rec.MediaPath) == "" {
		return
	}
	if p.shellHost.CopyImageToClipboard != nil {
		if err := p.shellHost.CopyImageToClipboard(rec.MediaPath); err != nil {
			p.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			return
		}
		p.app.PushToast(ui.Toast{Title: m.ImgGenCopiedToast(), Type: "success"})
		return
	}
	full := filepath.Join(domain.MediaDir(p.resolveDataDir(nil)), filepath.Base(rec.MediaPath))
	raw, err := os.ReadFile(full)
	if err != nil {
		p.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	writer := p.app.Host.WriteClipboardImage
	if writer == nil {
		writer = mygo.Clipboard.WriteImage
	}
	if err := writer(raw); err != nil {
		p.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	p.app.PushToast(ui.Toast{Title: m.ImgGenCopiedToast(), Type: "success"})
}

func (p *Plugin) downloadRecordImage(m locales.Messages, rec domain.Record) {
	if p.app == nil || strings.TrimSpace(rec.MediaPath) == "" {
		return
	}
	full := filepath.Join(domain.MediaDir(p.resolveDataDir(nil)), filepath.Base(rec.MediaPath))
	raw, err := os.ReadFile(full)
	if err != nil {
		p.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	saveDlg := p.app.Host.SaveFileDialog
	if saveDlg == nil {
		saveDlg = mygo.Dialog.Save
	}
	rt := p.app.RT
	defName := filepath.Base(rec.MediaPath)
	go func() {
		dst, dlgErr := saveDlg(mygo.SaveDialogOptions{
			Title:       m.ImgGenHoverDownload(),
			DefaultPath: defName,
		})
		if dlgErr != nil || strings.TrimSpace(dst) == "" {
			return
		}
		wErr := writeFileAtomic(dst, raw, 0o644)
		rt.PostUI(func() {
			if wErr != nil {
				p.app.PushToast(ui.Toast{Title: wErr.Error(), Type: "error"})
				return
			}
			p.app.PushToast(ui.Toast{Title: m.ImgGenSavedToast(filepath.Base(dst)), Type: "success"})
		})
	}()
}

// sendEditDraftToSession 把改图指令与来源图片回填到所属会话输入框草稿并切换过去（经 ApplyComposerDraft 适配双分屏与独立会话窗）。
func (p *Plugin) sendEditDraftToSession(m locales.Messages, rec domain.Record, instruction string) {
	if p.app == nil {
		return
	}
	sid := strings.TrimSpace(rec.SessionID)
	if sid != "" {
		p.app.MainWindow().ActivePluginRailPage = ""
		if p.shellHost.OpenSession != nil {
			p.shellHost.OpenSession(sid)
		}
	}
	draftText := strings.TrimSpace(instruction)
	if draftText == "" {
		draftText = fmt.Sprintf("基于这张图继续修改：%s\n", strings.TrimSpace(rec.Prompt))
	}
	var attachPaths []string
	if rec.MediaPath != "" {
		full := filepath.Join(domain.MediaDir(p.resolveDataDir(nil)), filepath.Base(rec.MediaPath))
		attachPaths = []string{full}
	}
	if p.shellHost.ApplyComposerDraft != nil {
		p.shellHost.ApplyComposerDraft(sid, draftText, false, attachPaths)
	} else {
		if len(attachPaths) > 0 && p.shellHost.AttachFilePaths != nil {
			p.shellHost.AttachFilePaths(attachPaths)
		}
		p.app.Composer.Input = draftText
		p.app.Composer.PendingDraft = draftText
		p.app.Composer.PendingDraftSet = true
		p.app.Composer.PendingFocusEnd = true
		p.app.Composer.PendingFocus = true
	}
	p.app.PushToast(ui.Toast{Title: m.ImgGenEditDraftSent(), Type: "success"})
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".plume-img-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath) // 写入或重命名失败时回收临时文件
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

func (p *Plugin) locateInTranscript(rec domain.Record) {
	if p.app == nil {
		return
	}
	p.flashCallID = rec.ToolCallID
	p.flashMedia = rec.MediaPath
	p.flashUntil = time.Now().Add(2200 * time.Millisecond)
	p.scrolledCall = ""

	p.app.MainWindow().ActivePluginRailPage = ""
	if strings.TrimSpace(rec.SessionID) != "" && p.shellHost.OpenSession != nil {
		p.shellHost.OpenSession(rec.SessionID)
	}
	p.requestRepaint()
}

func (p *Plugin) openInGallery(rec domain.Record) {
	if p.app == nil {
		return
	}
	p.setOpenMedia(rec.MediaPath)
	p.detailMotion.settleOpen()
	p.setClosingDetail(false)
	p.setEditDraft("")
	p.clearDetailTransient()
	p.app.AgentRuntime.LeaveExtensions()
	p.app.MainWindow().ActivePluginRailPage = galleryRailPageID
	p.requestRepaint()
}

// openGalleryLightbox 打开画廊详情页大图灯箱，标注完成后把合成 PNG 直接交回画廊改图条暂存。
func (p *Plugin) openGalleryLightbox(entry domain.GalleryEntry) {
	p.openGalleryLightboxFrom(entry, ui.Rect{}, 0)
}

// galleryFullMediaPath 返回 session-media 下托管图片的完整本地路径。
func (p *Plugin) galleryFullMediaPath(mediaPath string) string {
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

// openGalleryAnnotate 从画廊改图条直达原图标注浮层，完成标注后将合成 PNG 停靠到改图条缩略图位。
func (p *Plugin) openGalleryAnnotate(entry domain.GalleryEntry) {
	if p.app == nil || strings.TrimSpace(entry.Record.MediaPath) == "" {
		return
	}
	if p.shellHost.OpenAnnotateWithCallback != nil {
		p.shellHost.OpenAnnotateWithCallback(p.galleryFullMediaPath(entry.Record.MediaPath), entry.Record.SessionID, p.setMarkedImage)
		return
	}
	p.openGalleryLightbox(entry)
}

// ListStartPaneImages 返回当前会话产生的 AI 生图产物摘要（按最近优先），供开始页「产物」分区展示。
func (p *Plugin) ListStartPaneImages(sessionID string) []state.StartPaneImageItem {
	if p == nil || !p.enabled.Load() {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	st := p.Store()
	if st == nil {
		return nil
	}
	records := st.ListTopLevelRecords()
	if len(records) == 0 {
		return nil
	}
	out := make([]state.StartPaneImageItem, 0, 4)
	for _, rec := range records {
		if strings.TrimSpace(rec.SessionID) != sid {
			continue
		}
		fullPath := p.galleryFullMediaPath(rec.MediaPath)
		if fullPath == "" {
			continue
		}
		title := strings.TrimSpace(rec.AskText)
		if title == "" {
			title = strings.TrimSpace(rec.Prompt)
		}
		if title == "" {
			title = filepath.Base(fullPath)
		}
		sizeLabel := ""
		if rec.Width > 0 && rec.Height > 0 {
			sizeLabel = fmt.Sprintf("%d×%d", rec.Width, rec.Height)
		}
		out = append(out, state.StartPaneImageItem{
			ID:        rec.ID,
			Title:     title,
			FullPath:  fullPath,
			SizeLabel: sizeLabel,
		})
	}
	return out
}
