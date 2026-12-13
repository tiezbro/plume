// panel_git_sync.go 实现 Git 同步计划计算、数字与相对时间格式化以及按语言着色的文件图标映射。
package git

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/enginecaps"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// GitSyncButton 描述同步栏单个操作按钮（拉取/推送）的禁用、强调与角标状态。
type GitSyncButton struct {
	Disabled bool
	Tip      string
	Emphasis bool
	Count    int
	HasCount bool
}

// GitSyncPlan 描述分支状态、上游详情、拉推按钮计划与空改动提示文案。
type GitSyncPlan struct {
	Branch         string
	Detail         string
	Pull           GitSyncButton
	Push           GitSyncButton
	EmptyBody      string
	NeverPublished bool
	CanPush        bool
}

// ComputeGitSyncPlan 按 Electron sync-plan.ts 规则计算同步行分支/上游说明、拉取与推送按钮状态及空态副标题。
func ComputeGitSyncPlan(st gitutil.Status, m locales.Messages) GitSyncPlan {
	branch := st.Branch
	if branch == "" {
		branch = "—"
	}
	blocked := func(reason string) (GitSyncButton, GitSyncButton) {
		b := GitSyncButton{Disabled: true, Tip: reason}
		return b, b
	}
	if !st.IsRepo {
		pull, push := blocked(m.GitNoRepoTitle())
		return GitSyncPlan{Branch: branch, Pull: pull, Push: push, EmptyBody: m.GitSyncClean()}
	}

	switch st.RemoteState {
	case gitutil.RemoteInProgress:
		what := gitOperationLabel(st.Operation, m)
		pull, push := blocked(m.GitSyncFinishFirst())
		return GitSyncPlan{
			Branch: branch, Detail: m.GitSyncInProgress(what), Pull: pull, Push: push,
			EmptyBody: m.GitSyncFinishFirstOf(what),
		}
	case gitutil.RemoteDetached:
		pull, push := blocked(m.GitSyncNotOnBranch())
		return GitSyncPlan{
			Branch: m.GitSyncDetached(), Detail: st.Head, Pull: pull, Push: push,
			EmptyBody: m.GitSyncNotOnBranch(),
		}
	case gitutil.RemoteNoCommits:
		pull, push := blocked(m.GitSyncNoCommits())
		return GitSyncPlan{
			Branch: branch, Pull: pull, Push: push, EmptyBody: m.GitSyncNoCommitsDot(),
		}
	case gitutil.RemoteNone, "":
		pull, push := blocked(m.GitSyncNoRemoteDetail())
		return GitSyncPlan{
			Branch: branch, Detail: m.GitSyncNoRemote(), Pull: pull, Push: push,
			EmptyBody: m.GitSyncClean(),
		}
	case gitutil.RemoteNoUpstream:
		noUp := GitSyncButton{Disabled: true, Tip: m.GitSyncNoUpstream()}
		if st.Remote == "" {
			return GitSyncPlan{
				Branch: branch, Detail: m.GitSyncUntracked(), Pull: noUp,
				Push: GitSyncButton{Disabled: true, Tip: m.GitSyncManyRemotes()}, EmptyBody: m.GitSyncManyRemotes(),
			}
		}
		if st.Unpushed == nil {
			return GitSyncPlan{
				Branch: branch, Detail: m.GitSyncUntracked(), Pull: noUp,
				Push:      GitSyncButton{Tip: m.GitSyncPublishTo(st.Remote), Emphasis: true},
				EmptyBody: m.GitSyncNotPublished(st.Remote), NeverPublished: true, CanPush: true,
			}
		}
		cnt := *st.Unpushed
		return GitSyncPlan{
			Branch: branch, Detail: m.GitSyncUntracked(), Pull: noUp,
			Push:      GitSyncButton{Tip: m.GitSyncPushTo(st.Remote, branch), Emphasis: true, Count: cnt, HasCount: cnt > 0},
			EmptyBody: m.GitSyncUnpushed(cnt, st.Remote+"/"+branch), CanPush: true,
		}
	default: // gitutil.RemoteTracking
		ahead := st.Ahead
		if st.Unpushed != nil {
			ahead = *st.Unpushed
		}
		behind := st.Behind
		pull := GitSyncButton{Tip: m.GitSyncUpToDate(st.Upstream), Emphasis: behind > 0, Count: behind, HasCount: behind > 0}
		if behind > 0 {
			pull.Tip = m.GitSyncPullFf(behind)
		}
		push := GitSyncButton{Tip: m.GitSyncUpToDate(st.Upstream), Emphasis: ahead > 0, Count: ahead, HasCount: ahead > 0}
		if ahead > 0 {
			push.Tip = m.GitSyncPushToUpstream(st.Upstream)
		}
		body := m.GitSyncClean()
		switch {
		case ahead > 0 && behind > 0:
			body = m.GitSyncDiverged(ahead, behind)
		case ahead > 0:
			body = m.GitSyncUnpushed(ahead, st.Upstream)
		case behind > 0:
			body = m.GitSyncBehindBy(behind)
		}
		return GitSyncPlan{Branch: branch, Detail: st.Upstream, Pull: pull, Push: push, EmptyBody: body, CanPush: true}
	}
}

