// dialogs.go 1:1 复刻 c9e681b7 Excel 批量导入预览弹窗（含公式行禁用与世代防复活）。
package ssh

import (
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const gestureActionImportHosts = "import_hosts"

type importModalState struct {
	Gen        uint64
	Loaded     bool
	Submitting bool
	SelRev     uint64
	FilePath   string
	Preview    pluginapi.SSHHostImportResponse
	ErrText    string
	Scroll     *ui.ScrollState
}

func (ctrl *pageCtrl) openImportModal() {
	if ctrl.disposed {
		return
	}
	ctrl.importGen++
	gen := ctrl.importGen
	ctrl.importModal = &importModalState{Gen: gen}
	bumpRev(ctrl.importRev)
	ctrl.pickImportFileForGen(gen)
}

func (ctrl *pageCtrl) closeImportModal() {
	ctrl.importGen++
	ctrl.importModal = nil
	bumpRev(ctrl.importRev)
}

func (ctrl *pageCtrl) pickImportFileForGen(gen uint64) {
	if ctrl.disposed || ctrl.deps.PickLocalPaths == nil {
		return
	}
	token := ctrl.issueGesture(gestureActionImportHosts, "file")
	opts := LocalPathPickOptions{
		Title:      peekMessages(ctrl.ctx).SshImportPickFile(),
		FilterName: "Excel (.xlsx)",
		Extensions: []string{"xlsx"},
	}
	ctrl.deps.PickLocalPaths(opts, func(paths []string, err error) {
		// 严格校验世代号与挂载态：关闭弹窗后迟到的文件选择或解析回调绝不可复活弹窗。
		if ctrl.disposed || ctrl.importModal == nil || ctrl.importModal.Gen != gen {
			return
		}
		if err != nil {
			ctrl.importModal.ErrText = err.Error()
			bumpRev(ctrl.importRev)
			return
		}
		if len(paths) == 0 {
			return
		}
		trimmed := strings.TrimSpace(paths[0])
		if trimmed == "" {
			return
		}
		ctrl.importModal.FilePath = trimmed
		ctrl.importModal.ErrText = ""
		bumpRev(ctrl.importRev)

		req := pluginapi.SSHHostImportRequest{
			FilePath:     trimmed,
			GestureToken: token,
			Commit:       false,
		}
		callRPC(ctrl.v, pluginapi.TerminalSessionRPCImportHosts, req, func(raw json.RawMessage, rpcErr error) {
			if ctrl.disposed || ctrl.importModal == nil || ctrl.importModal.Gen != gen {
				return
			}
			if rpcErr != nil {
				ctrl.importModal.ErrText = rpcErr.Error()
				bumpRev(ctrl.importRev)
				return
			}
			var prev pluginapi.SSHHostImportResponse
			if !decodeJSON(raw, &prev) {
				return
			}
			ctrl.importModal.Preview = prev
			ctrl.importModal.Loaded = true
			ctrl.importModal.ErrText = ""
			bumpRev(ctrl.importRev)
		})
	})
}

func (ctrl *pageCtrl) commitImportModal(gen uint64) {
	d := ctrl.importModal
	if ctrl.disposed || d == nil || d.Gen != gen || d.Submitting || ctrl.v.Call == nil {
		return
	}
	selectedNums := collectSelectedImportRowNums(d)
	if d.FilePath == "" || len(selectedNums) == 0 {
		return
	}
	req := pluginapi.SSHHostImportRequest{
		FilePath:        d.FilePath,
		SelectedRowNums: selectedNums,
		Commit:          true,
		GestureToken:    ctrl.issueGesture(gestureActionImportHosts, "commit"),
	}

	d.Submitting = true
	d.ErrText = ""
	bumpRev(ctrl.importRev)

	callRPC(ctrl.v, pluginapi.TerminalSessionRPCImportHosts, req, func(raw json.RawMessage, err error) {
		if ctrl.disposed || ctrl.importModal == nil || ctrl.importModal.Gen != gen {
			return
		}
		d.Submitting = false
		if err != nil {
			d.ErrText = err.Error()
			bumpRev(ctrl.importRev)
			return
		}
		var res pluginapi.SSHHostImportResponse
		decodeJSON(raw, &res)
		ctrl.setInfoNotice(fmt.Sprintf("%s: %d", peekMessages(ctrl.ctx).SshImportConfirm(), res.Imported))
		ctrl.closeImportModal()
		ctrl.loadState()
	})
}

// isImportableRow 与后端 CommitImportSelectedRows 判定保持一致，确保预览计数与真实落盘行严格对齐。
func isImportableRow(row pluginapi.SSHHostImportResultRow) bool {
	return row.Selected && row.Selectable && !row.HasFormula
}

func countImportableRows(d *importModalState) int {
	if d == nil {
		return 0
	}
	n := 0
	for _, row := range d.Preview.Rows {
		if isImportableRow(row) {
			n++
		}
	}
	return n
}

func collectSelectedImportRowNums(d *importModalState) []int {
	if d == nil {
		return nil
	}
	out := make([]int, 0, len(d.Preview.Rows))
	for _, row := range d.Preview.Rows {
		if isImportableRow(row) && row.RowNum >= 1 {
			out = append(out, row.RowNum)
		}
	}
	return out
}

func (ctrl *pageCtrl) toggleImportRowSelection(gen uint64, idx int) {
	d := ctrl.importModal
	if ctrl.disposed || d == nil || d.Gen != gen || d.Submitting || idx < 0 || idx >= len(d.Preview.Rows) {
		return
	}
	row := &d.Preview.Rows[idx]
	if !row.Selectable || row.HasFormula {
		return
	}
	row.Selected = !row.Selected
	d.SelRev++
	bumpRev(ctrl.importRev)
}

func buildImportModalOverlay(ctrl *pageCtrl) {
	c := ui.Current()
	type importModalKey struct {
		gen        uint64
		loaded     bool
		submitting bool
		selRev     uint64
		rowCount   int
		errText    string
		loc        string
	}
	ui.DynamicOn(func() importModalKey {
		_ = ctrl.importRev.Get()
		d := ctrl.importModal
		if d == nil {
			return importModalKey{}
		}
		loc := "zh-Hans"
		if c != nil {
			loc = c.Locale()
		}
		return importModalKey{
			gen:        d.Gen,
			loaded:     d.Loaded,
			submitting: d.Submitting,
			selRev:     d.SelRev,
			rowCount:   len(d.Preview.Rows),
			errText:    d.ErrText,
			loc:        loc,
		}
	}, func(k importModalKey) {
		if k.gen == 0 || ctrl.importModal == nil || ctrl.importModal.Gen != k.gen {
			return
		}
		buildImportModal(ctrl, locales.In(k.loc), ctrl.importModal)
	})
}

func buildImportModal(ctrl *pageCtrl, lm locales.Messages, d *importModalState) {
	r := theme.Reader()
	gen := d.Gen
	importableCount := countImportableRows(d)
	closeFn := func() {
		if !d.Submitting {
			ctrl.closeImportModal()
		}
	}

	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey:  "ssh-import-dialog",
		Label:      func() string { return lm.SshImportTitle() },
		Width:      620,
		BlockClose: func() bool { return d.Submitting },
		OnClose:    closeFn,
		Body: func() {
			ui.Column().Key("ssh-import-body").Style(s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					ui.Text(lm.SshImportTitle()).Style(
						s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
						s.TextColor(themeInk(r)), s.Grow(1), s.MinWidth(0),
					)
					action.Button(action.ButtonSpec{
						Key:      "ssh-import-repick",
						Label:    func() string { return lm.SshImportPickFile() },
						Icon:     icons.FileSpreadsheet,
						Tone:     action.ToneOutline,
						Size:     action.SizeSM,
						Disabled: func() bool { return d.Submitting },
						OnClick:  func() { ctrl.pickImportFileForGen(gen) },
					})
				})

				if d.Preview.FormulaCount > 0 {
					ui.Text(lm.SshImportFormulaWarn()).Key("ssh-import-formula-warn").Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })),
					)
				}
				if d.ErrText != "" {
					ui.Text(d.ErrText).Key("ssh-import-err").Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(themeDanger(r)),
					)
				}

				if d.Loaded {
					ui.Box().Key("ssh-import-list-wrap").Style(
						s.Width(s.Fill), s.Height(240), s.BorderWidth(1), s.Overflow(s.Clip),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						layout.NativeScroll("ssh-import-scroll", ensureScroll(&d.Scroll), layout.NativeScrollOptions{}, func() {
							ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space6), s.Gap(theme.Space4)).Children(func() {
								for i := range d.Preview.Rows {
									buildImportPreviewRow(ctrl, gen, i, d.Preview.Rows[i], d.Submitting)
								}
							})
						})
					})
				}

				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(theme.Space8)).Children(func() {
					overlay.DialogActionButton("ssh-imp-cancel", lm.CommonCancel(), overlay.DialogToneSecondary, d.Submitting, closeFn)
					overlay.DialogActionButton(
						"ssh-imp-confirm",
						fmt.Sprintf("%s (%d)", lm.SshImportConfirm(), importableCount),
						overlay.DialogTonePrimary,
						d.Submitting || d.FilePath == "" || importableCount == 0,
						func() { ctrl.commitImportModal(gen) },
					)
				})
			})
		},
	})
}

