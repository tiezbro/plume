// overlays_toast.go 渲染顶部居中 Toast 通知视口，提供 22px 强调色纯图标动作钮、错误排查草稿直达与同 ID 重复计数。
package overlays

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// NotificationEntry 描述活动栏通知菜单中的单条状态或提醒项。
type NotificationEntry struct {
	ID        string
	SessionID string
	Title     string
	Status    string
	Color     s.Color
	Priority  int
	Unread    bool
	OnClick   func()
}

// isSessionVisibleOnScreen 判断会话是否正在主窗单屏、双分屏或独立会话窗中可见，避免对当前可见会话误报未读结果。
func (a *view) isSessionVisibleOnScreen(sid string) bool {
	if sid == "" {
		return false
	}
	if a.host.IsSessionVisible != nil && a.host.IsSessionVisible(sid) {
		return true
	}
	if a.app.CurrentID == sid {
		return true
	}
	if a.app.IsSplitStageActive() {
		return slices.Contains(a.app.VisibleStageSessionIDs(), sid)
	}
	return !a.app.IsCompactWindow() && a.app.Composer.Panes.HasSession(sid)
}

func (a *view) notificationEntries(m locales.Messages) []NotificationEntry {
	p := theme.Reader().Get()
	var out []NotificationEntry
	bySession := map[string]int{}
	for _, sess := range a.app.Sessions {
		if sess.Archived {
			continue
		}
		target, ok := a.resolveNotificationTarget(sess)
		if !ok {
			continue
		}
		title := target.Title
		if title == "" {
			title = m.TrayNewSessionFallback()
		}
		visible := a.isSessionVisibleOnScreen(target.ID)
		var cand NotificationEntry
		hasCand := false
		switch {
		case a.host.HasPendingApprovalForSession != nil && a.host.HasPendingApprovalForSession(sess.ID):
			cand = NotificationEntry{SessionID: target.ID, Title: title, Status: m.NotifyStatusApproval(), Color: p.Warning, Priority: -1, Unread: true}
			hasCand = true
		case !visible && a.app.SessionActivity(sess.ID) == state.ActivityFailed:
			cand = NotificationEntry{SessionID: target.ID, Title: title, Status: m.NotifyStatusFailed(), Color: p.Danger, Priority: 0, Unread: true}
			hasCand = true
		case !visible && a.app.SessionActivity(sess.ID) == state.ActivityDone:
			cand = NotificationEntry{SessionID: target.ID, Title: title, Status: m.NotifyStatusDone(), Color: p.Ok, Priority: 1, Unread: true}
			hasCand = true
		case a.app.IsRunning(sess.ID):
			cand = NotificationEntry{SessionID: target.ID, Title: title, Status: m.NotifyStatusRunning(), Color: p.Accent, Priority: 2}
			hasCand = true
		}
		if !hasCand {
			continue
		}
		if idx, exists := bySession[target.ID]; exists {
			if cand.Priority < out[idx].Priority {
				out[idx] = cand
			}
		} else {
			bySession[target.ID] = len(out)
			out = append(out, cand)
		}
	}
	if a.host.NotificationItems != nil {
		for _, item := range a.host.NotificationItems(m) {
			targetSID := strings.TrimSpace(item.SessionID)
			if targetSID != "" {
				if sum, ok := a.app.FindSession(targetSID); ok && isHiddenSubsessionSummary(sum) {
					if parent, ok := a.resolveNotificationTarget(sum); ok {
						targetSID = parent.ID
					} else if item.OnClick == nil {
						targetSID = ""
					}
				}
			}
			col := item.Color
			if !col.IsSet() {
				col = p.Accent
			}
			out = append(out, NotificationEntry{
				ID: item.ID, SessionID: targetSID, Title: item.Title, Status: item.Status,
				Color: col, Priority: item.Priority, Unread: item.Unread, OnClick: item.OnClick,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Priority < out[j].Priority })
	return out
}

func (a *view) unreadNotificationCount() int {
	seenSessions := map[string]bool{}
	for _, sess := range a.app.Sessions {
		if sess.Archived {
			continue
		}
		target, ok := a.resolveNotificationTarget(sess)
		if !ok || seenSessions[target.ID] {
			continue
		}
		if a.host.HasPendingApprovalForSession != nil && a.host.HasPendingApprovalForSession(sess.ID) {
			seenSessions[target.ID] = true
			continue
		}
		if a.isSessionVisibleOnScreen(target.ID) {
			continue
		}
		if act := a.app.SessionActivity(sess.ID); act == state.ActivityDone || act == state.ActivityFailed {
			seenSessions[target.ID] = true
		}
	}
	n := len(seenSessions)
	if a.host.NotificationItems != nil {
		loc := ""
		if a.app.Host.ChosenLocale != nil {
			loc = a.app.Host.ChosenLocale()
		}
		seenPlugin := map[string]bool{}
		for i, item := range a.host.NotificationItems(locales.In(loc)) {
			if !item.Unread {
				continue
			}
			key := item.ID
			if key == "" {
				key = fmt.Sprintf("idx:%d", i)
			}
			if !seenPlugin[key] {
				seenPlugin[key] = true
				n++
			}
		}
	}
	return n
}

var (
	toastSecretBearerRe = regexp.MustCompile(`(?i)\b(bearer|token)\s+[A-Za-z0-9._\-/+:=]{8,}`)
	toastSecretKeyRe    = regexp.MustCompile(`\b(sk-[A-Za-z0-9_\-]{10,}|ghp_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,}|xox[baprs]-[A-Za-z0-9\-]{10,}|AIza[0-9A-Za-z\-_]{20,})\b`)
	toastURLCredsRe     = regexp.MustCompile(`(https?://)([^/\s:@]+):([^/\s@]+)@`)
)

func (a *view) buildToastViewport() {
	a.buildToastViewportAt(kit.MainToolbarHeight + 10)
}

func (a *view) buildToastViewportAt(topPad float32) {
	r := theme.Reader()
	reducedOf := theme.ReducedOf(r)
	ui.ToastViewportBase(func(viewport ui.Element) {
		viewport.Style(
			s.Position(s.Absolute),
			s.Top(0), s.Left(0), s.Right(0),
			s.Padding(topPad, 16, 16, 16),
			s.Justify(s.Start),
			s.Align(s.Center),
			s.Gap(8),
		).PassThrough(true)
	}, func(t ui.ToastParts) {
		// Toast 位于所有模态层之上的 PassThrough 视口中，显式挂载遮罩防穿透护盾避免点击提示条空白区穿透误关下层弹窗。
		t.Root.Style(overlay.BlockBackdropPointerAttr())
		if !ui.Untrack(reducedOf) && !a.app.ReduceMotion() {
			theme.ApplyMotion(t.Root, motion.ToastSpec())
		}

		tone, icon := feedback.BannerInfo, icons.Info
		switch t.Type {
		case "success":
			tone, icon = feedback.BannerSuccess, icons.Check
		case "warning":
			tone, icon = feedback.BannerWarning, icons.TriangleAlert
		case "error":
			tone, icon = feedback.BannerDanger, icons.TriangleAlert
		}
		keyID := t.ID
		if keyID == "" {
			keyID = "toast"
		}
		var actions []feedback.ToastActionSpec
		var actionBtn func() ui.Element
		if t.Action != "" {
			actionBtn = t.ActionButton
			actions = append(actions, feedback.ToastActionSpec{
				Key:    "toast-act-" + keyID,
				Label:  t.Action,
				Icon:   toastActionIcon(t.Action),
				Accent: true,
			})
		}
		count := 0
		if t.ID != "" {
			count = a.app.ToastCount(t.ID)
		}
		feedback.ToastCard(feedback.ToastCardSpec{
			Key:          "toast-card-" + keyID,
			Tone:         tone,
			Icon:         icon,
			CloseIcon:    icons.Close,
			CloseLabel:   locales.CommonDismissToast,
			Title:        t.Title,
			Detail:       t.Description,
			Count:        count,
			Actions:      actions,
			Root:         func() ui.Element { return t.Root },
			ActionButton: actionBtn,
			CloseButton:  t.CloseButton,
		})
	})
}

func toastActionIcon(label string) *ui.SVG {
	low := strings.ToLower(strings.TrimSpace(label))
	switch {
	case strings.Contains(low, "排查"), strings.Contains(low, "诊断"), strings.Contains(low, "对话"),
		strings.Contains(low, "troubleshoot"), strings.Contains(low, "diagnose"), strings.Contains(low, "ask"):
		return icons.Plus
	case strings.Contains(low, "文件夹"), strings.Contains(low, "目录"), strings.Contains(low, "finder"),
		strings.Contains(low, "显示"), strings.Contains(low, "folder"), strings.Contains(low, "reveal"),
		strings.Contains(low, "explorer"):
		return icons.FolderOpen
	default:
		return icons.ArrowUpRight
	}
}

// PushTroubleshootErrorToast 发送一条带「排查」图标按钮的错误 Toast；仅在调用方显式请求排查入口时展示，避免对通用报错强行注入关闭设置页的按钮。
func PushTroubleshootErrorToast(a *state.App, h *Host, id, title, detail string) {
	if a == nil || !hasReadableToastError(ui.Toast{Title: title, Description: detail}) {
		return
	}
	t := ui.Toast{ID: id, Title: title, Description: detail, Type: "error", Action: "排查此错误"}
	t.OnAction = func() {
		newView(a, h).openToastTroubleshootDraft(t)
	}
	a.PushToast(t)
}

func hasReadableToastError(t ui.Toast) bool {
	return strings.TrimSpace(t.Title) != "" || strings.TrimSpace(t.Description) != ""
}

// RedactToastErrorSummary 汇总并脱敏错误 Toast 中的常见密钥、口令与用户主目录路径，用于预填排查对话草稿。
func RedactToastErrorSummary(title, description string) string {
	var parts []string
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		parts = append(parts, trimmed)
	}
	if trimmed := strings.TrimSpace(description); trimmed != "" && trimmed != strings.TrimSpace(title) {
		parts = append(parts, trimmed)
	}
	raw := strings.Join(parts, "\n")
	if raw == "" {
		return ""
	}
	redacted := toastURLCredsRe.ReplaceAllString(raw, "$1***:***@")
	redacted = toastSecretBearerRe.ReplaceAllString(redacted, "$1 [REDACTED]")
	redacted = toastSecretKeyRe.ReplaceAllString(redacted, "[REDACTED]")
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		redacted = strings.ReplaceAll(redacted, home, "~")
	}
	if runes := []rune(redacted); len(runes) > 400 {
		redacted = string(runes[:400]) + "…"
	}
	return redacted
}

