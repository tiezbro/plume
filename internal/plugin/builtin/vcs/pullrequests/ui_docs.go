// ui_docs.go 构造双语界面文案以及 native_settings、env_section、start_pane_item 原生轻槽位声明式文档。
package pullrequests

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	maxVisibleAccts  = 10
	startPaneMaxSub  = 140
	ctrlFormPlatform = "form_platform"
	ctrlFormBaseURL  = "form_base_url"
	ctrlFormLabel    = "form_label"
	ctrlFormToken    = "form_token"
	actionSaveAcct   = "save_account"
	actionCancelEdit = "cancel_edit"
	actionRefreshPRs = "refresh_prs"
	actionOpenPRPage = "open_pull_requests"
	actionOpenEnvPR  = "open_pr_page"
	prefixToggleAcct = "toggle_"
	prefixEditAcct   = "edit_"
	prefixDeleteAcct = "delete_"
)

type settingsFormState struct {
	EditingID  string
	Platform   Platform
	BaseURL    string
	Label      string
	StatusMsg  string
	StatusTone uischema.Tone
}

type prTexts struct {
	english             bool
	pageTitle           string
	settingsTitle       string
	settingsSubtitle    string
	envTitle            string
	startPaneTitle      string
	noAccountsHint      string
	noPRsHint           string
	addAccountTitle     string
	editAccountTitle    string
	platformLabel       string
	baseURLLabel        string
	baseURLPlaceholder  string
	labelFieldLabel     string
	labelPlaceholder    string
	tokenFieldLabel     string
	tokenPlaceholderAdd string
	tokenPlaceholderEd  string
	saveBtn             string
	updateBtn           string
	cancelEditBtn       string
	refreshBtn          string
	editBtn             string
	deleteBtn           string
	enabledToggleLabel  string
	tokenSavedBadge     string
	tokenMissingBadge   string
	openPageBtn         string
	moreAccountsNote    string
	actionReviewAgent   string
	actionApprove       string
	actionReqChanges    string
	actionComment       string
	actionMarkRead      string
	actionMarkUnread    string
	actionOpenBrowser   string
	checkPassed         string
	checkFailed         string
	checkPending        string
	checkNone           string
	badgeWaiting        string
	badgeAuthored       string
	badgeReviewed       string
	badgeCurrentRepo    string
	savedNotice         string
	deletedNotice       string
	refreshedNotice     string
}

