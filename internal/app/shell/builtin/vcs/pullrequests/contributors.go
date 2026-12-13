// contributors.go 实现 AgentContributor（read_pull_request）、EnvironmentSectionContributor（当前分支命中 PR 检查状态）与 CommandContributor。
package pullrequests

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/environment"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	envPRSectionID  environment.SectionID = "vcs/pull-requests"
	envRepoCacheTTL                       = 15 * time.Second
)

// OpenPullRequestsPage 导航至活动栏「拉取请求」页面，并可选直接定位选中指定 PR 键。
func (p *Plugin) OpenPullRequestsPage(selectPRKey string) {
	if p == nil || !p.enabled.Load() {
		return
	}
	if k := strings.TrimSpace(selectPRKey); k != "" {
		p.selectedKey = k
		if svc := p.Service(); svc != nil {
			for _, item := range svc.Snapshot().Items {
				if item.Key() == k {
					p.loadPRDetailAsync(item, false)
					break
				}
			}
		}
	}
	if p.app != nil {
		p.app.OpenPluginRailPage(domain.RailPageID)
		p.app.Signals.Notify(kit.DomainPlugins, kit.DomainOverlays)
	}
	p.syncPageVisibleFromUI()
	p.requestRepaint()
}

// --- AgentContributor ---

// AgentTools 贡献只读拉取请求工具 read_pull_request。
func (p *Plugin) AgentTools() []agent.Tool {
	_ = p.Service()
	b := p.svc.Load()
	if b == nil || b.readTool == nil {
		return nil
	}
	return []agent.Tool{b.readTool}
}

// AgentHooks 拉取请求插件不注册常驻循环钩子。
func (p *Plugin) AgentHooks() []agent.Hook { return nil }

// AllowToolForSession 仅在插件启用时放行 read_pull_request，绝不干扰其他工具。
func (p *Plugin) AllowToolForSession(_ string, toolName string) bool {
	if toolName != domain.ToolReadPullRequest {
		return true
	}
	return p.enabled.Load()
}

// --- CommandContributor ---

// CmdKEntries 向 Cmd+K 命令面板注册打开拉取请求页面的快捷动作。
func (p *Plugin) CmdKEntries(_ string, m locales.Messages) []stateplugins.PluginCmdKEntry {
	if !p.enabled.Load() {
		return nil
	}
	group := strings.TrimSpace(m.CmdKGroupAction())
	if group == "" {
		group = "Action"
	}
	return []stateplugins.PluginCmdKEntry{
		{
			ID:       "pr-open-page",
			Group:    group,
			Title:    m.PrCmdOpenTitle(),
			Subtitle: m.PrCmdOpenSub(),
			Keywords: []string{"pr", "pull request", "mr", "merge request", "review", "拉取请求", "代码审查", "托管"},
			Icon:     icons.GitPullRequestArrow,
			Run: func() {
				p.OpenPullRequestsPage("")
			},
		},
	}
}

// SlashCommands 拉取请求插件不注册斜杠命令。
func (p *Plugin) SlashCommands(_ locales.Messages) []commands.Entry { return nil }

// HandleGlobalShortcut 拉取请求插件不抢占全局快捷键。
func (p *Plugin) HandleGlobalShortcut(_ string) bool { return false }

// --- EnvironmentSectionContributor ---

