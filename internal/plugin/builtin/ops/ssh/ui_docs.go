// ui_docs.go 构造 plume.ssh 独立偏好设置（native_settings）声明式文档。
package ssh

import (
	"fmt"
	"strconv"

	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	ctrlDefaultTimeoutSec = "ssh_default_timeout_sec"
	ctrlAutoPauseMetrics  = "ssh_auto_pause_metrics"
	ctrlTerminalFontSize  = "ssh_terminal_font_size"
	actionSaveSettings    = "ssh_save_settings"
	actionResetSettings   = "ssh_reset_settings"
)

var terminalFontSizes = []int{11, 12, 13, 14, 15, 16, 18, 20}

func buildSettingsDocument(locale string, cfg Settings, statusMsg string, statusTone uischema.Tone) uischema.Document {
	txt := textsForLocale(locale)
	norm := cfg.Normalize()

	nodes := make([]uischema.Node, 0, 6)
	if msg := sanitizeSingleLine(statusMsg, uischema.MaxTextRunes); msg != "" {
		tone := statusTone
		if !tone.Valid() {
			tone = uischema.ToneInfo
		}
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeCallout,
			Text: msg,
			Tone: tone,
		})
	}

	fontOpts := make([]uischema.Option, 0, len(terminalFontSizes)+1)
	selectedFontOpt := fontSizeOptionID(norm.TerminalFontSize)
	foundFont := false
	for _, sz := range terminalFontSizes {
		if sz == norm.TerminalFontSize {
			foundFont = true
		}
		fontOpts = append(fontOpts, uischema.Option{
			ID:    fontSizeOptionID(sz),
			Label: fmt.Sprintf("%d px", sz),
		})
	}
	if !foundFont {
		fontOpts = append(fontOpts, uischema.Option{
			ID:    selectedFontOpt,
			Label: fmt.Sprintf("%d px", norm.TerminalFontSize),
		})
	}

	nodes = append(nodes,
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlDefaultTimeoutSec,
			Label:       txt.timeoutLabel,
			Value:       strconv.Itoa(norm.DefaultTimeoutSec),
			Placeholder: txt.timeoutPlaceholder,
		},
		uischema.Node{
			Kind:           uischema.NodeToggle,
			ID:             ctrlAutoPauseMetrics,
			Label:          txt.autoPauseLabel,
			Value:          norm.AutoPauseMetricsOnBlur,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:           uischema.NodeSelect,
			ID:             ctrlTerminalFontSize,
			Label:          txt.fontSizeLabel,
			Value:          selectedFontOpt,
			Options:        fontOpts,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:  uischema.NodeRow,
			Gap:   8,
			Align: "center",
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeButton,
					ID:    actionSaveSettings,
					Label: txt.saveBtn,
					Style: uischema.StylePrimary,
				},
				{
					Kind:  uischema.NodeButton,
					ID:    actionResetSettings,
					Label: txt.resetBtn,
					Style: uischema.StyleGhost,
				},
			},
		},
	)

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            settingsSlotID,
		Title:         txt.settingsTitle,
		Subtitle:      txt.settingsSubtitle,
		Priority:      sshSlotOrder,
		Icon:          sshIconName,
		Nodes:         nodes,
	}
}