func buildImportPreviewRow(ctrl *pageCtrl, gen uint64, idx int, row pluginapi.SSHHostImportResultRow, submitting bool) {
	r := theme.Reader()
	canToggle := row.Selectable && !row.HasFormula && !submitting
	selected := isImportableRow(row)
	attrs := []s.Attr{
		s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Gap(theme.Space8), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Background(cur.Card))
		}),
	}
	if !row.Selectable || row.HasFormula {
		attrs = append(attrs, s.Opacity(0.55))
	}
	checkIcon := icons.Square
	if selected {
		checkIcon = icons.CheckSquare
	}
	rowIdx := idx
	ui.Row().Key(fmt.Sprintf("ssh-imp-r-%d", idx)).Style(attrs...).Children(func() {
		action.IconButton(action.IconSpec{
			Key:      fmt.Sprintf("ssh-imp-chk-%d", idx),
			Icon:     checkIcon,
			Label:    func() string { return row.Name },
			Size:     20,
			IconSize: 14,
			Disabled: func() bool { return !canToggle },
			OnClick:  func() { ctrl.toggleImportRowSelection(gen, rowIdx) },
		})
		ui.Text(fmt.Sprintf("#%d %s (%s@%s)", row.RowNum, row.Name, row.User, formatEndpoint(row.Address, row.Port))).Style(
			s.FontSize(theme.FontCaption), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
			s.TextColor(themeInk(r)),
		)
		if row.Reason != "" {
			tone := display.BadgeDanger
			if row.Duplicate {
				tone = display.BadgeWarning
			}
			display.Badge(display.BadgeSpec{
				Key:  fmt.Sprintf("ssh-imp-rsn-%d", idx),
				Text: func() string { return row.Reason },
				Tone: tone,
			})
		}
	})
}