// EnvironmentSections 当当前工作区分支命中 origin 且存在于「由我创建」的 PR 列表中时，
// 在环境卡片 VCS 分区展示对应 PR 与检查状态，点击直达拉取请求页并自动选中。
func (p *Plugin) EnvironmentSections(req stateplugins.EnvironmentSectionReq, m locales.Messages) []environment.SectionSnapshot {
	controlCursor := theme.ControlCursor()

	if !p.enabled.Load() || strings.TrimSpace(req.CWD) == "" {
		return nil
	}
	svc := p.Service()
	if svc == nil {
		return nil
	}
	snap := svc.Snapshot()
	if len(snap.Items) == 0 {
		return nil
	}
	headInfo, ok := p.cachedRepoHeadInfo(req.CWD)
	if !ok {
		return nil
	}
	pr, matched := domain.MatchAuthoredPRForRepo(snap.Items, headInfo.OriginURL, headInfo.Branch)
	if !matched {
		return nil
	}

	checkLabel := envCheckLabel(m, pr.Checks)
	attention := ""
	if pr.Checks == forge.CheckFailure {
		attention = fmt.Sprintf("PR #%d %s", pr.Number, checkLabel)
	}
	targetPR := pr
	return []environment.SectionSnapshot{
		{
			ID:         envPRSectionID,
			Place:      environment.PlaceVCS,
			Order:      25,
			Label:      m.PrEnvSectionTitle(),
			HasContent: true,
			Running:    targetPR.Checks == forge.CheckPending,
			Attention:  attention,
			Render: func() {
				c, r := ui.Current(), theme.Reader()
				checkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return checkStateColor(cur, targetPR.Checks) })
				row := ui.ButtonBase().Key("env-pr-row-"+targetPR.Key()).Style(
					s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Cursor(controlCursor),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RSM), s.Background(s.Transparent), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
					}),
				).Label(fmt.Sprintf("#%d %s", targetPR.Number, targetPR.Title))
				row.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Icon(icons.GitPullRequestArrow).Style(
							s.Width(13), s.Height(13), s.NoShrink(true),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
						)
						ui.Text(fmt.Sprintf("#%d %s", targetPR.Number, targetPR.Title)).Style(
							s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
							s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						ui.Box().Style(
							s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								col := checkStateColor(cur, targetPR.Checks)
								if targetPR.Checks == forge.CheckNone {
									return s.Of(s.BorderWidth(1.2), s.BorderColor(col))
								}
								return s.Background(col)
							}),
						)
						ui.Text(func() string { return envCheckLabel(locales.In(c.Locale()), targetPR.Checks) }).Style(
							s.FontSize(11), s.TextColor(checkCol), s.SingleLine(true), s.NoShrink(true),
						)
					})
				})
				row.OnClick(func() {
					p.OpenPullRequestsPage(targetPR.Key())
				})
			},
		},
	}
}

func (p *Plugin) cachedRepoHeadInfo(cwd string) (domain.RepoHeadInfo, bool) {
	now := p.now()
	ent := p.envRepoCache[cwd]
	if ent != nil && now.Sub(ent.checkedAt) < envRepoCacheTTL {
		return ent.info, ent.ok
	}
	if ent != nil && ent.loading {
		return ent.info, ent.ok
	}
	if ent == nil {
		ent = &envRepoCacheEntry{}
		p.envRepoCache[cwd] = ent
	}
	ent.loading = true

	probe := func() {
		info, ok := domain.ReadRepoHeadInfo(p.activeCtx(), cwd)
		p.dispatchUI(func() {
			p.envRepoCache[cwd] = &envRepoCacheEntry{
				info:      info,
				ok:        ok,
				checkedAt: p.now(),
				loading:   false,
			}
			if ok {
				p.requestRepaint()
			}
		})
	}
	// 无头测试同步探测以保证首帧可测；真实窗口异步探测防主线程阻塞。
	if p.app != nil && p.app.RT != nil && p.app.RT.HasDispatch() {
		go probe()
		return ent.info, ent.ok
	}
	probe()
	got := p.envRepoCache[cwd]
	if got == nil {
		return domain.RepoHeadInfo{}, false
	}
	return got.info, got.ok
}

func envCheckLabel(m locales.Messages, st forge.CheckState) string {
	switch st {
	case forge.CheckSuccess:
		return m.PrEnvCheckSuccess()
	case forge.CheckFailure:
		return m.PrEnvCheckFailure()
	case forge.CheckPending:
		return m.PrEnvCheckPending()
	default:
		return m.PrEnvCheckNone()
	}
}

