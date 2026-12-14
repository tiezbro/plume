// workspace_roles_test.go 验证项目级 .plume/agents/*.md 角色的创建、无损更新、列举、删除与防提权，
// 以及非法角色名路径穿越、非法 cwd 与符号链接逃逸等负向安全拒绝边界。
package subagents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func withAuthorizedWorkspaceDirs(dirs ...string) plugintest.Option {
	return plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		switch req.Action {
		case "projects":
			projects := make([]map[string]any, 0, len(dirs))
			for i, d := range dirs {
				projects = append(projects, map[string]any{"id": "proj-" + string(rune('a'+i)), "path": d})
			}
			raw, _ := json.Marshal(map[string]any{"projects": projects})
			return pluginapi.CapabilityResult{Data: raw}, nil
		case "list":
			return pluginapi.CapabilityResult{Data: json.RawMessage(`{"sessions":[]}`)}, nil
		default:
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "session not found")
		}
	})
}

func writeTestWorkspaceFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(content)
	cerr := f.Close()
	return errors.Join(werr, cerr)
}

func TestWorkspaceRoleSaveListUpdateDeleteAndReadOnlyGuard(t *testing.T) {
	wsDir := t.TempDir()
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake, withAuthorizedWorkspaceDirs(wsDir))

	// 1. 新建项目级自定义只读角色（故意混入 bash/write 验证只读工具收紧）。
	saveArgs, _ := json.Marshal(map[string]any{
		"name":        "sql-auditor",
		"description": "Audit SQL migrations",
		"readOnly":    true,
		"tools":       []string{"read", "grep", "bash", "write"},
		"prompt":      "Inspect SQL migrations for unsafe DDL.",
		"scope":       "workspace",
		"cwd":         wsDir,
	})
	saveResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      saveArgs,
	})
	if err != nil {
		t.Fatalf("workspace save_role failed: %v", err)
	}
	var saveOut struct {
		OK   bool     `json:"ok"`
		Role RoleSpec `json:"role"`
	}
	if err := json.Unmarshal(saveResp.Result, &saveOut); err != nil {
		t.Fatalf("decode save_role result: %v", err)
	}
	if !saveOut.OK || saveOut.Role.Name != "sql-auditor" || saveOut.Role.Source != RoleSourceWorkspace || !saveOut.Role.ReadOnly {
		t.Fatalf("unexpected saved workspace role: %+v", saveOut)
	}
	if slices.Contains(saveOut.Role.Tools, "bash") || slices.Contains(saveOut.Role.Tools, "write") {
		t.Fatalf("workspace readOnly role must strip bash/write, got %v", saveOut.Role.Tools)
	}

	targetPath := filepath.Join(wsDir, ".plume", "agents", "sql-auditor.md")
	rawBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("expected workspace role file at %q: %v", targetPath, err)
	}
	if !strings.Contains(string(rawBytes), "Inspect SQL migrations for unsafe DDL.") {
		t.Fatalf("unexpected written markdown content:\n%s", string(rawBytes))
	}

	// 2. 通过 list_roles(cwd=wsDir) 应立即可见该项目级角色。
	listArgs, _ := json.Marshal(map[string]any{"cwd": wsDir})
	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCListRoles,
		Args:      listArgs,
	})
	if err != nil {
		t.Fatalf("list_roles(cwd) failed: %v", err)
	}
	var listed struct {
		Roles []RoleSpec `json:"roles"`
	}
	if err := json.Unmarshal(listResp.Result, &listed); err != nil {
		t.Fatalf("decode list_roles: %v", err)
	}
	var foundWS *RoleSpec
	for i := range listed.Roles {
		if listed.Roles[i].Name == "sql-auditor" {
			foundWS = &listed.Roles[i]
		}
	}
	if foundWS == nil || foundWS.Source != RoleSourceWorkspace || foundWS.SourcePath != targetPath {
		t.Fatalf("expected sql-auditor from workspace in list_roles, got %+v", foundWS)
	}

	// 3. 在磁盘文件中插入自定义注释与扩展字段后再次 save_role，验证无损保留 Frontmatter。
	handEdited := "---\n# keep this note\nname: sql-auditor\ndescription: Audit SQL migrations\nmaxTurns: 12\nreadOnly: true\ntools: [read, grep]\n---\nOld prompt.\n"
	if err := writeTestWorkspaceFile(targetPath, handEdited); err != nil {
		t.Fatalf("seed hand-edited file: %v", err)
	}
	updateArgs, _ := json.Marshal(map[string]any{
		"name":        "sql-auditor",
		"description": "Audit SQL migrations v2",
		"readOnly":    true,
		"tools":       []string{"read", "grep"},
		"prompt":      "Updated SQL audit instructions.",
		"scope":       "workspace",
		"cwd":         wsDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      updateArgs,
	}); err != nil {
		t.Fatalf("workspace save_role update failed: %v", err)
	}
	updatedBytes, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("read updated workspace role: %v", err)
	}
	updatedText := string(updatedBytes)
	if !strings.Contains(updatedText, "# keep this note") || !strings.Contains(updatedText, "maxTurns: 12") || !strings.Contains(updatedText, "Updated SQL audit instructions.") {
		t.Fatalf("expected lossless frontmatter preservation on update, got:\n%s", updatedText)
	}

	// 4. 在项目级覆盖内置只读角色 explore（企图放开 readOnly/allTools）必须强制保持只读。
	overrideExploreArgs, _ := json.Marshal(map[string]any{
		"name":        "explore",
		"description": "Custom project explore",
		"readOnly":    false,
		"allTools":    true,
		"tools":       []string{"read", "bash", "write"},
		"prompt":      "Search repository carefully.",
		"scope":       "workspace",
		"cwd":         wsDir,
	})
	ovResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      overrideExploreArgs,
	})
	if err != nil {
		t.Fatalf("workspace override explore failed: %v", err)
	}
	var ovOut struct {
		Role RoleSpec `json:"role"`
	}
	_ = json.Unmarshal(ovResp.Result, &ovOut)
	if !ovOut.Role.ReadOnly || ovOut.Role.AllTools || slices.Contains(ovOut.Role.Tools, "bash") || slices.Contains(ovOut.Role.Tools, "write") {
		t.Fatalf("workspace override of builtin explore must remain strictly read-only, got %+v", ovOut.Role)
	}

	// 5. 删除项目级角色后磁盘文件应移除，且 list_roles 不再返回该角色。
	delArgs, _ := json.Marshal(map[string]any{
		"name":  "sql-auditor",
		"scope": "workspace",
		"cwd":   wsDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCDeleteRole,
		Args:      delArgs,
	}); err != nil {
		t.Fatalf("workspace delete_role failed: %v", err)
	}
	if _, err := os.Stat(targetPath); !os.IsNotExist(err) {
		t.Fatalf("expected %q to be deleted, stat err=%v", targetPath, err)
	}

	listAfterResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCListRoles,
		Args:      listArgs,
	})
	if err != nil {
		t.Fatalf("list_roles after delete failed: %v", err)
	}
	var listedAfter struct {
		Roles []RoleSpec `json:"roles"`
	}
	_ = json.Unmarshal(listAfterResp.Result, &listedAfter)
	for _, r := range listedAfter.Roles {
		if r.Name == "sql-auditor" {
			t.Fatalf("deleted workspace role sql-auditor must not remain in list_roles")
		}
	}
}