func textsForLocale(locale string) prTexts {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return prTexts{
			english:             true,
			pageTitle:           "Pull Requests",
			settingsTitle:       "Code Hosting",
			settingsSubtitle:    "Connect GitHub, GitLab, Gitee, or Gitea accounts via encrypted PATs.",
			envTitle:            "Pull Requests",
			startPaneTitle:      "Pull Requests",
			noAccountsHint:      "No code hosting accounts connected yet. Add an account in Settings > Code Hosting.",
			noPRsHint:           "No pull requests match the current filter.",
			addAccountTitle:     "Add Hosting Account",
			editAccountTitle:    "Edit Hosting Account",
			platformLabel:       "Platform",
			baseURLLabel:        "Instance URL",
			baseURLPlaceholder:  "https://github.com",
			labelFieldLabel:     "Display Label (optional)",
			labelPlaceholder:    "Work / Personal",
			tokenFieldLabel:     "Personal Access Token (PAT)",
			tokenPlaceholderAdd: "Paste token (encrypted before storage, never echoed back)",
			tokenPlaceholderEd:  "Leave blank to keep existing encrypted token",
			saveBtn:             "Verify & Save",
			updateBtn:           "Verify & Update",
			cancelEditBtn:       "Cancel Edit",
			refreshBtn:          "Refresh PRs",
			editBtn:             "Edit",
			deleteBtn:           "Delete",
			enabledToggleLabel:  "Enabled",
			tokenSavedBadge:     "Token Encrypted",
			tokenMissingBadge:   "No Token",
			openPageBtn:         "Open Pull Requests",
			moreAccountsNote:    "Additional accounts omitted from inline view.",
			actionReviewAgent:   "Review with Agent",
			actionApprove:       "Approve",
			actionReqChanges:    "Request Changes",
			actionComment:       "Add Comment",
			actionMarkRead:      "Mark as Read",
			actionMarkUnread:    "Mark as Unread",
			actionOpenBrowser:   "Open in Browser",
			checkPassed:         "Checks Passed",
			checkFailed:         "Checks Failed",
			checkPending:        "Checks Running",
			checkNone:           "No Checks",
			badgeWaiting:        "Review Requested",
			badgeAuthored:       "Authored",
			badgeReviewed:       "Reviewed",
			badgeCurrentRepo:    "Current Repo",
			savedNotice:         "Account verified and saved securely.",
			deletedNotice:       "Account and encrypted token removed.",
			refreshedNotice:     "Pull request list refreshed.",
		}
	}
	return prTexts{
		english:             false,
		pageTitle:           "拉取请求",
		settingsTitle:       "代码托管",
		settingsSubtitle:    "通过加密个人访问令牌连接 GitHub、GitLab、Gitee 与 Gitea 账号。",
		envTitle:            "拉取请求",
		startPaneTitle:      "拉取请求",
		noAccountsHint:      "尚未连接代码托管账号，请在「设置 › 代码托管」中添加账号。",
		noPRsHint:           "当前筛选条件下没有匹配的拉取请求。",
		addAccountTitle:     "添加代码托管账号",
		editAccountTitle:    "编辑代码托管账号",
		platformLabel:       "托管平台",
		baseURLLabel:        "实例地址",
		baseURLPlaceholder:  "https://github.com",
		labelFieldLabel:     "备注名称（可选）",
		labelPlaceholder:    "工作 / 个人",
		tokenFieldLabel:     "个人访问令牌（PAT）",
		tokenPlaceholderAdd: "粘贴 PAT（经宿主加密存储，永不明文回显）",
		tokenPlaceholderEd:  "留空则沿用已加密保存的令牌",
		saveBtn:             "验证并保存",
		updateBtn:           "验证并更新",
		cancelEditBtn:       "取消编辑",
		refreshBtn:          "立即刷新 PR",
		editBtn:             "编辑",
		deleteBtn:           "删除",
		enabledToggleLabel:  "启用",
		tokenSavedBadge:     "令牌已加密",
		tokenMissingBadge:   "未存令牌",
		openPageBtn:         "打开拉取请求",
		moreAccountsNote:    "其余账号因表单上限已省略显示。",
		actionReviewAgent:   "交给 Agent 审查",
		actionApprove:       "批准",
		actionReqChanges:    "请求修改",
		actionComment:       "发表评论",
		actionMarkRead:      "标为已读",
		actionMarkUnread:    "标为未读",
		actionOpenBrowser:   "在浏览器打开",
		checkPassed:         "检查通过",
		checkFailed:         "检查失败",
		checkPending:        "检查进行中",
		checkNone:           "无检查",
		badgeWaiting:        "等你审查",
		badgeAuthored:       "由我创建",
		badgeReviewed:       "已审查",
		badgeCurrentRepo:    "当前仓库",
		savedNotice:         "账号已验真并加密保存。",
		deletedNotice:       "账号及加密令牌已删除。",
		refreshedNotice:     "拉取请求列表已刷新。",
	}
}

