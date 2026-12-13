// projects_worktree.go 渲染工作区状态栏中的新对话 Worktree 开关（对齐 Electron ComposerToggle：内存态按项目勾选，首条发送后复位）并委托渲染已有会话的工作树签菜单与提醒。
package projects

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) isWorktreePluginEnabled() bool {
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
		return a.rt.Ext.Plugins.IsEnabled("plume.worktree")
	}
	return true
}

// shouldHideBranchChipForWorktree 对齐 Electron BranchChip：当前对话运行在独立工作树分支上时隐藏常规分支签，
// 避免在工作树内切分支导致对话产出落到不可见位置；建树失败（无工作树记录且位于普通分支）时保留分支签。
func (a *view) shouldHideBranchChipForWorktree(sid string, gitSt *gitutil.Status) bool {
	if sid == "" || !a.isWorktreePluginEnabled() {
		return false
	}
	if a.host.SessionHasWorktree != nil && a.host.SessionHasWorktree(sid) {
		return true
	}
	if gitSt != nil && strings.HasPrefix(strings.TrimSpace(gitSt.Branch), gitutil.DefaultWorktreeBranchPrefix) {
		return true
	}
	return false
}

func (a *view) buildWorkspaceWorktreeControl(cp *state.ChatPane, sid string, curProj *project.Project, gitSt *gitutil.Status, m locales.Messages) {
	if a.host.BuildWorktreeComposerBar == nil || !a.isWorktreePluginEnabled() {
		return
	}

	// 新对话首条前：仅在 Git 项目下展示无边框 24px 开关（关闭态纯 14px 图标，开启态展开「工作树」与强调色淡底）。
	if sid == "" {
		if curProj == nil || gitSt == nil || !gitSt.IsRepo {
			return
		}
		r := theme.Reader()
		enabled := false
		if a.host.WorktreePickForProject != nil {
			enabled = a.host.WorktreePickForProject(curProj.ID)
		}
		tip := m.WtToggleTipOff()
		if enabled {
			tip = m.WtToggleTipOn()
		}
		uiSize := max(float32(12), a.prefs.FontSizeValue()-1)

		btn := ui.ButtonBase().Key(paneScopedKey(cp, "workspace-wt-toggle")).Style(
			s.Height(24), s.MinWidth(24), s.Padding(0, 5),
			s.Align(s.Center), s.NoShrink(true), s.Cursor(theme.ControlCursor()),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg, fgCol := s.Transparent, cur.InkFaint
				hoverBg, hoverFg := cur.CardHover, cur.Ink
				pressBg, pressFg := cur.Elevated, cur.Ink
				if enabled {
					bg, fgCol = cur.AccentDim, cur.Accent
					hoverBg, hoverFg = cur.Accent.Alpha(theme.Lerp(0.15, 0.22, cur.DarkMix)), cur.Accent
					pressBg, pressFg = hoverBg, cur.Accent
				}
				return s.Of(
					s.Radius(cur.RBtn), s.Background(bg), s.TextColor(fgCol),
					s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)),
					s.Pressed(s.Background(pressBg), s.TextColor(pressFg)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		).Label(tip).Tooltip(tip)
		btn.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
				ui.Icon(icons.GitFork).Style(s.Width(14), s.Height(14), s.NoShrink(true))
				if enabled {
					ui.Text(m.WtToggleLabel()).Style(
						s.FontSize(uiSize), s.FontWeight(theme.WeightRegular), s.SingleLine(true), s.Padding(0, 2, 0, 0),
					)
				}
			})
		})
		projID := curProj.ID
		btn.OnClick(func() {
			if a.host.SetWorktreePickForProject != nil {
				a.host.SetWorktreePickForProject(projID, !enabled)
			}
			a.signals.Notify(kit.DomainOverlays, kit.DomainComposer)
		})
		return
	}

	// 已有会话：委托内置插件渲染工作树签菜单或建树失败常驻提醒。
	a.host.BuildWorktreeComposerBar(sid)
}
