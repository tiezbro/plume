package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"plume/internal/core/workspace"
)

func TestSeatbeltProfileGeneration(t *testing.T) {
	ws := t.TempDir()
	ro := SeatbeltProfile(Policy{Mode: ModeReadOnly, WorkspaceRoot: ws})
	if !strings.Contains(ro, "(deny file-write*)") || !strings.Contains(ro, `(literal "/dev/null")`) || strings.Contains(ro, ws) {
		t.Fatalf("read-only profile 异常：%s", ro)
	}
	if !strings.Contains(ro, "com.apple.coreservices.launchservicesd") {
		t.Fatalf("应包含 HANDS_OFF 规则：%s", ro)
	}

	ww := SeatbeltProfile(Policy{Mode: ModeWorkspaceWrite, WorkspaceRoot: ws})
	if !strings.Contains(ww, "(subpath ") {
		t.Fatalf("workspace-write 应放行工作区与临时目录：%s", ww)
	}

	full := SeatbeltProfile(Policy{Mode: ModeFullAccess, WorkspaceRoot: ws})
	if strings.Contains(full, "(deny file-write*)") {
		t.Fatalf("full access 不应包含 deny file-write*：%s", full)
	}

	dataDir := filepath.Join(t.TempDir(), ".plume-mygo")
	scratch := filepath.Join(dataDir, "scratch", "s1")
	wwProtected := SeatbeltProfile(Policy{
		Mode:          ModeWorkspaceWrite,
		WorkspaceRoot: ws,
		DataDir:       dataDir,
		ScratchDirs:   []string{scratch},
	})
	idxAllow := strings.Index(wwProtected, "(allow file-write* (subpath ")
	idxDenyData := strings.Index(wwProtected, "(deny file-write* (subpath ")
	idxAllowScratch := strings.LastIndex(wwProtected, workspace.Canonical(scratch))
	if idxAllow < 0 || idxDenyData < idxAllow || idxAllowScratch < idxDenyData {
		t.Fatalf("SBPL 规则顺序应为 allow roots -> deny DataDir/.ssh -> allow scratch：%s", wwProtected)
	}

	// 验证 Seatbelt 同步覆盖统一宿主敏感凭据清单与工作区 .git/config。
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		hc := workspace.Canonical(home)
		for _, mustDeny := range []string{
			filepath.Join(hc, ".codex", "auth.json"),
			filepath.Join(hc, ".claude", ".credentials.json"),
			filepath.Join(hc, ".kube"),
			filepath.Join(hc, ".docker", "config.json"),
			filepath.Join(hc, ".git-credentials"),
			filepath.Join(hc, ".npmrc"),
			filepath.Join(hc, ".netrc"),
			filepath.Join(hc, ".config", "gh"),
			filepath.Join(hc, ".config", "gcloud"),
			filepath.Join(hc, ".azure"),
			filepath.Join(workspace.Canonical(ws), ".git", "config"),
			filepath.Join(workspace.Canonical(ws), ".git", "hooks"),
		} {
			if !strings.Contains(wwProtected, mustDeny) {
				t.Errorf("SeatbeltProfile 缺少对敏感路径 %q 的写入拦截：%s", mustDeny, wwProtected)
			}
		}
	}
}

func TestWindowsEnvCaseInsensitiveDedup(t *testing.T) {
	m := envSliceToMapCaseAware([]string{"Temp=C:\\Old", "Path=C:\\Sys"}, true)
	setEnvKeyCaseAware(m, "TEMP", `C:\PrivateTemp`, true)
	setEnvKeyCaseAware(m, "PATH", `C:\Sys;C:\Tools`, true)
	if len(m) != 2 || m["TEMP"] != `C:\PrivateTemp` || m["PATH"] != `C:\Sys;C:\Tools` {
		t.Fatalf("Windows 环境变量大小写去重合并失败：%#v", m)
	}
}

func TestSeatbeltRealEnforcementOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅在 macOS 上测试真实 Seatbelt 拦截")
	}
	if _, ok := ProbeSeatbelt(); !ok {
		t.Skip("当前沙箱环境中不可嵌套 sandbox-exec")
	}
	ws := t.TempDir()

	// workspace-write：能写工作区。
	prepOK, err := PrepareCommand(context.Background(), Policy{Mode: ModeWorkspaceWrite, WorkspaceRoot: ws}, "echo ok > inside.txt", ws)
	if err != nil {
		t.Fatal(err)
	}
	defer prepOK.Cleanup()
	if out, err := prepOK.Cmd.CombinedOutput(); err != nil {
		t.Fatalf("工作区内写入应成功：%v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(ws, "inside.txt")); err != nil {
		t.Fatal("工作区内文件应已创建:", err)
	}

	// read-only：连工作区与临时目录也不允许写，只有 /dev/null 放行。
	prepDeny, err := PrepareCommand(context.Background(), Policy{Mode: ModeReadOnly, WorkspaceRoot: ws}, "echo no > blocked.txt", ws)
	if err != nil {
		t.Fatal(err)
	}
	defer prepDeny.Cleanup()
	if out, err := prepDeny.Cmd.CombinedOutput(); err == nil {
		t.Fatalf("read-only 模式下写入应被 Seatbelt 拦截，但成功了：%s", out)
	} else if !LooksDenied(string(out)) {
		t.Fatalf("read-only 拦截输出应被 LooksDenied 识别，实际：%s", out)
	}

	prepDevNull, err := PrepareCommand(context.Background(), Policy{Mode: ModeReadOnly, WorkspaceRoot: ws}, "echo ok >/dev/null", ws)
	if err != nil {
		t.Fatal(err)
	}
	defer prepDevNull.Cleanup()
	if out, err := prepDevNull.Cmd.CombinedOutput(); err != nil {
		t.Fatalf("read-only 应允许重定向到 /dev/null：%v %s", err, out)
	}
}
