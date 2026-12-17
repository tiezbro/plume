// pr_actions.go 承载 plume.pull-requests 动作结果回写、本地项目 git origin 匹配、只读 PR.md 临时工作区制备与 Agent 交接。
package actions

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	viewspr "plume/internal/app/state/extensions/views/vcs/pullrequests"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

const prHandoffTimeout = 5 * time.Second

// ApplyPullRequestsActionResult 在 UI 主线程应用 diff_workspace.action 响应（外链打开、会话跳转、草稿回填与提示）。
func (h *Host) ApplyPullRequestsActionResult(v pluginsurface.View, resp pluginapi.DiffWorkspaceActionResponse) error {
	if h == nil || h.deps.App == nil {
		return errors.New("host app unavailable")
	}
	openSID := strings.TrimSpace(resp.OpenSessionID)
	targetSID := cmp.Or(openSID, strings.TrimSpace(v.SessionID), h.activeSessionIDOnUI())
	if rawURL := strings.TrimSpace(resp.OpenURL); rawURL != "" {
		if err := h.OpenURL(rawURL, targetSID, true); err != nil {
			h.pushToastOnUI(ui.Toast{Title: err.Error(), Type: "error"})
			return err
		}
	}
	draft := strings.TrimSpace(resp.DraftText)
	if (draft != "" || openSID != "") && (h.deps.OpenSession != nil || h.deps.ApplyComposerDraft != nil) {
		h.leavePluginRailPageOnUI()
		if sid := cmp.Or(openSID, targetSID); sid != "" && h.deps.OpenSession != nil {
			h.deps.OpenSession(sid)
		}
		if draft != "" && h.deps.ApplyComposerDraft != nil {
			h.deps.ApplyComposerDraft(h.deps.App.DraftTarget(targetSID), draft, true, nil)
		}
	}
	h.PushActionResultToast(resp.OK, resp.Message)
	return nil
}

// HandoffPRToAgent 按 git origin 匹配本地已登记项目并新建对话；
// 未命中时在后台制备仅含 PR.md 的只读临时工作区并新建隔离会话；宿主关闭时取消在途匹配并丢弃迟到结果。
// 须在 UI 主线程调用。
func (h *Host) HandoffPRToAgent(req viewspr.HandoffRequest) {
	draft := cmp.Or(strings.TrimSpace(req.DraftText), strings.TrimSpace(req.PromptText))
	if h == nil || h.closed.Load() || h.deps.App == nil || draft == "" {
		return
	}
	if h.deps.OpenSession == nil && h.deps.ApplyComposerDraft == nil && h.deps.NewChatInProject == nil {
		return
	}
	projects := append([]project.Project(nil), h.deps.App.Projects...)
	dataDir := h.resolveDataDirOnUI()
	rt := h.rt
	workCtx := h.workCtx()
	toastMsg := cmp.Or(strings.TrimSpace(req.Message), locales.PrDraftFilledToast())

	resolve := func() (matchedID, createdID string, err error) {
		if workCtx.Err() != nil {
			return "", "", workCtx.Err()
		}
		ctx, cancel := context.WithTimeout(workCtx, prHandoffTimeout)
		defer cancel()
		if id := MatchLocalPRProjectID(ctx, projects, req.BaseURL, req.RepoFullName); id != "" {
			return id, "", nil
		}
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		dirPath, prepErr := PreparePRTempWorkspace(dataDir, req)
		if prepErr == nil && (rt == nil || rt.Data == nil || rt.Data.Store == nil) {
			prepErr = errors.New("PR temporary workspace unavailable")
		}
		if prepErr != nil {
			return "", "", prepErr
		}
		created, createErr := rt.Data.Store.CreateInProject(ctx, "", dirPath)
		return "", created.ID, createErr
	}

	if rt != nil && rt.HasDispatch() {
		rt.Spawn(func() {
			matchedID, createdID, err := resolve()
			if h.closed.Load() || errors.Is(err, context.Canceled) {
				return
			}
			rt.Dispatch(func() {
				if h.closed.Load() {
					return
				}
				h.applyPRHandoffOnUI(draft, toastMsg, matchedID, createdID, err)
			})
		})
		return
	}
	matchedID, createdID, err := resolve()
	if h.closed.Load() || errors.Is(err, context.Canceled) {
		return
	}
	h.applyPRHandoffOnUI(draft, toastMsg, matchedID, createdID, err)
}

func (h *Host) applyPRHandoffOnUI(draft, toastMsg, matchedID, createdID string, err error) {
	if matchedID != "" {
		h.leavePluginRailPageOnUI()
		if h.deps.NewChatInProject != nil {
			h.deps.NewChatInProject(matchedID)
		}
		if h.deps.ApplyComposerDraft != nil {
			h.deps.ApplyComposerDraft(h.deps.App.DraftTarget(h.activeSessionIDOnUI()), draft, true, nil)
		}
		h.PushActionResultToast(true, toastMsg)
		return
	}
	if err != nil {
		h.pushToastOnUI(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	h.leavePluginRailPageOnUI()
	if h.deps.ReloadSessions != nil {
		h.deps.ReloadSessions()
	}
	if h.deps.OpenSession != nil {
		h.deps.OpenSession(createdID)
	}
	if h.deps.ApplyComposerDraft != nil {
		h.deps.ApplyComposerDraft(h.deps.App.DraftTarget(createdID), draft, true, nil)
	}
	h.PushActionResultToast(true, toastMsg)
}

// MatchLocalPRProjectID 遍历已登记项目及其附加目录，读取安全只读 git origin 并匹配目标 PR 仓库。
func MatchLocalPRProjectID(ctx context.Context, projects []project.Project, baseURL, repoFullName string) string {
	if strings.TrimSpace(repoFullName) == "" {
		return ""
	}
	for _, p := range projects {
		if ctx != nil && ctx.Err() != nil {
			return ""
		}
		for _, dir := range append([]string{p.Path}, p.Folders...) {
			if ctx != nil && ctx.Err() != nil {
				return ""
			}
			if d := strings.TrimSpace(dir); d != "" {
				origin, err := gitutil.RunSafeReadLimited(ctx, d, 4096, "remote", "get-url", "origin")
				if err == nil && vcspr.MatchRemoteToPR(strings.TrimSpace(origin), baseURL, repoFullName) {
					return p.ID
				}
			}
		}
	}
	return ""
}

// PreparePRTempWorkspace 在数据目录受控 pr-workspaces 子目录下生成只读 PR.md 临时工作区并返回其绝对路径。
func PreparePRTempWorkspace(dataDir string, req viewspr.HandoffRequest) (string, error) {
	sum := vcspr.PRSummary{
		AccountID:    req.AccountID,
		Platform:     vcspr.Platform(req.Platform),
		BaseURL:      req.BaseURL,
		RepoFullName: req.RepoFullName,
		Number:       req.Number,
		Title:        req.Title,
	}
	slug := strings.TrimSpace(req.WorkspaceSlug)
	if slug == "" || strings.ContainsAny(slug, `/\`) || slug == "." || slug == ".." {
		slug = vcspr.BuildPRWorkspaceSlug(sum)
	}
	md := cmp.Or(strings.TrimSpace(req.Markdown), vcspr.RenderPRMarkdown(vcspr.PRDetail{Summary: sum}))
	return capext.PrepareReadOnlyWorkspaceFile(dataDir, "pr-workspaces", slug, "PR.md", []byte(md))
}
