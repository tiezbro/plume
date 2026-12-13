// Package annotate 实现全屏看图器与本地图片的原图像素标注模态浮层：
// 气泡内图标注完以「标注图.png」回填输入框附件，气泡外图支持保存原图或另存为。
package annotate

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp"

	"plume/internal/app/desktop/media"
	"plume/internal/app/state"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/atomicfile"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	eng "plume/internal/ui/engines/annotate"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// Session 保存当前打开的看图器标注会话（主线程独占，由 annotate.Host 持有）。
type Session struct {
	SrcPath    string
	FromBubble bool
	SessionID  string
	// OnAttach 当设置回调时，完成标注将直接把合成 PNG 交给调用方而非写回对话输入框。
	OnAttach func(rawPNG []byte)
	SrcImg   image.Image
	SrcNRGBA *image.NRGBA
	SrcBmp   *ui.Bitmap
	Doc      *eng.Document
	Canvas   eng.CanvasState
}

func openAnnotate(a *state.App, h *Host, srcPath string, fromBubble bool, sessionID string) {
	openAnnotateSession(a, h, srcPath, fromBubble, sessionID, nil)
}

func openAnnotateWithCallback(a *state.App, h *Host, srcPath, sessionID string, onAttach func(rawPNG []byte)) {
	openAnnotateSession(a, h, srcPath, false, sessionID, onAttach)
}

func openAnnotateSession(a *state.App, h *Host, srcPath string, fromBubble bool, sessionID string, onAttach func(rawPNG []byte)) {
	if a == nil || h == nil || strings.TrimSpace(srcPath) == "" {
		return
	}
	raw, resolvedPath, err := readSourceImage(a, srcPath)
	if err != nil {
		a.PushToast(ui.Toast{Title: locales.AnnotateFailedToast(err.Error()), Type: "error"})
		return
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		a.PushToast(ui.Toast{Title: locales.AnnotateFailedToast(err.Error()), Type: "error"})
		return
	}
	nrgba := toNRGBAImage(img)
	bmp := ui.NewBitmap(nrgba)
	b := nrgba.Bounds()
	h.setSession(a, &Session{
		SrcPath:    resolvedPath,
		FromBubble: fromBubble,
		SessionID:  strings.TrimSpace(sessionID),
		OnAttach:   onAttach,
		SrcImg:     img,
		SrcNRGBA:   nrgba,
		SrcBmp:     bmp,
		Doc:        eng.NewDocument(b.Dx(), b.Dy()),
	})
	a.CloseImageLightbox()
	a.RT.Dispatch(func() {})
}

func commitInsertToComposer(a *state.App, h *Host, m locales.Messages) error {
	sess := Active(h)
	if sess == nil {
		return nil
	}
	raw, err := eng.ExportPNG(sess.SrcImg, sess.Doc)
	if err != nil {
		a.PushToast(ui.Toast{Title: m.AnnotateFailedToast(err.Error()), Type: "error"})
		return err
	}
	if sess.OnAttach != nil {
		sess.OnAttach(raw)
		Close(h)
		return nil
	}
	outName := m.AnnotateOutputName()
	if strings.TrimSpace(outName) == "" {
		outName = "标注图.png"
	}
	if err := attachAnnotatedPNGToTarget(a, h, sess.SessionID, outName, raw); err != nil {
		a.PushToast(ui.Toast{Title: m.AnnotateFailedToast(err.Error()), Type: "error"})
		return err
	}
	Close(h)
	a.PushToast(ui.Toast{Title: m.AnnotateInsertedToast(), Type: "success"})
	return nil
}

func commitSaveOriginal(a *state.App, h *Host, m locales.Messages) error {
	sess := Active(h)
	if sess == nil {
		return nil
	}
	raw, err := eng.ExportPNG(sess.SrcImg, sess.Doc)
	if err != nil {
		a.PushToast(ui.Toast{Title: m.AnnotateFailedToast(err.Error()), Type: "error"})
		return err
	}
	dst := sess.SrcPath
	if !filepath.IsAbs(dst) {
		return commitSaveAs(a, h, m)
	}
	if err := media.WriteFileAtomic(dst, raw, 0o644); err != nil {
		a.PushToast(ui.Toast{Title: m.AnnotateFailedToast(err.Error()), Type: "error"})
		return err
	}
	Close(h)
	a.PushToast(ui.Toast{Title: m.AnnotateSavedToast(filepath.Base(dst)), Type: "success"})
	return nil
}