func buildSettingsDocument(locale string, accounts []AccountView, form settingsFormState) uischema.Document {
	txt := textsForLocale(locale)
	plat := form.Platform
	if !ValidPlatform(plat) {
		plat = PlatformGitHub
	}
	meta := MetaFor(plat)
	baseURLVal := strings.TrimSpace(form.BaseURL)
	if baseURLVal == "" {
		baseURLVal = meta.DefaultBaseURL
	}

	var nodes []uischema.Node
	if msg := sanitizeUILine(form.StatusMsg, uischema.MaxTextRunes); msg != "" {
		tone := form.StatusTone
		if !tone.Valid() {
			tone = uischema.ToneInfo
		}
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeCallout,
			Text: msg,
			Tone: tone,
		})
	}

	if len(accounts) == 0 {
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeText,
			Text:  txt.noAccountsHint,
			Muted: true,
		})
	} else {
		shown := accounts
		if len(shown) > maxVisibleAccts {
			shown = shown[:maxVisibleAccts]
		}
		for _, acct := range shown {
			nodes = append(nodes, buildAccountRowNode(txt, acct))
		}
		if len(accounts) > len(shown) {
			nodes = append(nodes, uischema.Node{
				Kind:  uischema.NodeText,
				Text:  txt.moreAccountsNote,
				Muted: true,
			})
		}
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeRow,
			Gap:  8,
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeButton,
					ID:    actionRefreshPRs,
					Label: txt.refreshBtn,
					Style: uischema.StyleSecondary,
				},
			},
		})
	}

	formTitle := txt.addAccountTitle
	saveLabel := txt.saveBtn
	tokenPlaceholder := txt.tokenPlaceholderAdd
	if strings.TrimSpace(form.EditingID) != "" {
		formTitle = txt.editAccountTitle
		saveLabel = txt.updateBtn
		tokenPlaceholder = txt.tokenPlaceholderEd
	}

	scopesHint := meta.ScopesZH
	if txt.english {
		scopesHint = meta.ScopesEN
	}

	platformOptions := make([]uischema.Option, 0, len(AllPlatforms))
	for _, p := range AllPlatforms {
		platformOptions = append(platformOptions, uischema.Option{
			ID:    string(p),
			Label: MetaFor(p).DisplayName,
		})
	}

	actionRow := []uischema.Node{
		{
			Kind:  uischema.NodeButton,
			ID:    actionSaveAcct,
			Label: saveLabel,
			Style: uischema.StylePrimary,
		},
	}
	if strings.TrimSpace(form.EditingID) != "" {
		actionRow = append(actionRow, uischema.Node{
			Kind:  uischema.NodeButton,
			ID:    actionCancelEdit,
			Label: txt.cancelEditBtn,
			Style: uischema.StyleGhost,
		})
	}

	nodes = append(nodes,
		uischema.Node{Kind: uischema.NodeDivider, Label: formTitle},
		uischema.Node{
			Kind:           uischema.NodeSelect,
			ID:             ctrlFormPlatform,
			Label:          txt.platformLabel,
			Value:          string(plat),
			Options:        platformOptions,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlFormBaseURL,
			Label:       txt.baseURLLabel,
			Value:       sanitizeUILine(baseURLVal, uischema.MaxTextRunes),
			Placeholder: txt.baseURLPlaceholder,
		},
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlFormLabel,
			Label:       txt.labelFieldLabel,
			Value:       sanitizeUILine(form.Label, uischema.MaxLabelRunes),
			Placeholder: txt.labelPlaceholder,
		},
		// Value 恒为空串且 Secret=true，确保任何明文 PAT 绝不回显在设置文档载荷中。
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlFormToken,
			Label:       txt.tokenFieldLabel,
			Value:       "",
			Placeholder: tokenPlaceholder,
			Secret:      true,
		},
		uischema.Node{
			Kind:  uischema.NodeText,
			Text:  scopesHint,
			Href:  TokenCreateURL(plat, baseURLVal),
			Muted: true,
		},
		uischema.Node{
			Kind:     uischema.NodeRow,
			Gap:      8,
			Children: actionRow,
		},
	)

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            settingsSlotID,
		Title:         txt.settingsTitle,
		Subtitle:      txt.settingsSubtitle,
		Priority:      settingsSlotOrder,
		Icon:          prIconName,
		Nodes:         nodes,
	}
}

