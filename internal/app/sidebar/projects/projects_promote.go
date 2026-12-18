// projects_promote.go 实现将无项目散聊的临时工作区一键升级为正式项目（支持原地绑定或迁移文件到目标目录）。
package projects

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

// promoteChatWorkspaceDialog 打开原生目录选择框，将散聊临时工作区原地或迁移至所选目录升级为正式项目。
func (a *view) promoteChatWorkspaceDialog(sessionID, chatDir string) {
	if sidebarsess.HasRunningSessionOrSubsessions(a.app, sessionID) {
		a.app.PushToast(ui.Toast{Title: locales.SessionMoveRunningDeniedToast(), Type: "error"})
		return
	}
	dlg := a.app.Host.OpenDirDialog
	if dlg == nil || a.app.RT == nil || !a.app.RT.HasDispatch() {
		return
	}
	update := a.app.RT.Dispatch
	sid, srcDir := sessionID, filepath.Clean(strings.TrimSpace(chatDir))
	go func() {
		paths, err := dlg(mygo.OpenDialogOptions{
			Title:     "选择项目保存目录",
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		targetDir := filepath.Clean(strings.TrimSpace(paths[0]))
		if targetDir == "" {
			return
		}
		copied := 0
		if srcDir != "" && !workspace.SameFilePath(workspace.Canonical(srcDir), workspace.Canonical(targetDir)) {
			n, copyErr := workspace.MigrateChatWorkspaceFiles(srcDir, targetDir)
			if copyErr != nil {
				update(func() {
					a.app.PushToast(ui.Toast{Title: fmt.Sprintf("迁移临时工作区文件失败：%v", copyErr), Type: "error"})
				})
				return
			}
			copied = n
		}
		update(func() {
			proj, err := a.bindPromotedChatProject(sid, targetDir)
			if err != nil {
				a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
				return
			}
			msg := fmt.Sprintf("已转为项目「%s」", proj.Name)
			if copied > 0 {
				msg = fmt.Sprintf("已迁移 %d 个文件并转为项目「%s」", copied, proj.Name)
			}
			a.app.PushToast(ui.Toast{Title: msg, Type: "success"})
		})
	}()
}

// promoteChatWorkspaceToDir 同步将散聊临时工作区迁移（若目标不同）并绑定为正式项目，返回归属项目与迁移文件数。
func (a *view) promoteChatWorkspaceToDir(sessionID, chatDir, targetDir string) (*project.Project, int, error) {
	if sidebarsess.HasRunningSessionOrSubsessions(a.app, sessionID) {
		return nil, 0, errors.New(locales.SessionMoveRunningDeniedToast())
	}
	dst := filepath.Clean(strings.TrimSpace(targetDir))
	if dst == "" {
		return nil, 0, errors.New("目标目录不能为空")
	}
	src := filepath.Clean(strings.TrimSpace(chatDir))
	copied := 0
	if src != "" && !workspace.SameFilePath(workspace.Canonical(src), workspace.Canonical(dst)) {
		n, err := workspace.MigrateChatWorkspaceFiles(src, dst)
		if err != nil {
			return nil, 0, err
		}
		copied = n
	}
	proj, err := a.bindPromotedChatProject(sessionID, dst)
	return proj, copied, err
}

func (a *view) bindPromotedChatProject(sessionID, targetDir string) (*project.Project, error) {
	proj, _ := a.app.FindProjectByPath(targetDir)
	if proj == nil {
		proj = a.createProject("", []string{targetDir})
		if proj == nil {
			return nil, errors.New("创建项目失败")
		}
	}
	a.moveSessionToProject(sessionID, proj.ID)
	if a.host.SyncOpenPanelsWorkspace != nil {
		a.host.SyncOpenPanelsWorkspace(true)
	}
	a.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer)
	return proj, nil
}