func commitSaveAs(a *state.App, h *Host, m locales.Messages) error {
	sess := Active(h)
	if sess == nil {
		return nil
	}
	raw, err := eng.ExportPNG(sess.SrcImg, sess.Doc)
	if err != nil {
		a.PushToast(ui.Toast{Title: m.AnnotateFailedToast(err.Error()), Type: "error"})
		return err
	}
	saveDlg := a.Host.SaveFileDialog
	if saveDlg == nil {
		saveDlg = mygo.Dialog.Save
	}
	defName := m.AnnotateOutputName()
	if sess.SrcPath != "" && filepath.IsAbs(sess.SrcPath) {
		base := strings.TrimSuffix(filepath.Base(sess.SrcPath), filepath.Ext(sess.SrcPath))
		if base != "" {
			defName = base + "-annotated.png"
		}
	}
	rt := a.RT
	go func() {
		dst, dlgErr := saveDlg(mygo.SaveDialogOptions{
			Title:       m.AnnotateSaveAs(),
			DefaultPath: defName,
		})
		if dlgErr != nil || strings.TrimSpace(dst) == "" {
			return
		}
		if wErr := media.WriteFileAtomic(dst, raw, 0o644); wErr != nil {
			errMsg := m.AnnotateFailedToast(wErr.Error())
			rt.PostUI(func() {
				a.PushToast(ui.Toast{Title: errMsg, Type: "error"})
			})
			return
		}
		savedMsg := m.AnnotateSavedToast(filepath.Base(dst))
		rt.PostUI(func() {
			if Active(h) == sess {
				Close(h)
			}
			a.PushToast(ui.Toast{Title: savedMsg, Type: "success"})
		})
	}()
	return nil
}

