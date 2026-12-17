// session_attach.go 负责系统文件选择框、拖拽路径与剪贴板图片/文件的附件接入。
package sessionctl

import (
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	deskmedia "plume/internal/app/desktop/media"
	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

// AddAttachmentsFromDialog 弹系统文件选择框添加图片、文本或任意本地文件附件（默认当前激活窗格）。
func (s *Controller) AddAttachmentsFromDialog() {
	s.AddAttachmentsFromDialogFor(s.App.ActivePane())
}

// AddAttachmentsFromDialogFor 弹系统文件选择框为指定窗格添加本地文件附件。
func (s *Controller) AddAttachmentsFromDialogFor(cp *state.ChatPane) {
	a := s.App
	if a.Host.OpenFileDialog == nil {
		return
	}
	if cp == nil {
		cp = a.ActivePane()
	}
	target := a.DraftTarget(cp.SessionID)
	origin := a.ViewForPane(cp)
	openDlg, rt := a.Host.OpenFileDialog, a.RT
	go func() {
		paths, err := openDlg(mygo.OpenDialogOptions{
			Title:    locales.AppAttachDialogTitle(),
			Multiple: true,
			Filters: []mygo.FileFilter{
				{Name: locales.AppFileFilterAllFiles(), Extensions: []string{"*"}},
				{
					Name: locales.AppFileFilterMediaAndText(),
					Extensions: []string{
						"png", "jpg", "jpeg", "gif", "webp",
						"pdf", "docx", "odt", "pptx", "odp",
						"xlsx", "xlsm", "xlsb", "ods", "zip",
						"txt", "md", "go", "ts", "tsx", "js",
						"json", "yaml", "yml", "py", "rs", "sh",
						"css", "html", "sql", "csv",
					},
				},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		rt.Dispatch(func() {
			if origin != nil && origin.Disposed && target.SessionID != "" {
				return
			}
			if cp.IsPopout() || cp.IsChild() {
				if a.DraftTarget(cp.SessionID) == target {
					s.AttachFilePathsFor(cp, paths)
				}
				return
			}
			if a.ActivePane() == cp && a.DraftTarget(cp.SessionID) == target {
				s.AttachFilePathsFor(cp, paths)
				return
			}
			s.ApplyDraftToTarget(target, "", true, paths)
		})
	}()
}

// AttachFilePaths 把拖拽或选中的本地路径加载为当前激活窗格待发附件。
func (s *Controller) AttachFilePaths(paths []string) {
	s.AttachFilePathsFor(s.App.ActivePane(), paths)
}

// AttachFilePathsFor 把拖拽或选中的本地路径加载为指定窗格待发附件，并在光标处同步插入内联芯片。
func (s *Controller) AttachFilePathsFor(cp *state.ChatPane, paths []string) {
	s.attachFilePaths(cp, paths, true)
}

func (s *Controller) attachFilePaths(cp *state.ChatPane, paths []string, focus bool) {
	a := s.App
	if cp == nil {
		cp = a.ActivePane()
	}
	var added []state.PendingAttachment
	var asyncImgFiles []struct{ id, path string }
	for _, p := range s.limitAttachmentBatch(paths) {
		if a.RT.HasDispatch() && deskmedia.ShouldAttachImageFileAsync(p) {
			ph := deskmedia.PreparePendingImagePlaceholder(a, "", p)
			added = append(added, ph)
			asyncImgFiles = append(asyncImgFiles, struct{ id, path string }{ph.Id, p})
			continue
		}
		att, err := deskmedia.LoadFileAttachment(a, p)
		if err != nil {
			a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
			continue
		}
		added = append(added, att)
	}
	if len(added) > 0 {
		if focus {
			cp.EnsureComposer().PendingFocus = true
		}
		chatcomposer.AttachPendingAttachmentsFor(a, s.ChatComposer, cp, added, "")
		if cp != nil && (cp.IsChild() || cp.IsPopout()) {
			deskwin.NotifyPopoutWindows(a)
		}
	}
	target := a.DraftTarget(cp.SessionID)
	for _, item := range asyncImgFiles {
		deskmedia.StartAsyncImageFile(a, item.id, item.path, func(res deskmedia.AsyncImageResult) {
			s.finishAsyncImageAttachment(cp, target, res)
		})
	}
}

func (s *Controller) limitAttachmentBatch(paths []string) []string {
	if len(paths) <= kit.MaxAttachmentBatchCount {
		return paths
	}
	s.App.PushToast(ui.Toast{
		Title: locales.ChatAttachmentTooManyToast(kit.MaxAttachmentBatchCount, len(paths)-kit.MaxAttachmentBatchCount),
		Type:  "warning",
	})
	return paths[:kit.MaxAttachmentBatchCount]
}

func (s *Controller) finishAsyncImageAttachment(cp *state.ChatPane, target state.DraftTarget, res deskmedia.AsyncImageResult) {
	a := s.App
	updateSlice := func(list []state.PendingAttachment) ([]state.PendingAttachment, bool) {
		for i := range list {
			if list[i].Id != res.AttachmentID || !list[i].Loading {
				continue
			}
			if res.Err != nil {
				return append(list[:i], list[i+1:]...), true
			}
			list[i].Name = res.Name
			list[i].MediaType = res.MediaType
			list[i].MediaPath = res.MediaPath
			list[i].SourcePath = res.SourcePath
			list[i].Loading = false
			return list, true
		}
		return list, false
	}
	changed, notifyWindows := false, false
	updatePane := func(editor *state.ChatPane) {
		if editor == nil || a.DraftTarget(editor.SessionID) != target {
			return
		}
		composer := editor.EnsureComposer()
		if next, found := updateSlice(composer.Attachments); found {
			composer.Attachments = next
			composer.AttachmentChips.Version++
			changed = true
			notifyWindows = notifyWindows || editor.IsChild() || editor.IsPopout()
		}
	}
	if cp.IsChild() {
		updatePane(cp)
	}
	// 同一目标可能同时持有多份占位符，逐一回填且不碰后来重新绑定的会话。
	for _, editor := range a.DraftPanes() {
		updatePane(editor)
	}
	draft := a.SavedDraft(target)
	if next, found := updateSlice(draft.Attachments); found {
		draft.Attachments = next
		a.SaveDraft(target, draft)
		changed = true
	}
	if !changed {
		return
	}
	if res.Err != nil {
		a.PushToast(ui.Toast{Title: res.Err.Error(), Type: "error"})
	}
	a.Signals.Notify(kit.DomainComposer, kit.DomainSidebar)
	if notifyWindows {
		deskwin.NotifyPopoutWindows(a)
	}
}

// TryPasteClipboardImage 尝试从系统剪贴板读取文件或图片并添加到当前激活窗格；无附件返回 false。
func (s *Controller) TryPasteClipboardImage() bool {
	return s.TryPasteClipboardImageFor(s.App.ActivePane())
}

// TryPasteClipboardImageFor 尝试从系统剪贴板读取 Plume 图文消息、本地文件或图片并添加到指定窗格（在光标处落下内联芯片）。
// 先检查 Plume 私有图文载荷，再检查文件列表，最后检查位图，避免图文混排丢字或 macOS 访达复制非图片文件时把文件图标 TIFF 误贴成图片。
func (s *Controller) TryPasteClipboardImageFor(cp *state.ChatPane) bool {
	a := s.App
	if cp == nil {
		cp = a.ActivePane()
	}
	if s.tryPasteClipboardMessageFor(cp) {
		return true
	}
	if a.Host.ReadClipboardFiles != nil {
		if paths, err := a.Host.ReadClipboardFiles(); err == nil && len(paths) > 0 {
			s.AttachFilePathsFor(cp, paths)
			return true
		}
	}
	if a.Host.ReadClipboardImage == nil {
		return false
	}
	raw := a.Host.ReadClipboardImage()
	if len(raw) == 0 {
		return false
	}
	if a.RT.HasDispatch() && len(raw) > deskmedia.AsyncImageThresholdBytes {
		ph := deskmedia.PreparePendingImagePlaceholder(a, "", "")
		chatcomposer.AttachPendingAttachmentsFor(a, s.ChatComposer, cp, []state.PendingAttachment{ph}, "")
		if cp != nil && (cp.IsChild() || cp.IsPopout()) {
			deskwin.NotifyPopoutWindows(a)
		}
		target := a.DraftTarget(cp.SessionID)
		deskmedia.StartAsyncImageBytes(a, ph.Id, "", raw, "", func(res deskmedia.AsyncImageResult) {
			s.finishAsyncImageAttachment(cp, target, res)
		})
		return true
	}
	att, err := deskmedia.SaveImageAttachment(a, "", raw, "")
	if err != nil {
		a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return true
	}
	chatcomposer.AttachPendingAttachmentsFor(a, s.ChatComposer, cp, []state.PendingAttachment{att}, "")
	if cp != nil && (cp.IsChild() || cp.IsPopout()) {
		deskwin.NotifyPopoutWindows(a)
	}
	return true
}

func (s *Controller) tryPasteClipboardMessageFor(cp *state.ChatPane) bool {
	c := currentUIContextSafe()
	if c == nil {
		return false
	}
	cb := c.Clipboard()
	if !slices.Contains(cb.Formats(), deskmedia.PlumeMessageClipboardFormat) {
		return false
	}
	data := cb.Data(deskmedia.PlumeMessageClipboardFormat)
	text, atts, oldLabels, ok := deskmedia.DecodeClipboardMessage(s.App, data)
	if !ok || len(atts) == 0 {
		return false
	}
	if len(atts) > kit.MaxAttachmentBatchCount {
		s.App.PushToast(ui.Toast{
			Title: locales.ChatAttachmentTooManyToast(kit.MaxAttachmentBatchCount, len(atts)-kit.MaxAttachmentBatchCount),
			Type:  "warning",
		})
		atts = atts[:kit.MaxAttachmentBatchCount]
		if len(oldLabels) > kit.MaxAttachmentBatchCount {
			oldLabels = oldLabels[:kit.MaxAttachmentBatchCount]
		}
	}
	cp.EnsureComposer().PendingFocus = true
	chatcomposer.InsertClipboardMessageFor(s.App, s.ChatComposer, cp, text, atts, oldLabels, ui.Untrack(c.Locale))
	if cp != nil && (cp.IsChild() || cp.IsPopout()) {
		deskwin.NotifyPopoutWindows(s.App)
	}
	return true
}

func currentUIContextSafe() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}
