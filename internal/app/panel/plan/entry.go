// Package plan 实现右侧「计划面板」，支持统一计划节点详情查看/编辑与历史只读 Markdown 计划文件浏览。
package plan

import (
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// Host 定义计划面板所需的最小跨大域回调契约，并按 tabID 自治持有计划标签私有运行态（主线程独占，零锁）。
// 所有统一计划右侧详情联动回调均为可选字段（nil 安全），确保调用方无需同步改造即可平滑接入。
type Host struct {
	ConfigureDocumentMarkdownOptions func(opts *markdown.Options, p theme.Palette, docDir, docText string)
	DocumentMarkdownTheme            func(p theme.Palette) *markdown.Theme
	PlumeEditorTheme                 func(p theme.Palette, bg s.Color) *editor.Theme
	ReplyMarkdownTheme               func(p theme.Palette) *markdown.Theme

	// 面板宿主窄回调，由右侧面板框架在装配期注入。
	NotifyPopoutWindows func()
	OnPersistNeeded     func(tabID int)
	ClosePanelAddMenu   func()
	EnsurePlanTab       func(sessionID string) (ref statewf.PanelTabRef, poppedOut bool)
	ActivePlanTabID     func() int

	// 统一计划右侧详情联动可选回调（nil 时对应交互优雅降级或隐藏）。
	OnOpenFile     func(path string)              // 点击目标文件或改动文件时打开/预览该文件
	OnRetryStep    func(stepID string)            // 失败节点内联 Retry 回调
	OnSkipStep     func(stepID string)            // 失败节点内联 Skip 回调
	OnKeepPlanning func()                         // 草案态快捷触发 Keep planning AI Review
	OnApprovePlan  func()                         // 草案态快捷触发 Approve plan 批准执行
	OnOpenTask     func(sessionID, taskID string) // 点击执行记录子任务条目时直达只读/详情任务定位
	OnOpenSubagent func(id string)                // 兼容保留字段（OnOpenTask 为空时作为子任务定位回落）

	plans          *statewf.UnifiedPlanManager
	tabs           map[int]*TabState
	nextLocalTabID int
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt               *state.Runtime
	signals          *kit.UISignals
	prefs            *state.Preferences
	agentRuntime     *state.AgentRuntimeState
	host             *Host
	viewFor          func(sessionID string) *state.SessionView
	activeSessionID  func() string
	sessionCWD       func(sessionID string) string
	pushToast        func(ui.Toast)
	reduceMotion     func() bool
	resolvedCodeFont func() string
	savePreferences  func()
	openLocalPath    func(string)
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{host: h.orEmpty()}
	}
	host := h.orEmpty()
	a.AgentRuntime.Workflow.EnsureInit()
	host.plans = a.AgentRuntime.Workflow.Plans
	return &view{
		rt:               a.RT,
		signals:          &a.Signals,
		prefs:            &a.Prefs,
		agentRuntime:     &a.AgentRuntime,
		host:             host,
		viewFor:          func(id string) *state.SessionView { return a.Views[id] },
		activeSessionID:  a.ActiveSessionID,
		sessionCWD:       a.SessionCWD,
		pushToast:        a.PushToast,
		reduceMotion:     a.ReduceMotion,
		resolvedCodeFont: a.ResolvedCodeFont,
		savePreferences:  a.SavePreferences,
		openLocalPath:    a.OpenLocalPath,
	}
}

func (a *view) hasOpenTaskHandler() bool {
	return a != nil && a.host != nil && (a.host.OnOpenTask != nil || a.host.OnOpenSubagent != nil)
}

func (a *view) openPlanTask(sid, target string) {
	cleanTarget := strings.TrimSpace(target)
	if a == nil || a.host == nil || cleanTarget == "" {
		return
	}
	if a.host.OnOpenTask != nil {
		a.host.OnOpenTask(strings.TrimSpace(sid), cleanTarget)
		return
	}
	if a.host.OnOpenSubagent != nil {
		a.host.OnOpenSubagent(cleanTarget)
	}
}

func (a *view) notifyPersistNeeded(tabID int) {
	if a != nil && a.host != nil && a.host.OnPersistNeeded != nil && tabID > 0 {
		a.host.OnPersistNeeded(tabID)
	}
}

func (a *view) notifyPopoutWindows() {
	if a != nil && a.host != nil && a.host.NotifyPopoutWindows != nil {
		a.host.NotifyPopoutWindows()
	}
}

// OpenPlanPanel 打开或复用隐藏的右侧「计划面板」标签页（不列入开始页或「+」面板菜单）。
func OpenPlanPanel(a *state.App, h *Host, sessionID, reqID, title, filePath, md string) {
	newView(a, h).openPlanPanel(sessionID, reqID, title, filePath, md)
}

// BuildPlanPane 渲染右侧「计划面板」：存在结构化统一计划时展示极简节点详情视图，
// 否则无缝兼容历史 Markdown 文档/源码与等批态划线评论区。
func BuildPlanPane(a *state.App, h *Host, ref statewf.PanelTabRef) {
	newView(a, h).buildPlanPane(ref)
}

// ResolveSessionID 返回当前右侧计划面板（含独立弹出窗）归属的会话 ID，缺省回落至活跃会话。
func ResolveSessionID(a *state.App, h *Host) string {
	if h != nil {
		if h.ActivePlanTabID != nil {
			if activeID := h.ActivePlanTabID(); activeID > 0 {
				if sid := tabSessionID(h.tabState(activeID)); sid != "" {
					return sid
				}
			}
		}
		if len(h.tabs) > 0 {
			ids := make([]int, 0, len(h.tabs))
			for id := range h.tabs {
				ids = append(ids, id)
			}
			slices.Sort(ids)
			// 优先读取可见的活计划标签，再兜底其余活计划标签，避免 map 迭代顺序不确定。
			for _, id := range ids {
				st := h.tabs[id]
				if st != nil && st.Visible {
					if sid := tabSessionID(st); sid != "" {
						return sid
					}
				}
			}
			for _, id := range ids {
				if sid := tabSessionID(h.tabs[id]); sid != "" {
					return sid
				}
			}
		}
	}
	if a == nil {
		return ""
	}
	return strings.TrimSpace(a.ActiveSessionID())
}

// ResolveFilePath 将计划节点/完成报告中的工作区相对路径解析为可供预览面板打开的绝对路径。
func ResolveFilePath(a *state.App, h *Host, rawPath string) string {
	clean := strings.TrimSpace(rawPath)
	if clean == "" || filepath.IsAbs(clean) || a == nil {
		return clean
	}
	cwd := ""
	if sid := ResolveSessionID(a, h); sid != "" {
		if sum, ok := a.FindSession(sid); ok {
			cwd = strings.TrimSpace(sum.CWD)
		}
	}
	if cwd == "" {
		cwd = strings.TrimSpace(a.CurrentSessionCWD())
	}
	if cwd == "" {
		return clean
	}
	return filepath.Join(cwd, clean)
}