func buildOverlay(a *state.App, h *Host) {
	if h == nil {
		return
	}
	if a != nil {
		h.signals = &a.Signals
	}
	r := theme.Reader()
	sig := h.ensureSignal()
	ui.DynamicOn(sig.Get, func(sess *Session) {
		if sess == nil {
			return
		}
		c := ui.Current()
		initM := locales.In(ui.Untrack(c.Locale))
		labels := buildToolbarLabels(initM)
		curMessages := func() locales.Messages { return locales.In(ui.Untrack(c.Locale)) }

		ui.Overlay(func() {
			ui.Box().Key("annotate-backdrop").Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Background(s.RGBA(12, 12, 14, 0.86)),
				theme.LiveDialogBackdrop(),
			).Modal().Role(ui.RoleDialog).Label(locales.AnnotateTitle)

			var canvasEl ui.Element
			ui.Column().Key("annotate-shell").Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				s.Padding(16, 20), s.Gap(12),
			).Children(func() {
				// 顶栏：标题 + 关闭按钮
				ui.Row().Key("annotate-header").Style(
					s.Width(s.Fill), s.Align(s.Center), s.Gap(12),
				).Children(func() {
					ui.Text(locales.AnnotateTitle).Style(
						s.FontSize(theme.FontH3), s.FontWeight(theme.WeightSemibold),
						s.TextColor(s.RGB(255, 255, 255)), s.MaxLines(1), s.NoShrink(true),
					)
					ui.Spacer()
					cancelTip := locales.AnnotateCancel
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:              "annotate-close",
						Label:            cancelTip,
						Tooltip:          cancelTip,
						TooltipPlacement: theme.TooltipBottom,
						Tone:             primitive.ToneBare,
						Width:            30,
						Height:           30,
						CustomRadius:     15,
						Justify:          s.Center,
						ExtraStyle: []s.Attr{
							s.Hover(s.Background(s.RGBA(255, 255, 255, 0.14))),
							theme.HoverOf(r),
						},
						OnClick: func() { Close(h) },
						Children: func(_ primitive.InteractiveState) {
							action.AnimatedIconGroup("annotate-close-ico", icons.Close, 15, s.RGB(255, 255, 255))
						},
					})
				})

				// 主画布区
				ui.Box().Key("annotate-canvas-wrap").Style(
					s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
					s.Radius(func() float32 { return r.Get().RCard }),
					s.Background(s.RGBA(20, 20, 24, 0.9)),
					s.BorderWidth(1), s.BorderColor(s.RGBA(255, 255, 255, 0.10)), s.Overflow(s.Clip),
				).Children(func() {
					canvasEl = eng.BuildCanvasWithOptions("annotate-canvas", sess.SrcBmp, sess.Doc, &sess.Canvas, ui.Untrack(locales.AnnotateTextPlaceholder), eng.CanvasOptions{
						SrcImg:     sess.SrcNRGBA,
						ShowMosaic: true,
					})
				})

				// 底栏：深色玻璃标注工具条（气泡朝上展开） + 导出动作
				ui.Row().Key("annotate-footer").Style(
					s.Width(s.Fill), s.Align(s.Center), s.Gap(12),
				).Children(func() {
					ui.Spacer()
					eng.BuildFloatingToolbar("annotate-toolbar", sess.Doc, eng.ToolbarConfig{
						Labels:     labels,
						BubbleSide: func() eng.BubbleSide { return eng.BubbleAbove },
						OnSelectMutated: func() {
							sess.Canvas.SyncTextSelection(sess.Doc)
						},
					})
					ui.Spacer()
					action.Button(action.ButtonSpec{
						Key:     "annotate-btn-cancel",
						Label:   locales.AnnotateCancel,
						Tone:    action.ToneOutline,
						Size:    action.SizeSM,
						OnClick: func() { Close(h) },
					})
					if sess.FromBubble || sess.OnAttach != nil {
						action.Button(action.ButtonSpec{
							Key:   "annotate-btn-insert",
							Label: locales.AnnotateDoneInsert,
							Tone:  action.ToneAccent,
							Size:  action.SizeSM,
							OnClick: func() {
								sess.Canvas.FlushText(sess.Doc)
								_ = commitInsertToComposer(a, h, curMessages())
							},
						})
					} else {
						if filepath.IsAbs(sess.SrcPath) {
							action.Button(action.ButtonSpec{
								Key:   "annotate-btn-save-orig",
								Label: locales.AnnotateSaveOriginal,
								Tone:  action.ToneOutline,
								Size:  action.SizeSM,
								OnClick: func() {
									sess.Canvas.FlushText(sess.Doc)
									_ = commitSaveOriginal(a, h, curMessages())
								},
							})
						}
						action.Button(action.ButtonSpec{
							Key:   "annotate-btn-save-as",
							Label: locales.AnnotateSaveAs,
							Tone:  action.ToneAccent,
							Size:  action.SizeSM,
							OnClick: func() {
								sess.Canvas.FlushText(sess.Doc)
								_ = commitSaveAs(a, h, curMessages())
							},
						})
					}
				})
			})

			registerModalShortcuts(h, sess, canvasEl)
		})
	})
}

func readSourceImage(a *state.App, srcPath string) ([]byte, string, error) {
	s := strings.TrimSpace(srcPath)
	if strings.HasPrefix(s, "data:") {
		idx := strings.IndexByte(s, ',')
		if idx < 0 {
			return nil, "", os.ErrInvalid
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s[idx+1:]))
		return raw, "", err
	}
	if filepath.IsAbs(s) {
		raw, err := os.ReadFile(s)
		return raw, s, err
	}
	full := filepath.Join(media.MediaDir(a), filepath.Base(s))
	raw, err := os.ReadFile(full)
	return raw, full, err
}

func attachAnnotatedPNGToTarget(a *state.App, h *Host, sessionID, outName string, raw []byte) error {
	if a == nil {
		return nil
	}
	host := h.orEmpty()
	if host.ApplyComposerDraft != nil {
		tmpDir, err := os.MkdirTemp("", "plume-annotate-*")
		if err == nil {
			defer func() { _ = os.RemoveAll(tmpDir) }()
			tmpPath := filepath.Join(tmpDir, filepath.Base(outName))
			if wErr := atomicfile.WritePrivate(tmpPath, raw); wErr == nil {
				host.ApplyComposerDraft(sessionID, "", true, []string{tmpPath})
				return nil
			}
		}
	}
	att, err := media.SaveImageAttachment(a, outName, raw, "image/png")
	if err != nil {
		return err
	}
	attachToTargetSession(a, sessionID, att)
	return nil
}

func attachToTargetSession(a *state.App, sessionID string, att state.PendingAttachment) {
	if a == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = a.ActiveSessionID()
	}
	draft := a.SnapshotSessionDraft(sid)
	draft.Attachments = append(draft.Attachments, att)
	a.UpdateSessionDraft(sid, draft)
}