func buildAccountRowNode(txt prTexts, acct AccountView) uischema.Node {
	suffix := accountControlSuffix(acct.ID)
	tokBadge := txt.tokenSavedBadge
	tokTone := uischema.ToneSuccess
	if !acct.HasToken {
		tokBadge = txt.tokenMissingBadge
		tokTone = uischema.ToneWarning
	}
	sub := acct.BaseURL
	if strings.TrimSpace(acct.Username) != "" {
		sub = fmt.Sprintf("@%s · %s", acct.Username, acct.BaseURL)
	}
	return uischema.Node{
		Kind: uischema.NodeStack,
		Gap:  4,
		Children: []uischema.Node{
			{
				Kind:  uischema.NodeRow,
				Gap:   8,
				Align: "center",
				Wrap:  true,
				Children: []uischema.Node{
					{Kind: uischema.NodeText, Text: sanitizeUILine(acct.DisplayTitle(), uischema.MaxLabelRunes)},
					{Kind: uischema.NodeBadge, Text: MetaFor(acct.Platform).DisplayName, Tone: uischema.ToneNeutral},
					{Kind: uischema.NodeBadge, Text: tokBadge, Tone: tokTone},
				},
			},
			{
				Kind:  uischema.NodeText,
				Text:  sanitizeUILine(sub, uischema.MaxTooltipRunes),
				Muted: true,
			},
			{
				Kind:  uischema.NodeRow,
				Gap:   8,
				Align: "center",
				Children: []uischema.Node{
					{
						Kind:           uischema.NodeToggle,
						ID:             prefixToggleAcct + suffix,
						Label:          txt.enabledToggleLabel,
						Value:          acct.Enabled,
						SubmitOnChange: true,
					},
					{Kind: uischema.NodeButton, ID: prefixEditAcct + suffix, Label: txt.editBtn, Style: uischema.StyleSecondary},
					{Kind: uischema.NodeButton, ID: prefixDeleteAcct + suffix, Label: txt.deleteBtn, Style: uischema.StyleDanger},
				},
			},
		},
	}
}

func buildEnvSectionDocument(locale string, matched *PRSummary, repoMatchedCount int) uischema.Document {
	txt := textsForLocale(locale)
	if matched == nil {
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotEnvSection,
			ID:            envSlotID,
			Title:         txt.envTitle,
			Priority:      envSlotOrder,
			Position:      uischema.EnvPositionAfterTools,
			Icon:          prIconName,
			Disabled:      true,
		}
	}
	checkText, checkTone := checkLabelAndTone(txt, matched.Checks)
	rowTitle := sanitizeUILine(fmt.Sprintf("#%d %s", matched.Number, RedactText(matched.Title)), uischema.MaxLabelRunes)
	badge := checkText
	if repoMatchedCount > 1 {
		if txt.english {
			badge = fmt.Sprintf("%d PRs · %s", repoMatchedCount, checkText)
		} else {
			badge = fmt.Sprintf("%d 个 PR · %s", repoMatchedCount, checkText)
		}
	}
	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotEnvSection,
		ID:            envSlotID,
		Title:         txt.envTitle,
		Priority:      envSlotOrder,
		Position:      uischema.EnvPositionAfterTools,
		Badge:         sanitizeUILine(badge, uischema.MaxLabelRunes),
		Icon:          prIconName,
		Nodes: []uischema.Node{
			{
				Kind:  uischema.NodeRow,
				Gap:   8,
				Align: "center",
				Wrap:  true,
				Children: []uischema.Node{
					{Kind: uischema.NodeText, Text: rowTitle},
					{Kind: uischema.NodeBadge, Text: checkText, Tone: checkTone},
					{
						Kind:            uischema.NodeButton,
						ID:              actionOpenEnvPR,
						Label:           txt.openPageBtn,
						Style:           uischema.StyleGhost,
						RequiresGesture: true,
					},
				},
			},
		},
	}
}