func gitOperationLabel(op string, m locales.Messages) string {
	switch op {
	case "rebase":
		return m.GitSyncOpRebase()
	case "cherry-pick":
		return m.GitSyncOpCherryPick()
	case "revert":
		return m.GitSyncOpRevert()
	case "bisect":
		return m.GitSyncOpBisect()
	default:
		return m.GitSyncOpMerge()
	}
}

// splitGitDisplayPath 将相对路径拆分为目录与末尾文件名（保留目录尾部斜杠）。
func splitGitDisplayPath(p string) (dir, name string) {
	p = strings.TrimPrefix(p, "./")
	if strings.HasSuffix(p, "/") {
		trimmed := strings.TrimSuffix(p, "/")
		d, b := path.Split(trimmed)
		return strings.TrimSuffix(d, "/"), b + "/"
	}
	d, b := path.Split(p)
	return strings.TrimSuffix(d, "/"), b
}

func formatGitStatCount(n int) string {
	if n >= 10000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

func formatGitRelativeTime(t, now time.Time, m locales.Messages) string {
	if t.IsZero() {
		return ""
	}
	diff := now.Sub(t)
	switch {
	case diff < time.Minute:
		return m.GitRelJustNow()
	case diff < time.Hour:
		return m.GitRelMinutesAgo(int(diff / time.Minute))
	case diff < 24*time.Hour:
		return m.GitRelHoursAgo(int(diff / time.Hour))
	case diff < 30*24*time.Hour:
		return m.GitRelDaysAgo(int(diff / (24 * time.Hour)))
	default:
		return t.Format("2006-01-02")
	}
}

// gitFileLookFor 按文件类型返回语义图标与基于 theme.Palette / DarkMix 连续插值的主题语义色。
func gitFileLookFor(name string, isDir bool, p theme.Palette) (*ui.SVG, s.Color) {
	if isDir {
		return icons.Folder, theme.FolderIconColor(p.DarkMix)
	}
	lower := strings.ToLower(strings.TrimSuffix(name, "/"))
	switch lower {
	case ".gitignore", ".gitattributes":
		return icons.GitBranch, p.Danger
	case "makefile":
		return icons.Terminal, p.Warning.MixOklab(p.InkMuted, theme.Lerp(0.35, 0.25, p.DarkMix))
	case "dockerfile":
		return icons.FileCode, p.Accent
	case "package.json":
		return icons.FileJson, p.Warning
	case "readme.md":
		return icons.FileText, p.Accent
	case "tsconfig.json", "tsconfig.base.json":
		return icons.Settings, p.Accent
	}
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".ts", ".tsx", ".mts", ".cts", ".cpp", ".hpp":
		return icons.FileCode, theme.FileExtColor(".ts", p)
	case ".js", ".jsx", ".mjs", ".cjs":
		return icons.FileCode, theme.FileExtColor(".js", p)
	case ".go":
		return icons.FileCode, theme.FileExtColor(".go", p)
	case ".rs":
		return icons.FileCode, theme.FileExtColor(".rs", p)
	case ".py":
		return icons.FileCode, theme.FileExtColor(".py", p)
	case ".json", ".jsonc":
		return icons.FileJson, p.Warning
	case ".yaml", ".yml", ".kt":
		return icons.FileCode, p.Violet
	case ".toml":
		return icons.FileCode, p.Warning.MixOklab(p.InkMuted, theme.Lerp(0.35, 0.25, p.DarkMix))
	case ".css":
		return icons.Palette, theme.FileExtColor(".ts", p)
	case ".scss", ".sass":
		return icons.Palette, p.Chart5
	case ".html", ".htm", ".svelte", ".swift":
		return icons.FileCode, theme.FileExtColor(".html", p)
	case ".sh", ".bash", ".zsh":
		return icons.Terminal, p.Ok
	case ".md", ".mdx":
		return icons.FileText, p.Accent
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico":
		return icons.Image, p.Chart2
	case ".svg":
		return icons.Image, p.Chart3
	default:
		return icons.FileText, p.InkMuted
	}
}

func (a *view) syncGitPanelAndWorkspace(st *state.GitPanelState) {
	if st == nil {
		return
	}
	if strings.TrimSpace(st.Cwd) != "" {
		a.syncAfterEnvOrPanelGitMutation(st.Cwd)
		if !a.isTrackedGitPanelState(st) {
			a.refreshGitPanel(st)
		}
		return
	}
	a.refreshGitPanel(st)
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.NotifyPopoutWindows()
	}
}

func (a *view) isTrackedGitPanelState(target *state.GitPanelState) bool {
	if target == a.Workspace.EnvCommitState {
		return true
	}
	for _, tab := range a.Panels.PanelTabs {
		if tab != nil && tab.Git == target {
			return true
		}
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && pw.Tab != nil && pw.Tab.Git == target {
			return true
		}
	}
	return false
}

