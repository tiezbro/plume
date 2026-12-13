package sandbox

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSanitizeAndQuietEnvInjection(t *testing.T) {
	m := map[string]string{
		"PATH":                  "/usr/bin:/bin",
		"SHLVL":                 "3",
		"TERM_PROGRAM":          "iTerm.app",
		"ITERM_SESSION_ID":      "abc",
		"TMUX":                  "/tmp/tmux",
		"ELECTRON_RUN_AS_NODE":  "1",
		"DISABLE_AUTO_UPDATE":   "true",
		"CUSTOM_USER_API_TOKEN": "keep-me",
	}
	SanitizeEnvMap(m)
	for _, dropped := range []string{"SHLVL", "TERM_PROGRAM", "ITERM_SESSION_ID", "TMUX", "ELECTRON_RUN_AS_NODE", "DISABLE_AUTO_UPDATE"} {
		if _, ok := m[dropped]; ok {
			t.Errorf("瞬态/终端变量 %s 应被消毒剔除", dropped)
		}
	}
	if m["CUSTOM_USER_API_TOKEN"] != "keep-me" {
		t.Fatal("普通用户环境变量不应被误删")
	}

	t.Setenv("PLUME_RIPGREP", filepath.Join(t.TempDir(), "rg"))
	envMap := envSliceToMap(CommandEnv(map[string]string{"EXTRA_TEST": "ok"}))
	for k, want := range map[string]string{
		"TERM":                "dumb",
		"NO_COLOR":            "1",
		"GIT_PAGER":           "cat",
		"PAGER":               "cat",
		"GIT_TERMINAL_PROMPT": "0",
		"PYTHONIOENCODING":    "utf-8",
		"EXTRA_TEST":          "ok",
	} {
		if envMap[k] != want {
			t.Errorf("CommandEnv[%s] = %q, want %q", k, envMap[k], want)
		}
	}
	if !strings.Contains(envMap["PATH"], filepath.Dir(os.Getenv("PLUME_RIPGREP"))) {
		t.Errorf("PATH 应追加 PLUME_RIPGREP 所在目录，got=%q", envMap["PATH"])
	}
}

func TestShellSelectionAndPowerShellScriptFormat(t *testing.T) {
	// Unix 下 zsh 应带 +o nomatch -c
	zshSpec := ShellSpec{Path: "/bin/zsh", Kind: ShellPOSIX, Name: "zsh"}
	args, cleanup, err := BuildShellArgs(zshSpec, "ls *.go")
	if err != nil {
		t.Fatal(err)
	}
	if cleanup != nil {
		cleanup()
	}
	if len(args) != 4 || args[0] != "+o" || args[1] != "nomatch" || args[2] != "-c" {
		t.Fatalf("zsh 参数应为 [+o nomatch -c cmd]，got=%v", args)
	}

	// Unix 下不支持 fish，自动回落到 POSIX shell。
	gotUnix := resolveShellFor("darwin", ModeWorkspaceWrite, "", "/opt/homebrew/bin/fish", "")
	if gotUnix.Name == "fish" {
		t.Fatalf("不应直接将 fish 作为受控命令 Shell：%v", gotUnix)
	}

	// Windows 受限沙箱（read-only / workspace-write）强制走 PowerShell，即使用户设了 git bash。
	gotWinRO := resolveShellFor("windows", ModeReadOnly, "", "", "")
	if gotWinRO.Kind != ShellPowerShell {
		t.Fatalf("Windows 受限沙箱必须强制使用 PowerShell，got=%+v", gotWinRO)
	}

	// PowerShell 脚本包装应含 UTF-8 BOM、UTF-8 编码声明与错误码透传。
	raw := FormatPowerShellScript("Write-Output 'hi'")
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("PowerShell .ps1 脚本必须带 UTF-8 BOM")
	}
	text := string(raw[3:])
	if !strings.Contains(text, "[Console]::OutputEncoding") || !strings.Contains(text, "$LASTEXITCODE") {
		t.Fatalf("PowerShell 脚本包装缺失编码或退出码透传：%q", text)
	}
}

func TestWindowsCapabilitySIDAndLooksDenied(t *testing.T) {
	wsSID1 := WindowsCapabilitySID(`C:\Users\Alice\Proj`, "")
	wsSID2 := WindowsCapabilitySID(`c:/users/alice/proj`, "")
	tmpSID := WindowsCapabilitySID(`C:\Users\Alice\Proj`, "temp")
	if wsSID1 != wsSID2 {
		t.Fatalf("同工作区大小写/斜杠变体应得到相同能力 SID：%s vs %s", wsSID1, wsSID2)
	}
	if !strings.HasPrefix(wsSID1, "S-1-4-") || !strings.HasSuffix(tmpSID, "-1") || wsSID1 == tmpSID {
		t.Fatalf("工作区与私有临时目录能力 SID 格式或域隔离异常：ws=%s temp=%s", wsSID1, tmpSID)
	}
	if !LooksDenied("Access is denied") || !LooksDenied("Operation not permitted") || !LooksDenied("Win32 error 5") {
		t.Fatal("LooksDenied 漏判真实沙箱拒绝输出")
	}
	if LooksDenied("git@github.com: Permission denied (publickey).") {
		t.Fatal("LooksDenied 不应误判 SSH 公钥认证失败")
	}
}

func TestCommandEnvContextBoundsSlowLoginProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不执行 Unix 登录 Shell 探测")
	}
	t.Setenv("TERM", "dumb")
	t.Setenv("TERM_PROGRAM", "")

	// 模拟进行中的慢速登录 Shell 探测，验证有界 ctx 会按时回退而不饿死调用方预算。
	blockCh := make(chan struct{})
	loginEnvMu.Lock()
	origDone, origWait, origCached := loginEnvDone, loginEnvWaitCh, loginEnvCached
	loginEnvDone = false
	loginEnvWaitCh = blockCh
	loginEnvCached = nil
	loginEnvMu.Unlock()
	t.Cleanup(func() {
		close(blockCh)
		loginEnvMu.Lock()
		loginEnvDone, loginEnvWaitCh, loginEnvCached = origDone, origWait, origCached
		loginEnvMu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	envMap := envSliceToMap(CommandEnvContext(ctx, map[string]string{"HOOK_EXTRA": "ok"}))
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("CommandEnvContext 未在 ctx 超时内回退：elapsed=%s", elapsed)
	}
	if envMap["HOOK_EXTRA"] != "ok" || envMap["NO_COLOR"] != "1" || envMap["TERM"] != "dumb" {
		t.Fatalf("回退环境缺少预期键：extra=%q no_color=%q term=%q", envMap["HOOK_EXTRA"], envMap["NO_COLOR"], envMap["TERM"])
	}
}