func buildStartPaneItem(locale string, items []PRSummary, unreadCount int, repoHead RepoHeadInfo) (uischema.StartPaneItem, bool) {
	if len(items) == 0 {
		return uischema.StartPaneItem{}, false
	}
	txt := textsForLocale(locale)
	waitingCount := 0
	var featured *PRSummary
	var maxUpdated int64
	for i := range items {
		pr := &items[i]
		if pr.HasGroup(GroupWaitingReview) {
			waitingCount++
		}
		if ts := pr.UpdatedAt.UTC().Unix(); ts > maxUpdated {
			maxUpdated = ts
		}
		if featured == nil {
			featured = pr
			continue
		}
		curRepoMatch := repoHead.OriginURL != "" && MatchRemoteToPR(repoHead.OriginURL, pr.BaseURL, pr.RepoFullName)
		featRepoMatch := repoHead.OriginURL != "" && MatchRemoteToPR(repoHead.OriginURL, featured.BaseURL, featured.RepoFullName)
		if curRepoMatch && !featRepoMatch {
			featured = pr
		} else if curRepoMatch == featRepoMatch && pr.HasGroup(GroupWaitingReview) && !featured.HasGroup(GroupWaitingReview) {
			featured = pr
		}
	}

	badge := formatStartPaneBadge(txt, waitingCount, unreadCount, len(items))
	tone := uischema.ToneInfo
	if waitingCount > 0 || unreadCount > 0 {
		tone = uischema.ToneWarning
	}
	subtitle := sanitizeUILine(
		fmt.Sprintf("%s #%d %s", RedactText(featured.RepoFullName), featured.Number, RedactText(featured.Title)),
		startPaneMaxSub,
	)
	if maxUpdated < 0 {
		maxUpdated = 0
	}
	return uischema.StartPaneItem{
		ID:           startPaneSlotID,
		Kind:         startPaneKindPR,
		Title:        txt.startPaneTitle,
		Subtitle:     subtitle,
		Badge:        badge,
		Icon:         prIconName,
		Tone:         tone,
		TargetSlotID: RailPageID,
		ActionID:     actionOpenPRPage,
		Order:        startPaneSlotOrder,
		UpdatedAt:    maxUpdated,
	}, true
}

func formatStartPaneBadge(txt prTexts, waiting, unread, total int) string {
	if txt.english {
		if waiting > 0 {
			return fmt.Sprintf("%d to review", waiting)
		}
		if unread > 0 {
			return fmt.Sprintf("%d unread", unread)
		}
		return fmt.Sprintf("%d open", total)
	}
	if waiting > 0 {
		return fmt.Sprintf("%d 待审查", waiting)
	}
	if unread > 0 {
		return fmt.Sprintf("%d 未读", unread)
	}
	return fmt.Sprintf("%d 个 PR", total)
}

func checkLabelAndTone(txt prTexts, st CheckState) (string, uischema.Tone) {
	switch st {
	case CheckSuccess:
		return txt.checkPassed, uischema.ToneSuccess
	case CheckFailure:
		return txt.checkFailed, uischema.ToneDanger
	case CheckPending:
		return txt.checkPending, uischema.ToneWarning
	default:
		return txt.checkNone, uischema.ToneNeutral
	}
}

func accountControlSuffix(accountID string) string {
	raw := strings.TrimSpace(accountID)
	if isLowerControlToken(raw) && len(raw) <= 48 {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

func isLowerControlToken(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func sanitizeUILine(raw string, maxRunes int) string {
	clean := stripControlChars(raw, false)
	if clean == "" {
		return ""
	}
	cut, _ := TruncateUTF8Runes(clean, maxRunes)
	return cut
}

func readStringVal(values map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func readBoolVal(values map[string]json.RawMessage, key string) (bool, bool) {
	raw, ok := values[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return false, false
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return false, false
	}
	return b, true
}
