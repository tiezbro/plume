package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckReadProtectsDataDir(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	credPath := filepath.Join(dataDir, "credentials.json")
	if err := os.WriteFile(credPath, []byte(`{"key":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	scope := Scope{CWD: ws, DataDir: dataDir}
	dec := CheckRead(scope, credPath)
	if dec.Verdict != VerdictAsk || !dec.MustAskHuman || dec.AllowAlways {
		t.Fatalf("读取 DataDir 必须强制人工确认且禁止始终允许，实际得到：%+v", dec)
	}
}

func TestBrokenSymlinkEscapingWorkspaceRequiresApproval(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	target := filepath.Join(dataDir, "future.json")
	link := filepath.Join(ws, "escape.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("当前环境不支持符号链接：%v", err)
	}

	scope := Scope{CWD: ws, DataDir: dataDir}
	if dec := CheckWrite(scope, link); dec.Verdict != VerdictAsk {
		t.Fatalf("指向工作区外不存在目标的断裂软链写入必须拦截审批，实际得到：%+v", dec)
	}
	if dec := CheckRead(scope, link); dec.Verdict != VerdictAsk || !dec.MustAskHuman {
		t.Fatalf("指向 DataDir 不存在目标的断裂软链读取必须拦截人工确认，实际得到：%+v", dec)
	}
}

func TestRelativeBrokenSymlinkThroughSymlinkParentEscapes(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	deep := filepath.Join(outside, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	// /ws/sub -> /outside/a/b；在 /outside/a/b 内放断裂相对软链 escape -> ../target（真实目标 /outside/a/target）
	if err := os.Symlink(deep, filepath.Join(ws, "sub")); err != nil {
		t.Skipf("当前环境不支持符号链接：%v", err)
	}
	if err := os.Symlink("../target", filepath.Join(deep, "escape")); err != nil {
		t.Fatal(err)
	}

	scope := Scope{CWD: ws}
	if dec := CheckWrite(scope, filepath.Join(ws, "sub", "escape")); dec.Verdict != VerdictAsk {
		t.Fatalf("经软链父目录的相对断裂软链逃逸写入必须拦截审批，实际：%+v", dec)
	}
}

func TestDataDirCaseInsensitiveOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS 大小写不敏感路径校验仅在 darwin 运行")
	}
	ws := t.TempDir()
	dataParent := t.TempDir()
	dataDir := filepath.Join(dataParent, ".plume-mygo")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	upperTarget := filepath.Join(dataParent, strings.ToUpper(".plume-mygo"), "sessions.db")
	scope := Scope{CWD: ws, DataDir: dataDir}
	if dec := CheckRead(scope, upperTarget); dec.Verdict != VerdictAsk || !dec.MustAskHuman || dec.AllowAlways {
		t.Fatalf("macOS 大写变体路径必须继续受 DataDir 保护，实际：%+v", dec)
	}
}

func TestSecretPathCoversDotEnvAndCertsAndExemptsExample(t *testing.T) {
	ws := t.TempDir()
	secrets := []string{
		filepath.Join(ws, ".env"),
		filepath.Join(ws, ".env.local"),
		filepath.Join(ws, ".env.production"),
		filepath.Join(ws, ".npmrc"),
		filepath.Join(ws, ".pypirc"),
		filepath.Join(ws, ".docker", "config.json"),
		filepath.Join(ws, "tls", "server.key"),
		filepath.Join(ws, "tls", "ca.pem"),
		filepath.Join(ws, ".ssh", "config"),
		filepath.Join(ws, ".config", "gcloud", "credentials.db"),
	}
	for _, p := range secrets {
		if !IsSecretPath(p) {
			t.Errorf("IsSecretPath(%q) = false, want true", p)
		}
		if dec := CheckRead(Scope{CWD: ws}, p); dec.Verdict != VerdictAsk || !dec.MustAskHuman || dec.AllowAlways {
			t.Errorf("CheckRead(%q) = %+v, want MustAskHuman && !AllowAlways", p, dec)
		}
	}
	safeExamples := []string{
		filepath.Join(ws, ".env.example"),
		filepath.Join(ws, ".env.sample"),
		filepath.Join(ws, ".env.template"),
		filepath.Join(ws, "main.go"),
	}
	for _, p := range safeExamples {
		if IsSecretPath(p) {
			t.Errorf("IsSecretPath(%q) = true, want false", p)
		}
	}
}

func TestHomeAsWorkspaceStillProtectsStartupAndKeyDirs(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("无用户主目录")
	}
	scope := Scope{CWD: home}
	for _, target := range []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".ssh", "authorized_keys"),
		filepath.Join(home, ".aws", "config"),
	} {
		dec := CheckWrite(scope, target)
		if dec.Verdict != VerdictAsk || !dec.MustAskHuman || dec.AllowAlways {
			t.Errorf("即使 CWD=$HOME，写入 %q 也必须强制人工确认且禁止始终允许，实际：%+v", target, dec)
		}
	}
	// 大小写变体绕过与敏感目录内 .env.example 回归校验。
	if !IsSecretPath(filepath.Join(home, ".gnupg", ".env.example")) {
		t.Fatal("敏感目录 ~/.gnupg/.env.example 绝不可被 .env.example 规则豁免")
	}
	if dec := CheckWrite(scope, filepath.Join(strings.ToLower(home), ".zshrc")); dec.Verdict != VerdictAsk || !dec.MustAskHuman {
		t.Fatalf("主目录大小写变体写入 .zshrc 必须强制人工确认，got=%+v", dec)
	}
	customData := filepath.Join(t.TempDir(), "CustomPlumeData")
	if !IsDataDirSecretPath(customData, filepath.Join(strings.ToLower(customData), "credentials.json")) {
		t.Fatal("自定义 DataDir 大小写变体访问 credentials.json 必须被识别为敏感路径")
	}
}

func TestIsSensitiveWritePathForRootsExemptsExtraRoots(t *testing.T) {
	extra := "/var/plume-extra-workspace"
	target := filepath.Join(extra, "src", "app.go")
	if !IsSensitiveWritePath("/tmp/other-ws", target) {
		t.Fatal("未包含在 roots 内的 /var 下路径应被识别为敏感系统写目录")
	}
	if IsSensitiveWritePathForRoots([]string{"/tmp/other-ws", extra}, target) {
		t.Fatal("落在 ExtraRoots 内的路径不应被误判为敏感系统写目录")
	}
	dec := CheckWrite(Scope{CWD: "/tmp/other-ws", ExtraRoots: []string{extra}}, target)
	if dec.Verdict != VerdictAsk || dec.MustAskHuman || !dec.AllowAlways {
		t.Fatalf("ExtraRoots 内文件写入应作为普通工作区外审批（MustAskHuman=false, AllowAlways=true），got=%+v", dec)
	}
}

func TestCanonicalResolvesSymlinkBeforeDotDot(t *testing.T) {
	ws := t.TempDir()
	dataDir := t.TempDir()
	thumbs := filepath.Join(dataDir, "thumbs")
	if err := os.MkdirAll(thumbs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(thumbs, filepath.Join(ws, "sub")); err != nil {
		t.Skipf("当前环境不支持软链：%v", err)
	}
	// /ws/sub/../sessions.db 在 OS 内核指向 dataDir/sessions.db，不得被 filepath.Clean 提前消为 /ws/sessions.db。
	raw := filepath.Join(ws, "sub") + string(filepath.Separator) + ".." + string(filepath.Separator) + "sessions.db"
	dec := CheckWrite(Scope{CWD: ws, DataDir: dataDir}, raw)
	if dec.Verdict != VerdictAsk || !dec.MustAskHuman || dec.AllowAlways {
		t.Fatalf("经软链目录 + .. 逃逸至 DataDir 必须强制人工确认，got=%+v", dec)
	}
	// 回归（P1-3）：断裂相对软链目标本身含 "mid/../sessions.db" 时，不得在拼接阶段被 filepath.Join 提前消去 mid/..。
	escapeLink := filepath.Join(ws, "escape")
	if err := os.Symlink("sub/../sessions.db", escapeLink); err != nil {
		t.Fatal(err)
	}
	dec2 := CheckWrite(Scope{CWD: ws, DataDir: dataDir}, escapeLink)
	if dec2.Verdict != VerdictAsk || !dec2.MustAskHuman || dec2.AllowAlways {
		t.Fatalf("相对软链目标含 sub/../sessions.db 必须强制拦截，got=%+v", dec2)
	}
	// 回归（P1）：~/ 前缀展开不得提前词法消去软链后的 ".."。
	t.Setenv("HOME", ws)
	dec3 := CheckWrite(Scope{CWD: ws, DataDir: dataDir}, "~/sub/../sessions.db")
	if dec3.Verdict != VerdictAsk || !dec3.MustAskHuman || dec3.AllowAlways {
		t.Fatalf("~/sub/../sessions.db 经软链逃逸至 DataDir 必须强制拦截，got=%+v", dec3)
	}
}

func TestAgentCLICredentialRedlinePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()

	credTargets := []string{
		filepath.Join(home, ".codex", "auth.json"),
		filepath.Join(home, ".pi", "agent", "auth.json"),
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity-cli", "oauth.json"),
		filepath.Join(ws, "antigravity-oauth-token"),
		filepath.Join(home, "tmp", "my-antigravity-oauth-token.json"),
		filepath.Join(home, "antigravity-oauth-token", "session.json"),
		filepath.Join(home, ".claude", ".credentials.json"),
		filepath.Join(home, ".git-credentials"),
		filepath.Join(ws, ".git-credentials"),
		filepath.Join(home, "chatgpt_auth.json"),
		filepath.Join(ws, "chatgpt_auth.json"),
	}

	// 即使 CWD=$HOME 或 AllowedPaths 附带 $HOME，所有外部 CLI 凭据都必须强制人审且不可永久授权。
	scope := Scope{CWD: home, ExtraRoots: []string{ws}, AllowedPaths: []string{home, ws}}
	for _, target := range credTargets {
		if !IsHostSecretPath(target) {
			t.Errorf("IsHostSecretPath(%q) = false, want true", target)
		}
		if !IsSecretPath(target) {
			t.Errorf("IsSecretPath(%q) = false, want true", target)
		}
		if !IsPersistenceOrCredWritePath(target) {
			t.Errorf("IsPersistenceOrCredWritePath(%q) = false, want true", target)
		}
		rDec := CheckRead(scope, target)
		if rDec.Verdict != VerdictAsk || !rDec.MustAskHuman || rDec.AllowAlways || rDec.IsWorkspaceEnv {
			t.Errorf("CheckRead(%q) = %+v, want VerdictAsk+MustAskHuman+!AllowAlways+!IsWorkspaceEnv", target, rDec)
		}
		wDec := CheckWrite(scope, target)
		if wDec.Verdict != VerdictAsk || !wDec.MustAskHuman || wDec.AllowAlways || wDec.IsWorkspaceEnv {
			t.Errorf("CheckWrite(%q) = %+v, want VerdictAsk+MustAskHuman+!AllowAlways+!IsWorkspaceEnv", target, wDec)
		}
	}

	// 凭据目录内的 .env 不得被误判为可放行的工作区本地 .env。
	if IsWorkspaceEnvPath(scope, filepath.Join(home, ".gemini", "antigravity-cli", ".env")) {
		t.Fatal("~/.gemini/antigravity-cli/.env 不得命中 IsWorkspaceEnvPath")
	}

	// 同目录普通非凭据配置文件不得误杀。
	xdgGitCfg := filepath.Join(home, ".config", "git", "config")
	if !IsPersistenceOrCredWritePath(xdgGitCfg) {
		t.Errorf("IsPersistenceOrCredWritePath(%q) = false, want true", xdgGitCfg)
	}
	if wDec := CheckWrite(scope, xdgGitCfg); wDec.Verdict != VerdictAsk || !wDec.MustAskHuman || wDec.AllowAlways {
		t.Errorf("CheckWrite(%q) = %+v, want VerdictAsk+MustAskHuman+!AllowAlways", xdgGitCfg, wDec)
	}

	safeSiblings := []string{
		filepath.Join(home, ".codex", "config.toml"),
		filepath.Join(home, ".pi", "agent", "settings.json"),
		filepath.Join(home, ".gemini", "settings.json"),
		filepath.Join(home, ".claude", "CLAUDE.md"),
		filepath.Join(home, ".gitconfig"),
		filepath.Join(ws, "auth.json"),
	}
	for _, target := range safeSiblings {
		if IsHostSecretPath(target) || IsSecretPath(target) || IsPersistenceOrCredWritePath(target) {
			t.Errorf("非凭据文件 %q 不应命中凭据红线", target)
		}
	}
}
