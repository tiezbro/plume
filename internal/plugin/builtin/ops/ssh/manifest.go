// manifest.go 定义 plume.ssh 导出契约常量、v2.2 清单声明、工具 JSON Schema 以及插件 KV 偏好设置读写。
package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

// 导出契约常量：保留插件标识、侧栏独立页 ID、Agent 工具名与运维助手会话归属标识。
const (
	// PluginID 为 SSH 运维台内置纯契约插件保留标识。
	PluginID = "plume.ssh"
	// RailPageID 为左侧活动栏 SSH 独立页槽位标识。
	RailPageID = "ssh"
	// SidebarSlotID 为 SSH 独立页专属侧栏槽位标识。
	SidebarSlotID = "ssh-hosts"
	// ToolNameSessions 为列举脱敏活跃会话、已保存主机与本机 ~/.ssh/config 摘要的只读工具名。
	ToolNameSessions = "ssh_sessions"
	// ToolNameConnect 为按已保存主机 ID 或本机 ~/.ssh/config 别名建立 SSH 会话的工具名（严守 TOFU）。
	ToolNameConnect = "ssh_connect"
	// ToolNameRun 为经强制人工审批在远端会话执行单条命令的工具名。
	ToolNameRun = "ssh_run"
	// AssistantOwnerID 为独立 SSH 运维助手会话归属标识。
	AssistantOwnerID = "plume.ssh"

	// DefaultCommandTimeoutSec 为 ssh_run 默认命令执行超时秒数。
	DefaultCommandTimeoutSec = 60
	// MinCommandTimeoutSec 为允许配置的最小命令执行超时秒数。
	MinCommandTimeoutSec = 5
	// MaxCommandTimeoutSec 为允许配置的最大命令执行超时秒数。
	MaxCommandTimeoutSec = 1800

	// DefaultTerminalFontSize 为默认终端字号（px）。
	DefaultTerminalFontSize = 13
	// MinTerminalFontSize 为允许配置的最小终端字号（px）。
	MinTerminalFontSize = 10
	// MaxTerminalFontSize 为允许配置的最大终端字号（px）。
	MaxTerminalFontSize = 24

	// SettingsKVKey 为 plume.ssh 轻量偏好配置在插件 KV 中的持久键名。
	SettingsKVKey = "ssh.settings.v1"

	defaultPluginVersion = "1.0.0"
	sshSlotOrder         = 40
	sshInterceptorOrder  = 40
	settingsSlotID       = "settings"
	sshIconName          = "server"
)

// Settings 描述 plume.ssh 经插件 KV 持久化的轻量运行时偏好配置（零敏感字段）。
type Settings struct {
	DefaultTimeoutSec      int  `json:"defaultTimeoutSec"`
	AutoPauseMetricsOnBlur bool `json:"autoPauseMetricsOnBlur"`
	TerminalFontSize       int  `json:"terminalFontSize"`
}

// DefaultSettings 返回 plume.ssh 的默认偏好配置。
func DefaultSettings() Settings {
	return Settings{
		DefaultTimeoutSec:      DefaultCommandTimeoutSec,
		AutoPauseMetricsOnBlur: true,
		TerminalFontSize:       DefaultTerminalFontSize,
	}
}

// Normalize 将偏好配置字段钳制到合法安全区间。
func (c Settings) Normalize() Settings {
	if c.DefaultTimeoutSec < MinCommandTimeoutSec || c.DefaultTimeoutSec > MaxCommandTimeoutSec {
		c.DefaultTimeoutSec = DefaultCommandTimeoutSec
	}
	if c.TerminalFontSize < MinTerminalFontSize || c.TerminalFontSize > MaxTerminalFontSize {
		c.TerminalFontSize = DefaultTerminalFontSize
	}
	return c
}

var sshSessionsInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"group": {
			"type": "string",
			"description": "Optional host group name filter."
		},
		"query": {
			"type": "string",
			"description": "Optional search keyword to filter saved hosts."
		},
		"offset": {
			"type": "integer",
			"minimum": 0,
			"description": "Optional pagination offset for saved hosts."
		},
		"limit": {
			"type": "integer",
			"minimum": 1,
			"maximum": 200,
			"description": "Optional maximum saved hosts to return (default 50, max 200)."
		}
	}
}`)

var sshConnectInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"host_id": {
			"type": "string",
			"description": "Saved SSH host ID returned by ssh_sessions."
		},
		"name": {
			"type": "string",
			"description": "Saved host name or address keyword to match and connect."
		},
		"config_alias": {
			"type": "string",
			"description": "Alias from local ~/.ssh/config (returned in ssh_sessions localConfigHosts) to import and connect."
		}
	}
}`)

var sshRunInputSchema = json.RawMessage(`{
	"type": "object",
	"properties": {
		"session_id": {
			"type": "string",
			"description": "Active SSH session/connection ID returned by ssh_sessions."
		},
		"connection_id": {
			"type": "string",
			"description": "Alias for session_id: active SSH connection ID returned by ssh_sessions."
		},
		"command": {
			"type": "string",
			"description": "Shell command proposed for remote execution (always requires human approval)."
		},
		"timeout_sec": {
			"type": "integer",
			"minimum": 1,
			"maximum": 1800,
			"description": "Optional timeout in seconds (1-1800, defaults to configured SSH default timeout)."
		}
	},
	"required": ["command"]
}`)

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