func checkStateColor(pal theme.Palette, st forge.CheckState) s.Color {
	switch st {
	case forge.CheckSuccess:
		return pal.Ok
	case forge.CheckFailure:
		return pal.Danger
	case forge.CheckPending:
		return pal.Warning
	default:
		return pal.InkFaint
	}
}

func prCheckItemLook(pal theme.Palette, m locales.Messages, st forge.CheckState) (*ui.SVG, s.Color, string) {
	switch st {
	case forge.CheckSuccess:
		return icons.Check, pal.Ok, m.PrCheckPassed()
	case forge.CheckFailure:
		return icons.Close, pal.Danger, m.PrCheckFailed()
	default:
		return icons.CircleDashed, pal.InkFaint, m.PrCheckPending()
	}
}

func prChecksSummaryText(pal theme.Palette, m locales.Messages, agg forge.CheckState, checks []forge.CheckItem) (string, s.Color) {
	if len(checks) == 0 {
		switch agg {
		case forge.CheckFailure:
			return m.PrEnvCheckFailure(), pal.Danger
		case forge.CheckSuccess:
			return m.PrEnvCheckSuccess(), pal.Ok
		case forge.CheckPending:
			return m.PrEnvCheckPending(), pal.InkFaint
		default:
			return m.PrNoChecks(), pal.InkFaint
		}
	}
	failed, pending := 0, 0
	for _, ch := range checks {
		if ch.Conclusion == forge.CheckFailure {
			failed++
		} else if ch.Conclusion == forge.CheckPending {
			pending++
		}
	}
	if failed > 0 {
		return m.PrChecksFailedSummary(failed, len(checks)), pal.Danger
	}
	if pending > 0 {
		return m.PrChecksRunningSummary(pending, len(checks)), pal.InkFaint
	}
	return m.PrChecksPassedSummary(len(checks)), pal.Ok
}

func prMergeStatusLabel(m locales.Messages, pr forge.PRSummary) string {
	switch strings.ToUpper(pr.State) {
	case "MERGED":
		return m.PrStateMerged()
	case "CLOSED":
		return m.PrStateClosed()
	}
	if pr.Draft {
		return m.PrStateDraft()
	}
	if strings.EqualFold(pr.Mergeable, "CONFLICTING") {
		return m.PrStateConflicted()
	}
	return m.PrStateReviewable()
}

// ListStartPanePRs 返回缓存的拉取请求列表（优先匹配当前工作区仓库），零同步网络/磁盘阻塞。
func (p *Plugin) ListStartPanePRs(cwd string) []state.StartPanePRItem {
	if p == nil || !p.enabled.Load() {
		return nil
	}
	svc := p.Service()
	if svc == nil {
		return nil
	}
	snap := svc.Snapshot()
	if len(snap.Items) == 0 {
		return nil
	}
	var headRepo string
	if strings.TrimSpace(cwd) != "" {
		if info, ok := p.cachedRepoHeadInfo(cwd); ok {
			headRepo = strings.ToLower(strings.TrimSpace(info.OriginURL))
		}
	}
	matched := make([]state.StartPanePRItem, 0, len(snap.Items))
	others := make([]state.StartPanePRItem, 0, len(snap.Items))
	for _, pr := range snap.Items {
		st := "open"
		switch {
		case pr.Draft:
			st = "draft"
		case strings.EqualFold(string(pr.State), "merged"):
			st = "merged"
		case strings.EqualFold(string(pr.State), "closed"):
			st = "closed"
		}
		sameRepo := headRepo != "" && pr.RepoFullName != "" && strings.Contains(headRepo, strings.ToLower(pr.RepoFullName))
		item := state.StartPanePRItem{
			Key:        pr.Key(),
			Number:     pr.Number,
			Title:      strings.TrimSpace(pr.Title),
			Repo:       strings.TrimSpace(pr.RepoFullName),
			State:      st,
			CheckState: string(pr.Checks),
			SameRepo:   sameRepo,
		}
		if sameRepo {
			matched = append(matched, item)
		} else {
			others = append(others, item)
		}
	}
	if len(matched) > 0 {
		return matched
	}
	return others
}
