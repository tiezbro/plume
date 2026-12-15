// projects_create_newchat_test.go 验证「创建项目」对话框提交成功后立即基于新项目打开新对话。
package projects

import (
	"path/filepath"
	"testing"

	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
)

func TestSubmitProjectCreateOpensNewChatInCreatedProject(t *testing.T) {
	projDir := t.TempDir()
	appDir := t.TempDir()

	a := &state.App{
		Prefs: state.DefaultPreferences(),
		Projects: []project.Project{
			{ID: "p-old", Name: "OldProj", Path: appDir, Folders: []string{appDir}},
		},
		Sessions: []session.Summary{
			{ID: "sess-old", ProjectID: "p-old", CWD: appDir},
		},
	}
	left := pane.NewChatPane("left", pane.ModeFull)
	left.SessionID = "sess-old"
	a.Composer.Panes.Primary = left
	a.Composer.Panes.ActiveID = left.ID
	a.CurrentID = "sess-old"
	a.Workspace.ProjectCreate = &state.ProjectCreateState{Name: "FreshProj", Folders: []string{projDir}}

	var opened []string
	h := &Host{OpenSession: func(sessionID string) { opened = append(opened, sessionID) }}
	v := newView(a, h)
	v.submitProjectCreate()

	if a.Workspace.ProjectCreate != nil {
		t.Fatalf("创建成功后对话框应关闭")
	}
	if len(a.Projects) != 2 {
		t.Fatalf("应新增一个项目，got=%d", len(a.Projects))
	}
	created := a.Projects[1]
	// macOS t.TempDir 经 /var 软链，project.New 会解析为 /private/var 真实路径。
	realProjDir, err := filepath.EvalSymlinks(projDir)
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != "FreshProj" || created.Path != realProjDir {
		t.Fatalf("新项目登记不符：got=%+v", created)
	}
	if a.Prefs.SelectedProjectID != created.ID {
		t.Fatalf("新对话项目应切到新建项目，got=%q want=%q", a.Prefs.SelectedProjectID, created.ID)
	}
	if len(opened) != 1 || opened[0] != "" {
		t.Fatalf("创建完成后应打开一次新对话，got=%v", opened)
	}
}