func buildManifest(id pluginapi.Identity) pluginapi.Manifest {
	return pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              id.ID,
		Version:         id.Version,
		DisplayName:     "SSH",
		Description:     "通过宿主特权引擎管理加密 SSH 主机、原生终端会话、SFTP 文件传输与强制人工审批运维助手。",
		API:             id.API,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation: pluginapi.ActivationSpec{
			Mode:   pluginapi.ActivationOnStartup,
			Reason: "Restore lightweight SSH preferences from KV and serve terminal_session views without network calls on startup",
		},
		Capabilities: []pluginapi.CapabilityGrant{
			{
				Name:   pluginapi.CapSSH,
				Reason: "Delegate encrypted host vault, TOFU connections, mandatory command approval, metrics, and SFTP operations to host SSH engine",
			},
			{
				Name:   pluginapi.CapSessionsRead,
				Reason: "Verify session owner is plume.ssh before injecting SSH ops prompt context or executing SSH tools",
			},
			{
				Name:   pluginapi.CapStoreRead,
				Reason: "Read persisted SSH runtime preferences from plugin KV store",
			},
			{
				Name:   pluginapi.CapStoreWrite,
				Reason: "Persist SSH runtime preferences into plugin KV store",
			},
			{
				Name:   pluginapi.CapSettingsRead,
				Reason: "Read host-managed SSH plugin settings when configured",
			},
			{
				Name:   pluginapi.CapSettingsWrite,
				Reason: "Write host-managed SSH plugin settings when updated",
			},
			{
				Name:   pluginapi.CapUIPublish,
				Reason: "Publish SSH native settings and terminal_session state events",
			},
			{
				Name:   pluginapi.CapUIHostAction,
				Reason: "Trigger host notifications or panel navigation from SSH UI interactions",
			},
		},
		Tools: []pluginapi.ToolDef{
			{
				Name:        ToolNameSessions,
				Title:       "SSH Sessions",
				Description: "List active SSH terminal sessions, saved hosts, and sanitized entries discovered from local ~/.ssh/config (never contains passwords or private keys) so you can identify host_id, config_alias, or session_id before calling ssh_connect or ssh_run.",
				ReadOnly:    true,
				InputSchema: append(json.RawMessage(nil), sshSessionsInputSchema...),
			},
			{
				Name:        ToolNameConnect,
				Title:       "SSH Connect",
				Description: "Connect to a saved SSH host by host_id/name or import and connect a host alias from local ~/.ssh/config. Reuses an already connected session for that host. If the host key is unknown, triggers the mandatory TOFU confirmation dialog for the operator and never bypasses fingerprint verification.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), sshConnectInputSchema...),
			},
			{
				Name:        ToolNameRun,
				Title:       "SSH Run",
				Description: "Propose and run a single shell command on an active SSH session. Every invocation requires explicit human approval and the operator may edit the command before execution. If outcome is unknown (timeout, disconnect, or truncated output), NEVER automatically retry.",
				ReadOnly:    false,
				InputSchema: append(json.RawMessage(nil), sshRunInputSchema...),
			},
		},
		Interceptors: []pluginapi.InterceptorDecl{
			{
				Hook:  pluginapi.InterceptModelContext,
				Phase: pluginapi.PhaseBefore,
				Order: sshInterceptorOrder,
			},
		},
		UISlots: []pluginapi.UISlotDecl{
			{
				Kind:  pluginapi.UISlotPage,
				ID:    RailPageID,
				Title: "SSH",
				Icon:  sshIconName,
				Order: sshSlotOrder,
			},
			{
				Kind:   pluginapi.UISlotPageSidebar,
				ID:     SidebarSlotID,
				PageID: RailPageID,
				Title:  "SSH Hosts",
				Icon:   sshIconName,
			},
			{
				Kind:  pluginapi.UISlotNativeSettings,
				ID:    settingsSlotID,
				Title: "SSH",
				Icon:  sshIconName,
				Order: sshSlotOrder,
			},
		},
	}
}

// ParseSettingsFontSize 从插件 KV 原始 JSON 中解析合法的终端字号（px）。
func ParseSettingsFontSize(raw []byte) (float32, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return 0, false
	}
	var cfg Settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return 0, false
	}
	if cfg.TerminalFontSize < MinTerminalFontSize || cfg.TerminalFontSize > MaxTerminalFontSize {
		return 0, false
	}
	return float32(cfg.TerminalFontSize), true
}

func loadSettings(ctx context.Context, host *pluginsdk.Host) Settings {
	def := DefaultSettings()
	if host == nil {
		return def
	}
	raw, found, err := host.Store().Get(ctx, SettingsKVKey)
	if err != nil || !found || len(bytes.TrimSpace(raw)) == 0 {
		return def
	}
	// 用默认值初始化再解组，确保历史版本缺失字段回退至默认行为。
	cfg := def
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return def
	}
	return cfg.Normalize()
}

func saveSettings(ctx context.Context, host *pluginsdk.Host, cfg Settings) error {
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	return host.Store().Set(ctx, SettingsKVKey, cfg.Normalize())
}