// syncAfterEnvOrPanelGitMutation 在环境卡片或 Git 面板发生仓库写操作后统一刷新单一数据源与同仓库面板。
func (a *view) syncAfterEnvOrPanelGitMutation(cwd string) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return
	}
	root := ""
	if st, ok := a.cachedGitStatusFor(cwd); ok && st != nil {
		root = st.Root
	}
	if a.host.RefreshGitStatusFor != nil {
		a.host.RefreshGitStatusFor(cwd, true)
	}
	if a.host.LoadBranchesFor != nil {
		a.host.LoadBranchesFor(cwd)
	}
	for _, tab := range a.Panels.PanelTabs {
		if tab != nil && tab.Kind == state.PanelGit && tab.Git != nil && sameGitScope(tab.Git.Cwd, tab.Git.Status.Root, cwd, root) {
			a.refreshGitPanel(tab.Git)
		}
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && pw.Tab != nil && pw.Tab.Kind == state.PanelGit && pw.Tab.Git != nil &&
			sameGitScope(pw.Tab.Git.Cwd, pw.Tab.Git.Status.Root, cwd, root) {
			a.refreshGitPanel(pw.Tab.Git)
		}
	}
	if a.Workspace.EnvCommitState != nil && a.Workspace.EnvCommitState.CommitDialogOpen &&
		sameGitScope(a.Workspace.EnvCommitState.Cwd, a.Workspace.EnvCommitState.Status.Root, cwd, root) {
		a.refreshGitPanel(a.Workspace.EnvCommitState)
	}
	a.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.NotifyPopoutWindows()
	}
}

// commitLangChoice 表示提交说明 AI 生成的语言偏好：空串跟随界面，zh-Hans 为中文，en 为英文。
type commitLangChoice string

const (
	commitLangAuto commitLangChoice = ""
	commitLangZh   commitLangChoice = "zh-Hans"
	commitLangEn   commitLangChoice = "en"
)

func commitLangLabel(lang commitLangChoice, m locales.Messages) string {
	switch lang {
	case commitLangZh:
		return m.GitP8CommitLangZh()
	case commitLangEn:
		return m.GitP8CommitLangEn()
	default:
		return m.GitP8CommitLangAuto()
	}
}

// resolveGitTabOwnerSessionID 优先返回独立弹出窗的 OwnerSessionID 或所属会话面板 ID，避免跨会话串发 Diff 评论。
func (a *view) resolveGitTabOwnerSessionID(tab *state.PanelTab) (sessionID string, popout bool) {
	if tab != nil {
		for _, pw := range a.Panels.PanelWindows {
			if pw != nil && pw.Tab == tab {
				if sid := strings.TrimSpace(pw.OwnerSessionID); sid != "" {
					return sid, true
				}
				return a.CurrentID, true
			}
		}
		for sid, sp := range a.Panels.SessionPanels {
			if sp == nil || strings.TrimSpace(sid) == "" {
				continue
			}
			for _, t := range sp.Tabs {
				if t == tab {
					return strings.TrimSpace(sid), false
				}
			}
		}
	}
	return a.CurrentID, false
}

func (a *view) resolveCommitGenPlan(instantiate bool) commitGenPlan {
	pricingOf := func(m state.ComposerModel) *llm.ModelPricing {
		if a.host.ResolveComposerModelPricing == nil {
			return nil
		}
		return a.host.ResolveComposerModelPricing(m)
	}
	if a.host.CreateTurnModel != nil {
		for _, m := range a.directCommitModelCandidates() {
			if !enginecaps.CanDirectAPI(m) {
				continue
			}
			if !instantiate {
				return commitGenPlan{tier: commitGenTierDirect, modelCfg: m, pricing: pricingOf(m)}
			}
			if tm := a.host.CreateTurnModel(m); tm != nil {
				return commitGenPlan{tier: commitGenTierDirect, modelCfg: m, directModel: tm, pricing: pricingOf(m)}
			}
		}
	}
	if active, ok := a.ActiveModel(); ok && enginecaps.IsExternalEngine(active) {
		if enginecaps.SupportsOneshotText(active) && a.host.RunOneshotText != nil {
			return commitGenPlan{tier: commitGenTierOneshot, modelCfg: active, pricing: pricingOf(active)}
		}
		if !enginecaps.SupportsOneshotText(active) {
			name := cmp.Or(strings.TrimSpace(active.AgentID), strings.TrimSpace(active.Name), strings.TrimSpace(active.ModelID))
			return commitGenPlan{tier: commitGenTierUnavailable, reason: commitGenUnavailableReason(i18n.Locale(), "no_oneshot", name)}
		}
		return commitGenPlan{tier: commitGenTierUnavailable, reason: commitGenUnavailableReason(i18n.Locale(), "no_bridge", "")}
	}
	return commitGenPlan{tier: commitGenTierUnavailable, reason: commitGenUnavailableReason(i18n.Locale(), "no_model", "")}
}
