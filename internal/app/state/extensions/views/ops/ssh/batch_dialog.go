// batch_dialog.go 1:1 复刻 c9e681b7 多机两段确认批量命令执行弹窗与受控 Excel 模板导出触发。
package ssh

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

type batchModalState struct {
	Gen             uint64
	SelectedHostIDs map[string]bool
	Command         string
	Snapshot        *BatchSnapshot
	Running         bool
	Results         []BatchResult
	ErrText         string
	Scroll          *ui.ScrollState
}

func (ctrl *pageCtrl) exportTemplate() {
	if ctrl.disposed || ctrl.deps.PickLocalPaths == nil || ctrl.deps.ExportTemplate == nil {
		return
	}
	opts := LocalPathPickOptions{
		Directory: true,
		Title:     peekMessages(ctrl.ctx).SshHostsExportTemplate(),
	}
	ctrl.deps.PickLocalPaths(opts, func(paths []string, err error) {
		if ctrl.disposed {
			return
		}
		if err != nil {
			ctrl.notifyToast(err.Error(), true)
			return
		}
		if len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		ctrl.deps.ExportTemplate(strings.TrimSpace(paths[0]), func(targetPath string, exportErr error) {
			if ctrl.disposed {
				return
			}
			if exportErr != nil {
				ctrl.notifyToast(exportErr.Error(), true)
				return
			}
			if trimmed := strings.TrimSpace(targetPath); trimmed != "" {
				ctrl.notifyToast(peekMessages(ctrl.ctx).SshHostsExportTemplate()+": "+trimmed, false)
			}
		})
	})
}

func (ctrl *pageCtrl) openBatchModal() {
	if ctrl.disposed {
		return
	}
	sel := map[string]bool{}
	for _, ss := range ctrl.ws.sessions {
		if ss.Connected && ss.HostID != "" {
			sel[ss.HostID] = true
		}
	}
	ctrl.batchGen++
	ctrl.batchModal = &batchModalState{
		Gen:             ctrl.batchGen,
		SelectedHostIDs: sel,
	}
	bumpRev(ctrl.batchRev)
}

func (ctrl *pageCtrl) closeBatchModal() {
	ctrl.batchGen++
	ctrl.batchModal = nil
	bumpRev(ctrl.batchRev)
}

func (ctrl *pageCtrl) prepareBatchSnapshot(gen uint64) {
	d := ctrl.batchModal
	if ctrl.disposed || d == nil || d.Gen != gen || d.Running {
		return
	}
	if ctrl.deps.PrepareBatch == nil {
		d.ErrText = "batch execution unavailable"
		bumpRev(ctrl.batchRev)
		return
	}
	var ids []string
	for _, h := range ctrl.ws.hosts {
		if d.SelectedHostIDs[h.ID] {
			ids = append(ids, h.ID)
		}
	}
	for id, on := range d.SelectedHostIDs {
		if !on {
			continue
		}
		seen := false
		for _, cur := range ids {
			if cur == id {
				seen = true
				break
			}
		}
		if !seen {
			ids = append(ids, id)
		}
	}
	snap, err := ctrl.deps.PrepareBatch(ids, d.Command)
	if err != nil {
		d.ErrText = err.Error()
		bumpRev(ctrl.batchRev)
		return
	}
	d.Snapshot = &snap
	d.Results = nil
	d.ErrText = ""
	bumpRev(ctrl.batchRev)
}

func (ctrl *pageCtrl) executeBatchModal(gen uint64) {
	d := ctrl.batchModal
	if ctrl.disposed || d == nil || d.Gen != gen || d.Running || d.Snapshot == nil {
		return
	}
	if ctrl.deps.ExecuteBatch == nil {
		d.ErrText = "batch execution unavailable"
		bumpRev(ctrl.batchRev)
		return
	}
	snap := *d.Snapshot
	d.Running = true
	d.ErrText = ""
	bumpRev(ctrl.batchRev)

	ctrl.deps.ExecuteBatch(snap, func(results []BatchResult, err error) {
		// 严格核验挂载态与世代号，防止弹窗关闭后迟到结果复活模态窗。
		if ctrl.disposed || ctrl.batchModal == nil || ctrl.batchModal.Gen != gen {
			return
		}
		d.Running = false
		if err != nil {
			d.ErrText = err.Error()
			bumpRev(ctrl.batchRev)
			return
		}
		d.Results = results
		d.ErrText = ""
		bumpRev(ctrl.batchRev)
	})
}

func buildBatchModalOverlay(ctrl *pageCtrl) {
	c := ui.Current()
	type batchModalKey struct {
		gen      uint64
		hasSnap  bool
		running  bool
		resCount int
		errText  string
		loc      string
	}
	ui.DynamicOn(func() batchModalKey {
		_ = ctrl.batchRev.Get()
		d := ctrl.batchModal
		if d == nil {
			return batchModalKey{}
		}
		loc := "zh-Hans"
		if c != nil {
			loc = c.Locale()
		}
		return batchModalKey{
			gen:      d.Gen,
			hasSnap:  d.Snapshot != nil,
			running:  d.Running,
			resCount: len(d.Results),
			errText:  d.ErrText,
			loc:      loc,
		}
	}, func(k batchModalKey) {
		if k.gen == 0 || ctrl.batchModal == nil || ctrl.batchModal.Gen != k.gen {
			return
		}
		buildBatchModal(ctrl, locales.In(k.loc), ctrl.batchModal)
	})
}