func (a *view) openToastTroubleshootDraft(t ui.Toast) {
	summary := RedactToastErrorSummary(t.Title, t.Description)
	if summary == "" {
		return
	}
	draft := "请帮我排查以下错误：\n\n" + summary
	if proj := a.app.CurrentProject(); proj != nil && proj.ID != "" {
		if a.app.Prefs.SelectedProjectID != proj.ID {
			a.app.SelectDraftProject(proj.ID)
			a.app.SavePreferences()
		}
	}
	a.app.CloseSettings()
	mainWin := a.app.MainWindow()
	mainWin.CmdK.Open = false
	mainWin.SyncCmdKSignals()
	mainWin.CloseTransientPopovers()
	a.app.LeavePluginRailPage()
	a.app.AgentRuntime.LeaveExtensions()
	if a.host.OpenSession != nil {
		a.host.OpenSession("")
	} else {
		a.app.ActivePane().SessionID = ""
		a.app.CommitActiveSession("")
	}
	active := a.app.ActivePane()
	composer := active.EnsureComposer()
	composer.Input = draft
	a.app.SavePaneDraft(active)
	if composer.InputHandle.Valid() {
		composer.InputHandle.Focus()
	}
	a.app.Signals.Notify(kit.DomainOverlays, kit.DomainSettings, kit.DomainComposer, kit.DomainLayout)
	if a.app.Host.FocusMainWindow != nil {
		a.app.Host.FocusMainWindow()
	}
}
