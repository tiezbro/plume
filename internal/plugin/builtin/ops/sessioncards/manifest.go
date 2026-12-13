// manifest.go 定义 plume.session-status-cards 的 v2 清单声明、多语界面文案、
// native_settings 声明式表单文档构建与开关动作值解析。
package sessioncards

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	defaultPluginVersion = "1.0.0"
	pluginPriority       = 55
	settingsKVKey        = "settings"
	settingsDocID        = "settings"
	sessionMarkSlotID    = "session-cards-mark"
	toggleShowTimerID    = "show_timer"
	toggleClearDoneID    = "clear_done_on_view"
	maxOpaqueSurfaceLen  = 128
)

type cardTexts struct {
	settingsSection   string
	showTimerTitle    string
	showTimerDetail   string
	clearOnViewTitle  string
	clearOnViewDetail string
	approvalTip       string
	doneUnreadTip     string
}

func textsForLocale(locale string) cardTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return cardTexts{
			settingsSection:   "Sidebar session cards",
			showTimerTitle:    "Show duration pill",
			showTimerDetail:   "Show the turn elapsed/completion duration (MM:SS) in approval and completed pills",
			clearOnViewTitle:  "Clear green state after viewing",
			clearOnViewDetail: "When off, recently completed sessions keep their green card until the next turn",
			approvalTip:       "Waiting for approval",
			doneUnreadTip:     "Completed · unread",
		}
	}
	return cardTexts{
		settingsSection:   "侧栏会话卡片",
		showTimerTitle:    "显示耗时胶囊",
		showTimerDetail:   "在待审批与已完成卡片中显示本轮耗时胶囊（MM:SS）",
		clearOnViewTitle:  "查看会话后清除完成绿框",
		clearOnViewDetail: "关闭后，刚完成的会话在下次发送前会继续保留绿色完成卡片",
		approvalTip:       "等待你的批准",
		doneUnreadTip:     "已完成 · 未查看",
	}
}

func normalizeIdentity(id pluginapi.Identity) pluginapi.Identity {
	id.ID = strings.TrimSpace(id.ID)
	if id.ID == "" {
		id.ID = PluginID
	}
	id.Version = strings.TrimSpace(id.Version)
	if id.Version == "" {
		id.Version = defaultPluginVersion
	}
	if id.API == (pluginapi.VersionRange{}) {
		id.API = pluginapi.V2_2Range
	}
	return id
}

func cloneSettingsPtr(src *Settings) *Settings {
	if src == nil {
		return nil
	}
	cp := Settings{}
	if src.ShowTimer != nil {
		cp.ShowTimer = BoolPtr(*src.ShowTimer)
	}
	if src.ClearDoneOnView != nil {
		cp.ClearDoneOnView = BoolPtr(*src.ClearDoneOnView)
	}
	return &cp
}

func buildManifest(id pluginapi.Identity) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id.ID,
		Version:         id.Version,
		DisplayName:     "会话状态卡片",
		Description:     "为待审批会话展示琥珀色描边卡片与定格计时胶囊、为已完成会话展示绿色卡片与耗时胶囊，运行中保持原生样式。",
		API:             id.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnStartup,
			Reason: "Observe session status changes and publish sidebar status cards at startup",
		},
		Observe: pluginapi.StewardObserveAll,
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish sidebar session status cards and native settings form",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Read persisted session status card preferences",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist session status card preferences and migrate legacy settings",
			},
			{
				Name:   pluginapi.CapSessionObserveAll,
				Reason: "Observe session turn and approval transitions across all sessions",
			},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:  pluginapi.UISlotSessionMark,
				ID:    sessionMarkSlotID,
				Title: "会话状态卡片",
				Icon:  "sparkles",
				Order: pluginPriority,
			},
			{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    settingsDocID,
				Title: "侧栏会话卡片",
				Icon:  "sparkles",
				Order: pluginPriority,
			},
		},
	}
}

func buildSettingsDocument(locale string, cfg Settings) uischema.Document {
	txt := textsForLocale(locale)
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            settingsDocID,
		Title:         txt.settingsSection,
		Priority:      pluginPriority,
		Nodes: []uischema.Node{
			{
				Kind:           uischema.NodeToggle,
				ID:             toggleShowTimerID,
				Label:          txt.showTimerTitle,
				Tooltip:        txt.showTimerDetail,
				Value:          cfg.EffectiveShowTimer(),
				SubmitOnChange: true,
			},
			{
				Kind:           uischema.NodeToggle,
				ID:             toggleClearDoneID,
				Label:          txt.clearOnViewTitle,
				Tooltip:        txt.clearOnViewDetail,
				Value:          cfg.EffectiveClearDoneOnView(),
				SubmitOnChange: true,
			},
		},
	}
}

func applySettingsAction(cur Settings, values map[string]json.RawMessage) (Settings, error) {
	next := Settings{
		ShowTimer:       BoolPtr(cur.EffectiveShowTimer()),
		ClearDoneOnView: BoolPtr(cur.EffectiveClearDoneOnView()),
	}
	if v, ok, err := readBoolValue(values, toggleShowTimerID, "showTimer"); err != nil {
		return Settings{}, err
	} else if ok {
		next.ShowTimer = BoolPtr(v)
	}
	if v, ok, err := readBoolValue(values, toggleClearDoneID, "clearDoneOnView"); err != nil {
		return Settings{}, err
	} else if ok {
		next.ClearDoneOnView = BoolPtr(v)
	}
	return next, nil
}

func readBoolValue(values map[string]json.RawMessage, keys ...string) (bool, bool, error) {
	for _, k := range keys {
		raw, ok := values[k]
		if !ok || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return false, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, "settings toggle value must be boolean")
		}
		return b, true, nil
	}
	return false, false, nil
}