func buildBatchModal(ctrl *pageCtrl, lm locales.Messages, d *batchModalState) {
	r := theme.Reader()
	gen := d.Gen
	selRev := ui.NewSignal(uint64(0))
	cmdSig := ui.NewSignal(d.Command)
	closeFn := func() {
		if !d.Running {
			ctrl.closeBatchModal()
		}
	}

	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey:  "ssh-batch-dialog",
		Label:      func() string { return lm.SshBatchTitle() },
		Width:      620,
		BlockClose: func() bool { return d.Running },
		OnClose:    closeFn,
		Body: func() {
			ui.Column().Key("ssh-batch-body").Style(s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10)).Children(func() {
				ui.Text(lm.SshBatchTitle()).Style(
					s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
					s.TextColor(themeInk(r)),
				)
				ui.Text(lm.SshBatchHint()).Style(
					s.FontSize(theme.FontMicro), s.LineHeight(1.4),
					s.TextColor(themeMuted(r)),
				)

				if d.Snapshot == nil {
					buildBatchStageSelect(ctrl, lm, d, selRev, cmdSig)
				} else {
					buildBatchStageSnapshot(d)
				}

				if d.ErrText != "" {
					ui.Text(d.ErrText).Key("ssh-batch-err").Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(themeDanger(r)),
					)
				}

				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(theme.Space8)).Children(func() {
					overlay.DialogActionButton("ssh-batch-cancel", lm.CommonCancel(), overlay.DialogToneSecondary, d.Running, closeFn)
					if d.Snapshot == nil {
						overlay.DialogActionButton(
							"ssh-batch-preview",
							lm.SshBatchPreview(),
							overlay.DialogTonePrimary,
							false,
							func() { ctrl.prepareBatchSnapshot(gen) },
						)
					} else {
						overlay.DialogActionButton(
							"ssh-batch-run",
							lm.SshBatchConfirm(),
							overlay.DialogToneDanger,
							d.Running,
							func() { ctrl.executeBatchModal(gen) },
						)
					}
				})
			})
		},
	})
}

func buildBatchStageSelect(ctrl *pageCtrl, lm locales.Messages, d *batchModalState, selRev *ui.Signal[uint64], cmdSig *ui.Signal[string]) {
	ui.DynamicOn(ctrl.ws.hostsRev.Get, func(_ uint64) {
		hosts := ctrl.ws.hosts
		ui.Row().Key("ssh-batch-hosts").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
			for _, h := range hosts {
				hid := h.ID
				action.Chip(action.ChipSpec{
					Key:   "ssh-bh-" + hid,
					Label: fmt.Sprintf("%s (%s@%s)", h.Name, h.User, h.Address),
					Selected: func() bool {
						_ = selRev.Get()
						return d.SelectedHostIDs[hid]
					},
					Accent: true,
					OnClick: func() {
						d.SelectedHostIDs[hid] = !d.SelectedHostIDs[hid]
						bumpRev(selRev)
					},
				})
			}
		})
	})
	form.TextField(form.TextFieldSpec{
		InputKey:    "ssh-batch-cmd",
		Value:       cmdSig,
		Label:       func() string { return lm.SshBatchCommandLabel() },
		Placeholder: func() string { return "uptime && df -h /" },
		OnChange:    func(v string) { d.Command = v },
	})
}

func buildBatchStageSnapshot(d *batchModalState) {
	r := theme.Reader()
	ui.Box().Key("ssh-batch-snap-wrap").Style(
		s.Width(s.Fill), s.Height(220), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		layout.NativeScroll("ssh-batch-scroll", ensureScroll(&d.Scroll), layout.NativeScrollOptions{}, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space8), s.Gap(theme.Space6)).Children(func() {
				ui.Text("$ "+d.Snapshot.Command).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
				)
				for i, tgt := range d.Snapshot.Targets {
					idx := i
					ui.Column().Key(fmt.Sprintf("ssh-bs-t-%d", idx)).Style(
						s.Width(s.Fill), s.Padding(theme.Space6), s.Gap(theme.Space2),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.Card))
						}),
					).Children(func() {
						ui.Text(fmt.Sprintf("%s · %s@%s · %s", tgt.Name, tgt.User, tgt.Addr, tgt.Fingerprint)).Style(
							s.FontSize(theme.FontMicro),
							s.TextColor(themeInk(r)),
						)
						if idx < len(d.Results) {
							res := d.Results[idx]
							ui.Text(fmt.Sprintf("[%s] %s %s", res.Status, res.Err, clipRunes(res.Output, 160))).Style(
								s.FontSize(theme.FontMicro),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
									if res.Status != "ok" {
										return cur.Danger
									}
									return cur.Ok
								})),
							)
						}
					})
				}
			})
		})
	})
}
