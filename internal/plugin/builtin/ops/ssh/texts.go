// texts.go 提供 plume.ssh 双语（zh-Hans / en）界面文案、徽章格式化、控件哈希与安全字符串清洗工具。
package ssh

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

type sshTexts struct {
	english              bool
	sidebarTitle         string
	sidebarSubtitle      string
	searchLabel          string
	searchPlaceholder    string
	searchBtn            string
	clearBtn             string
	groupLabel           string
	allGroupsOpt         string
	pinnedGroupTitle     string
	ungroupedTitle       string
	refreshBtn           string
	prevPageBtn          string
	nextPageBtn          string
	emptyHostsHint       string
	emptySearchHint      string
	settingsTitle        string
	settingsSubtitle     string
	timeoutLabel         string
	timeoutPlaceholder   string
	autoPauseLabel       string
	fontSizeLabel        string
	saveBtn              string
	resetBtn             string
	errInvalidTimeout    string
	msgSettingsSaved     string
	msgSettingsReset     string
	msgDisconnected      string
	msgHostRemoved       string
	msgHostKeyTrusted    string
	msgHostKeyPrompt     string
	msgApprovalApproved  string
	msgApprovalRejected  string
	msgRenamed           string
	msgDeleted           string
	msgTransferCancelled string
	msgRefreshed         string
}

func textsForLocale(locale string) sshTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return sshTexts{
			english:              true,
			sidebarTitle:         "SSH Hosts",
			sidebarSubtitle:      "Click a host to connect or focus an active terminal session.",
			searchLabel:          "Search Hosts",
			searchPlaceholder:    "Filter by name, address, user, or group",
			searchBtn:            "Search",
			clearBtn:             "Clear",
			groupLabel:           "Group",
			allGroupsOpt:         "All Groups",
			pinnedGroupTitle:     "Favorites",
			ungroupedTitle:       "Ungrouped",
			refreshBtn:           "Refresh",
			prevPageBtn:          "Prev",
			nextPageBtn:          "Next",
			emptyHostsHint:       "No saved SSH hosts yet.",
			emptySearchHint:      "No hosts match the current search filter.",
			settingsTitle:        "SSH",
			settingsSubtitle:     "Configure default command timeout, metrics polling behavior, and terminal font size.",
			timeoutLabel:         "Default Command Timeout (seconds)",
			timeoutPlaceholder:   "60 (range 5-1800)",
			autoPauseLabel:       "Pause remote metrics polling when page is hidden or unfocused",
			fontSizeLabel:        "Default Terminal Font Size",
			saveBtn:              "Save Settings",
			resetBtn:             "Reset Defaults",
			errInvalidTimeout:    "Timeout must be an integer between 5 and 1800 seconds.",
			msgSettingsSaved:     "SSH settings saved.",
			msgSettingsReset:     "SSH settings reset to defaults.",
			msgDisconnected:      "SSH session disconnected.",
			msgHostRemoved:       "SSH host removed.",
			msgHostKeyTrusted:    "Host key fingerprint trusted.",
			msgHostKeyPrompt:     "Unknown host key fingerprint requires verification before connecting.",
			msgApprovalApproved:  "Command approved.",
			msgApprovalRejected:  "Command rejected.",
			msgRenamed:           "Remote path renamed.",
			msgDeleted:           "Remote path deleted.",
			msgTransferCancelled: "SFTP transfer cancelled.",
			msgRefreshed:         "SSH state refreshed.",
		}
	}
	return sshTexts{
		english:              false,
		sidebarTitle:         "SSH 主机",
		sidebarSubtitle:      "点击主机建立连接或切换至已打开的终端会话。",
		searchLabel:          "搜索主机",
		searchPlaceholder:    "按名称、地址、用户名或分组筛选",
		searchBtn:            "搜索",
		clearBtn:             "清空",
		groupLabel:           "主机分组",
		allGroupsOpt:         "全部分组",
		pinnedGroupTitle:     "常用收藏",
		ungroupedTitle:       "未分组",
		refreshBtn:           "刷新",
		prevPageBtn:          "上一页",
		nextPageBtn:          "下一页",
		emptyHostsHint:       "暂无已保存的 SSH 主机。",
		emptySearchHint:      "未找到匹配的 SSH 主机。",
		settingsTitle:        "SSH 运维台",
		settingsSubtitle:     "配置默认命令执行超时、失焦暂停主机指标轮询与默认终端字号。",
		timeoutLabel:         "默认命令超时（秒）",
		timeoutPlaceholder:   "60（范围 5-1800）",
		autoPauseLabel:       "页面隐藏或窗口失焦时自动暂停监控指标轮询",
		fontSizeLabel:        "默认终端字号",
		saveBtn:              "保存设置",
		resetBtn:             "恢复默认",
		errInvalidTimeout:    "默认命令超时须为 5 至 1800 之间的整数秒。",
		msgSettingsSaved:     "SSH 设置已保存。",
		msgSettingsReset:     "已恢复默认 SSH 设置。",
		msgDisconnected:      "已断开 SSH 会话。",
		msgHostRemoved:       "已删除主机配置。",
		msgHostKeyTrusted:    "已信任主机公钥指纹。",
		msgHostKeyPrompt:     "首次连接检测到未知主机指纹，请先核验并确认信任。",
		msgApprovalApproved:  "已批准执行命令。",
		msgApprovalRejected:  "已拒绝执行命令。",
		msgRenamed:           "已完成远端重命名。",
		msgDeleted:           "已删除远端路径。",
		msgTransferCancelled: "已取消 SFTP 传输任务。",
		msgRefreshed:         "已刷新 SSH 状态。",
	}
}

func fontSizeOptionID(sz int) string {
	return fmt.Sprintf("font_%d", sz)
}

func parseFontSizeOption(optID string) (int, bool) {
	raw := strings.TrimPrefix(strings.TrimSpace(optID), "font_")
	n, err := strconv.Atoi(raw)
	if err != nil || n < MinTerminalFontSize || n > MaxTerminalFontSize {
		return 0, false
	}
	return n, true
}

func formatLiveSessionsBadge(txt sshTexts, n int) string {
	if txt.english {
		return fmt.Sprintf("%d live", n)
	}
	return fmt.Sprintf("%d 活跃连接", n)
}

func formatHostsCountBadge(txt sshTexts, n int) string {
	if txt.english {
		return fmt.Sprintf("%d hosts", n)
	}
	return fmt.Sprintf("%d 台主机", n)
}

func liveBadgeTone(n int) uischema.Tone {
	if n > 0 {
		return uischema.ToneSuccess
	}
	return uischema.ToneNeutral
}

func shortControlHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

func sanitizeSingleLine(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	runes := 0
	for _, r := range s {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || r < 0x20 || r == ' ' || r == '\t' {
			if !prevSpace {
				if runes >= maxRunes {
					break
				}
				b.WriteByte(' ')
				runes++
				prevSpace = true
			}
			continue
		}
		if runes >= maxRunes {
			break
		}
		b.WriteRune(r)
		runes++
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

func sanitizeMultiline(s string, maxBytes int) string {
	var b strings.Builder
	for _, r := range s {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r < 0x20 && r != '\n' && r != '\r' && r != '\t') {
			continue
		}
		if b.Len()+len(string(r)) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func readStringValue(values map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return "", false
	}
	var out string
	if json.Unmarshal(raw, &out) != nil {
		return "", false
	}
	return out, true
}

func readBoolValue(values map[string]json.RawMessage, key string) (bool, bool) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return false, false
	}
	var out bool
	if json.Unmarshal(raw, &out) != nil {
		return false, false
	}
	return out, true
}