func TestWorkspaceRoleSecurityRejections(t *testing.T) {
	wsDir := t.TempDir()
	cleanWS := t.TempDir()
	symDirWS := t.TempDir()
	outsideDir := t.TempDir()
	unauthorizedDir := t.TempDir()
	fake := newFakeSubsessionHost()
	h, _ := newTestHarness(t, fake, withAuthorizedWorkspaceDirs(wsDir, cleanWS, symDirWS))

	// 1. 非法角色名（含路径穿越、分隔符、点号、空名、大写、NUL）在 save_role 与 delete_role 均必须被拒。
	badNames := []string{
		"",
		"..",
		".",
		"../escape",
		"sub/role",
		`sub\role`,
		".hidden",
		"role.md",
		"BadUpper",
		"-leading",
		"trailing-",
		"bad\x00name",
	}
	for _, bad := range badNames {
		sArgs, _ := json.Marshal(map[string]any{
			"name":   bad,
			"prompt": "do work",
			"scope":  "workspace",
			"cwd":    wsDir,
		})
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: SettingsSlotID,
			Method:    RPCSaveRole,
			Args:      sArgs,
		}); err == nil {
			t.Fatalf("save_role must reject invalid workspace role name %q", bad)
		}

		dArgs, _ := json.Marshal(map[string]any{
			"name":  bad,
			"scope": "workspace",
			"cwd":   wsDir,
		})
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: SettingsSlotID,
			Method:    RPCDeleteRole,
			Args:      dArgs,
		}); err == nil {
			t.Fatalf("delete_role must reject invalid workspace role name %q", bad)
		}
	}

	// 2. 非法 cwd（空路径、相对路径、不存在目录、普通文件、符号链接根目录）必须被拒。
	regularFile := filepath.Join(wsDir, "not-a-dir")
	if err := writeTestWorkspaceFile(regularFile, "plain"); err != nil {
		t.Fatalf("create regular file: %v", err)
	}
	symlinkRoot := filepath.Join(outsideDir, "ws-link")
	if err := os.Symlink(wsDir, symlinkRoot); err != nil {
		t.Fatalf("create symlink root: %v", err)
	}
	badCWDs := []string{
		"",
		"relative/workspace",
		filepath.Join(wsDir, "does-not-exist"),
		regularFile,
		symlinkRoot,
	}
	for _, badCWD := range badCWDs {
		sArgs, _ := json.Marshal(map[string]any{
			"name":   "valid-role",
			"prompt": "do work",
			"scope":  "workspace",
			"cwd":    badCWD,
		})
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: SettingsSlotID,
			Method:    RPCSaveRole,
			Args:      sArgs,
		}); err == nil {
			t.Fatalf("save_role must reject invalid cwd %q", badCWD)
		}

		dArgs, _ := json.Marshal(map[string]any{
			"name":  "valid-role",
			"scope": "workspace",
			"cwd":   badCWD,
		})
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: SettingsSlotID,
			Method:    RPCDeleteRole,
			Args:      dArgs,
		}); err == nil {
			t.Fatalf("delete_role must reject invalid cwd %q", badCWD)
		}
	}

	// 3. 未知 scope 必须被拒。
	badScopeArgs, _ := json.Marshal(map[string]any{
		"name":   "valid-role",
		"prompt": "do work",
		"scope":  "global",
		"cwd":    wsDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      badScopeArgs,
	}); err == nil {
		t.Fatalf("save_role must reject unknown scope")
	}

	// 4. 删除不存在的项目级角色必须返回错误，且不得擅自创建 .plume/agents 目录。
	missingDelArgs, _ := json.Marshal(map[string]any{
		"name":  "explore",
		"scope": "workspace",
		"cwd":   cleanWS,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCDeleteRole,
		Args:      missingDelArgs,
	}); err == nil {
		t.Fatalf("delete_role must fail when workspace role file does not exist")
	}
	if _, err := os.Stat(filepath.Join(cleanWS, ".plume")); !os.IsNotExist(err) {
		t.Fatalf("delete_role on missing workspace role must not create .plume directory")
	}

	// 5. 符号链接攻击：目标 .md 文件或 .plume/agents 目录为符号链接时，写删均须拒收且不破坏外部或内部目标文件。
	outsideVictim := filepath.Join(outsideDir, "victim.md")
	if err := writeTestWorkspaceFile(outsideVictim, "untouched"); err != nil {
		t.Fatalf("create outside victim: %v", err)
	}
	agentsDir := filepath.Join(wsDir, ".plume", "agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatalf("mkdir agentsDir: %v", err)
	}
	symlinkTarget := filepath.Join(agentsDir, "evil.md")
	if err := os.Symlink(outsideVictim, symlinkTarget); err != nil {
		t.Fatalf("create symlink target: %v", err)
	}

	symSaveArgs, _ := json.Marshal(map[string]any{
		"name":   "evil",
		"prompt": "overwrite attempt",
		"scope":  "workspace",
		"cwd":    wsDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      symSaveArgs,
	}); err == nil {
		t.Fatalf("save_role must reject symlink target file")
	}

	symDelArgs, _ := json.Marshal(map[string]any{
		"name":  "evil",
		"scope": "workspace",
		"cwd":   wsDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCDeleteRole,
		Args:      symDelArgs,
	}); err == nil {
		t.Fatalf("delete_role must reject symlink target file")
	}

	victimAfter, err := os.ReadFile(outsideVictim)
	if err != nil || string(victimAfter) != "untouched" {
		t.Fatalf("outside victim file was modified or removed: content=%q err=%v", string(victimAfter), err)
	}

	if err := os.MkdirAll(filepath.Join(symDirWS, ".plume"), 0o755); err != nil {
		t.Fatalf("mkdir .plume: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(symDirWS, ".plume", "agents")); err != nil {
		t.Fatalf("symlink .plume/agents: %v", err)
	}
	symDirArgs, _ := json.Marshal(map[string]any{
		"name":   "escape-dir",
		"prompt": "escape attempt",
		"scope":  "workspace",
		"cwd":    symDirWS,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      symDirArgs,
	}); err == nil {
		t.Fatalf("save_role must reject symlink .plume/agents directory")
	}

	// 6. 同根目录内的相对符号链接也必须被拒绝（os.OpenRoot + r.Lstat 双重防线）。
	insideTarget := filepath.Join(wsDir, "README.md")
	if err := writeTestWorkspaceFile(insideTarget, "keep-readme"); err != nil {
		t.Fatalf("create inside README: %v", err)
	}
	if err := os.Symlink("../../README.md", filepath.Join(agentsDir, "inroot-link.md")); err != nil {
		t.Fatalf("create in-root symlink: %v", err)
	}
	inRootArgs, _ := json.Marshal(map[string]any{
		"name":   "inroot-link",
		"prompt": "overwrite readme",
		"scope":  "workspace",
		"cwd":    wsDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      inRootArgs,
	}); err == nil {
		t.Fatalf("save_role must reject in-root symlink target")
	}
	if got, err := os.ReadFile(insideTarget); err != nil || string(got) != "keep-readme" {
		t.Fatalf("inside README must remain untouched, got=%q err=%v", string(got), err)
	}

	// 7. 未在宿主项目列表或会话工作目录登记的任意宿主机目录，写/删/列举均必须返回 CodePermissionDenied。
	unauthSaveArgs, _ := json.Marshal(map[string]any{
		"name":   "rogue",
		"prompt": "write anywhere",
		"scope":  "workspace",
		"cwd":    unauthorizedDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCSaveRole,
		Args:      unauthSaveArgs,
	}); err == nil || !strings.Contains(err.Error(), "authorized") {
		t.Fatalf("save_role must reject unauthorized host dir, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(unauthorizedDir, ".plume")); !os.IsNotExist(err) {
		t.Fatalf("unauthorized save_role must not create .plume directory")
	}

	unauthDelArgs, _ := json.Marshal(map[string]any{
		"name":  "rogue",
		"scope": "workspace",
		"cwd":   unauthorizedDir,
	})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCDeleteRole,
		Args:      unauthDelArgs,
	}); err == nil || !strings.Contains(err.Error(), "authorized") {
		t.Fatalf("delete_role must reject unauthorized host dir, got err=%v", err)
	}

	unauthListArgs, _ := json.Marshal(map[string]any{"cwd": unauthorizedDir})
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: SettingsSlotID,
		Method:    RPCListRoles,
		Args:      unauthListArgs,
	}); err == nil || !strings.Contains(err.Error(), "authorized") {
		t.Fatalf("list_roles must reject unauthorized host dir, got err=%v", err)
	}
}
