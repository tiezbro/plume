// settings_editor_test.go 回归验证子智能体角色编辑器（V14）：
// 新建/形象选择/工具分段与勾选/脏草稿原地放弃确认与离页留存/保存错误保草稿/
// 删除确认与内置恢复默认，以及用户与工作区作用域下 saveRole/deleteRole 显式透传 scope 与 cwd。
package subagents

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSettingsEditorCreateEditRestoreDeleteAndDrafts(t *testing.T) {
	be := newSettingsTestBackend()
	shownSig := ui.NewSignal(true)
	v := be.newViewWithShown(settingsInitialContext{
		Projects:        []settingsProjectChoice{{ID: "p1", Name: "RepoA", Path: "/ws/repo-a"}},
		Models:          settingsTestModels(),
		DefaultModel:    "anthropic/claude-sonnet",
		DefaultThinking: "medium",
	}, shownSig)

	darkSig := ui.NewSignal(false)
	tester := newSettingsViewTester(t, v, Deps{}, darkSig)
	tester.Frame()
	tester.Frame()

	// 1. 新建自定义角色：打开编辑器 -> 随机换形象 -> 4 家族 7 态预览选择器 -> 填写字段与工具白名单。
	if err := tester.Click("新建"); err != nil {
		t.Fatalf("click New button failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("新建子智能体") {
		t.Fatalf("expected new subagent editor dialog; texts=%q", tester.Texts())
	}
	if tester.HasText("强制只读（禁用写文件与命令执行）") {
		t.Fatalf("editor should match c9e681b7 without extra read-only switch; texts=%q", tester.Texts())
	}

	if err := tester.Click("随机换一个"); err != nil {
		t.Fatalf("click shuffle avatar failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("换个形象"); err != nil {
		t.Fatalf("open avatar picker failed: %v", err)
	}
	tester.Frame()
	for _, want := range []string{"形状", "颜色", "多态表情预览", "AI 卵石", "小幽灵", "3D 方块", "像素机器人", "思考"} {
		if !tester.HasText(want) {
			t.Fatalf("expected 4-family avatar picker text %q; texts=%q", want, tester.Texts())
		}
	}
	if err := tester.Click("思考"); err != nil {
		t.Fatalf("click preview state thinking failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("3D 方块"); err != nil {
		t.Fatalf("click cube family failed: %v", err)
	}
	tester.Frame()
	// 收起形象选择器时不应误关编辑器弹窗（BlockClose 保护）。
	if err := tester.Click("换个形象"); err != nil {
		t.Fatalf("close avatar picker failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("新建子智能体") {
		t.Fatal("closing avatar picker must not dismiss editor dialog")
	}

	// 填写表单并勾选自定义工具 bash。
	if err := tester.Click("调用名"); err != nil {
		t.Fatalf("focus name field failed: %v", err)
	}
	tester.Type("doc-auditor")
	if err := tester.Click("用途"); err != nil {
		t.Fatalf("focus purpose field failed: %v", err)
	}
	tester.Type("Audit technical docs")
	if err := tester.Click("指令"); err != nil {
		t.Fatalf("focus prompt textarea failed: %v", err)
	}
	tester.Type("Verify documentation accuracy against source code.")
	tester.Frame()

	if err := tester.Click("bash"); err != nil {
		t.Fatalf("toggle bash tool checkbox failed: %v", err)
	}
	tester.Frame()

	// 2. 脏草稿点取消弹出原地放弃确认条；点「继续编辑」保留；离页（Shown=false）暂存草稿并在重开时恢复。
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("click cancel on dirty editor failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("还有未保存的改动") || !tester.HasText("放弃改动") {
		t.Fatalf("expected in-place discard confirmation bar; texts=%q", tester.Texts())
	}
	if err := tester.Click("继续编辑"); err != nil {
		t.Fatalf("click keep editing failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("还有未保存的改动") {
		t.Fatal("expected discard bar dismissed after keep editing")
	}

	shownSig.Set(false)
	tester.Frame()
	if tester.HasText("新建子智能体") {
		t.Fatal("leaving settings (Shown=false) must close transient editor dialog")
	}
	shownSig.Set(true)
	tester.Frame()
	if err := tester.Click("新建"); err != nil {
		t.Fatalf("reopen New editor failed: %v", err)
	}
	tester.Frame()
	if nameField, ok := tester.AccessByRole(ui.RoleTextField, "调用名"); !ok || nameField.Value != "doc-auditor" {
		t.Fatalf("expected stashed draft restored on reopen, ok=%v value=%q", ok, nameField.Value)
	}

	// 3. 保存失败时保留编辑器与草稿并展示内联错误；恢复正常后保存成功并携带 scope="user", cwd=""。
	be.saveErr = errors.New("storage write failed")
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click save (error path) failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("storage write failed") || !tester.HasText("新建子智能体") {
		t.Fatalf("save failure must keep editor open with inline error; texts=%q", tester.Texts())
	}

	be.saveErr = nil
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click save failed: %v", err)
	}
	tester.Frame()
	tester.Frame()
	if be.lastSaved == nil || be.lastSaved.Name != "doc-auditor" || be.lastSaved.Scope != settingsSourceUser ||
		be.lastSaved.CWD != "" || !slices.Contains(be.lastSaved.Tools, "bash") || !strings.HasPrefix(be.lastSaved.Avatar, "cube-") {
		t.Fatalf("unexpected saved custom role payload: %+v", be.lastSaved)
	}
	if !tester.HasText("doc-auditor") || !tester.HasText("已保存，下次派发时生效") {
		t.Fatalf("expected saved role and notice in list; texts=%q", tester.Texts())
	}

	// 4. 删除自定义角色：点击删除图标 -> 弹出确认框 -> 确认调用 subagents.delete_role（携带 scope="user"）。
	if err := tester.Click("删除 doc-auditor"); err != nil {
		t.Fatalf("click delete doc-auditor failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("删除子智能体「doc-auditor」？") {
		t.Fatalf("expected delete confirm dialog; texts=%q", tester.Texts())
	}
	if err := tester.Click("移到废纸篓"); err != nil {
		if err2 := tester.Click("移到回收站"); err2 != nil {
			t.Fatalf("confirm delete failed: %v / %v", err, err2)
		}
	}
	tester.Frame()
	if be.lastDeleteReq == nil || be.lastDeleteReq.Name != "doc-auditor" ||
		be.lastDeleteReq.Scope != settingsSourceUser || be.lastDeleteReq.CWD != "" {
		t.Fatalf("expected user delete_role with scope/cwd, got %+v", be.lastDeleteReq)
	}

	// 5. 编辑内置只读角色 explore -> 保存为用户覆盖（锁定只读工具）-> 恢复默认调用 delete_role。
	if err := tester.Click("编辑 explore"); err != nil {
		t.Fatalf("click edit builtin explore failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("编辑 @explore") || !tester.HasText("保存为你的自定义版本，内置原版仍可恢复。") {
		t.Fatalf("expected builtin edit dialog subtitle; texts=%q", tester.Texts())
	}
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("save builtin override failed: %v", err)
	}
	tester.Frame()
	tester.Frame()
	if be.lastSaved == nil || !be.lastSaved.ReadOnly || be.lastSaved.Scope != settingsSourceUser {
		t.Fatalf("expected builtin explore override readOnly=true & scope=user, got %+v", be.lastSaved)
	}
	if !tester.HasText("内置 · 已自定义") {
		t.Fatalf("expected customized badge after editing builtin; texts=%q", tester.Texts())
	}

	if err := tester.Click("恢复 explore 的内置指令"); err != nil {
		t.Fatalf("click restore builtin failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("内置 · 已自定义") {
		t.Fatalf("expected customized badge removed after restore; texts=%q", tester.Texts())
	}

	// 5b. 复制内置只读角色 explore -> explore-copy 并切换「全部工具」：保存必须发出 allTools=true, readOnly=false。
	if err := tester.Click("将 explore 复制为新智能体"); err != nil {
		t.Fatalf("click duplicate explore failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("全部工具"); err != nil {
		t.Fatalf("switch copied explore to all tools failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("save copied explore failed: %v", err)
	}
	tester.Frame()
	tester.Frame()
	if be.lastSaved == nil || be.lastSaved.Name != "explore-copy" || !be.lastSaved.AllTools || be.lastSaved.ReadOnly {
		t.Fatalf("expected copied explore with AllTools to save allTools=true readOnly=false, got %+v", be.lastSaved)
	}

	// 6. 切换至项目作用域（RepoA / /ws/repo-a）：新建与删除必须显式透传 scope="workspace" 与 cwd="/ws/repo-a"。
	if err := tester.Click("查看的项目"); err != nil {
		t.Fatalf("open scope menu failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("RepoA"); err != nil {
		t.Fatalf("select RepoA workspace scope failed: %v", err)
	}
	tester.Frame()
	tester.Frame()

	if err := tester.Click("新建"); err != nil {
		t.Fatalf("open New editor in project scope failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("调用名"); err != nil {
		t.Fatalf("focus workspace role name failed: %v", err)
	}
	tester.Type("ws-checker")
	if err := tester.Click("指令"); err != nil {
		t.Fatalf("focus workspace role prompt failed: %v", err)
	}
	tester.Type("Check workspace invariants.")
	tester.Frame()
	// 工作区保存报错时必须显式展错并保留草稿，绝不静默降级到 user 作用域。
	be.saveErr = errors.New("workspace scope unsupported")
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("save workspace role (error path) failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("workspace scope unsupported") || !tester.HasText("新建子智能体") {
		t.Fatalf("workspace save failure must show error and keep editor draft; texts=%q", tester.Texts())
	}
	if be.lastSaved == nil || be.lastSaved.Scope != settingsSourceWorkspace || be.lastSaved.CWD != "/ws/repo-a" {
		t.Fatalf("workspace save error path must still send scope=workspace cwd=/ws/repo-a, got %+v", be.lastSaved)
	}

	be.saveErr = nil
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("save workspace role failed: %v", err)
	}
	tester.Frame()
	tester.Frame()
	if be.lastSaved == nil || be.lastSaved.Name != "ws-checker" ||
		be.lastSaved.Scope != settingsSourceWorkspace || be.lastSaved.CWD != "/ws/repo-a" {
		t.Fatalf("expected workspace save_role to transmit scope=workspace and cwd=/ws/repo-a, got %+v", be.lastSaved)
	}

	// 工作区删除报错时显式展错并保留列表项；恢复后正常删除且透传 scope/cwd。
	be.deleteErr = errors.New("workspace delete denied")
	if err := tester.Click("删除 ws-checker"); err != nil {
		t.Fatalf("click delete ws-checker (error path) failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("移到废纸篓"); err != nil {
		if err2 := tester.Click("移到回收站"); err2 != nil {
			t.Fatalf("confirm workspace delete (error path) failed: %v / %v", err, err2)
		}
	}
	tester.Frame()
	if !tester.HasText("workspace delete denied") || !tester.HasText("ws-checker") {
		t.Fatalf("workspace delete failure must show error and keep role; texts=%q", tester.Texts())
	}

	be.deleteErr = nil
	if err := tester.Click("删除 ws-checker"); err != nil {
		t.Fatalf("click delete ws-checker failed: %v", err)
	}
	tester.Frame()
	if err := tester.Click("移到废纸篓"); err != nil {
		if err2 := tester.Click("移到回收站"); err2 != nil {
			t.Fatalf("confirm workspace delete failed: %v / %v", err, err2)
		}
	}
	tester.Frame()
	if be.lastDeleteReq == nil || be.lastDeleteReq.Name != "ws-checker" ||
		be.lastDeleteReq.Scope != settingsSourceWorkspace || be.lastDeleteReq.CWD != "/ws/repo-a" {
		t.Fatalf("expected workspace delete_role to transmit scope=workspace and cwd=/ws/repo-a, got %+v", be.lastDeleteReq)
	}

	darkSig.Set(true)
	tester.Frame()
	tester.Frame()
	settingsAssertCleanReactive(t, tester)
}
