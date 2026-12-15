// direct_test.go 覆盖 DirectLauncher 的 staging 校验、环境净化、NO_PROXY 硬化、进程树原子回收、取消与并发关闭。
package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	pluginhost "plume/internal/plugin/host"
)

const directProbeModeEnv = "PLUME_DIRECT_PROBE_MODE"

var (
	directProbeOnce  sync.Once
	directProbeBytes []byte
	directProbeErr   error
)

// buildDirectProbeBytes 仅编译一次跨平台轻量 Go 探针并将二进制字节缓存在内存，构建目录随 t.TempDir 自动回收零残留。
func buildDirectProbeBytes(t *testing.T) []byte {
	t.Helper()
	directProbeOnce.Do(func() {
		srcDir, err := os.MkdirTemp("", "plume-direct-probe-src-*")
		if err != nil {
			directProbeErr = err
			return
		}
		defer func() {
			// 编译完成后即清理临时目录；失败不影响错误回传。
			_ = os.RemoveAll(srcDir)
		}()

		probeSrc := `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

type envReport struct {
	Args []string ` + "`json:\"args\"`" + `
	CWD  string   ` + "`json:\"cwd\"`" + `
	Exe  string   ` + "`json:\"exe\"`" + `
	Env  []string ` + "`json:\"env\"`" + `
}

func main() {
	mode := os.Getenv("PLUME_DIRECT_PROBE_MODE")
	switch mode {
	case "inspect":
		cwd, _ := os.Getwd()
		exe, _ := os.Executable()
		_ = json.NewEncoder(os.Stdout).Encode(envReport{
			Args: os.Args,
			CWD:  cwd,
			Exe:  exe,
			Env:  os.Environ(),
		})
	case "spawn-grandchild", "exit-with-grandchild":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		gc := exec.Command(exe)
		gc.Env = append(os.Environ(), "PLUME_DIRECT_PROBE_MODE=sleep-grandchild")
		gc.Stdout = os.Stdout
		gc.Stderr = os.Stderr
		if err := gc.Start(); err != nil {
			os.Exit(3)
		}
		_, _ = fmt.Fprintf(os.Stdout, "GRANDCHILD_PID=%d\n", gc.Process.Pid)
		if mode == "exit-with-grandchild" {
			os.Exit(0)
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "sleep-grandchild":
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM)
		select {}
	case "hold":
		_, _ = io.Copy(io.Discard, os.Stdin)
	default:
		os.Exit(9)
	}
}
`
		if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module example.invalid/directprobe\n\ngo 1.22.0\n"), 0o600); err != nil {
			directProbeErr = err
			return
		}
		if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(probeSrc), 0o600); err != nil {
			directProbeErr = err
			return
		}
		binName := "probe"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		outBin := filepath.Join(srcDir, binName)
		cmd := exec.Command("go", "build", "-trimpath=false", "-o", outBin, ".")
		cmd.Dir = srcDir
		cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOMAXPROCS=2")
		if out, err := cmd.CombinedOutput(); err != nil {
			directProbeErr = errors.New(string(out) + ": " + err.Error())
			return
		}
		raw, err := os.ReadFile(outBin)
		if err != nil {
			directProbeErr = err
			return
		}
		directProbeBytes = raw
	})
	if directProbeErr != nil {
		t.Fatalf("编译 DirectLauncher 探针失败：%v", directProbeErr)
	}
	return directProbeBytes
}

func stageProbeCopy(t *testing.T, probeBytes []byte) string {
	t.Helper()
	stagedDir := filepath.Join(t.TempDir(), "staging")
	if err := os.MkdirAll(stagedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "plugin"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	stagedPath := filepath.Join(stagedDir, name)
	if err := os.WriteFile(stagedPath, probeBytes, 0o500); err != nil {
		t.Fatal(err)
	}
	return stagedPath
}

func waitUntilDirect(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	if cond() {
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatalf("等待超时：%s", desc)
		case <-ticker.C:
			if cond() {
				return
			}
		}
	}
}

func isDirectProcAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		// Windows 无零号信号探测，仅用 OpenProcess 语义，测后立即释放句柄。
		_ = proc.Release()
		return true
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || os.IsPermission(err)
}

func assertPluginCodeDirect(t *testing.T, err error, want pluginapi.Code) {
	t.Helper()
	var pe *pluginapi.Error
	if err == nil || !errors.As(err, &pe) || pe.Code != want {
		t.Fatalf("期望 *pluginapi.Error(%q)，实际 got=%T %v", want, err, err)
	}
}

func TestDirectLauncherAvailableAndValidation(t *testing.T) {
	l := NewDirectLauncher()
	if !l.Available() {
		t.Fatal("NewDirectLauncher().Available() 应为 true")
	}
	var nilLauncher *DirectLauncher
	if nilLauncher.Available() {
		t.Fatal("nil *DirectLauncher 必须报告 Available()==false")
	}
	_, nilErr := nilLauncher.Launch(context.Background(), pluginhost.VerifiedImage{}, pluginhost.LaunchPolicy{})
	assertPluginCodeDirect(t, nilErr, pluginapi.CodeIsolationUnavailable)

	tempDir := t.TempDir()
	stagedFile := filepath.Join(t.TempDir(), "plugin")
	if err := os.WriteFile(stagedFile, []byte("stub"), 0o500); err != nil {
		t.Fatal(err)
	}

	// 空路径、相对路径、目录与不存在的 StagedPath 一律拒绝（CodeUntrusted）。
	for _, badStaged := range []string{"", "relative/plugin", tempDir, filepath.Join(t.TempDir(), "missing")} {
		ch, err := l.Launch(context.Background(), pluginhost.VerifiedImage{
			PluginID:   "com.plumeai.test",
			StagedPath: badStaged,
		}, pluginhost.LaunchPolicy{TempDir: tempDir})
		if ch != nil {
			t.Fatalf("非法 StagedPath=%q 不得返回 Child", badStaged)
		}
		assertPluginCodeDirect(t, err, pluginapi.CodeUntrusted)
	}

	// 符号链接 StagedPath 与符号链接 TempDir 必须被拦截。
	if runtime.GOOS != "windows" {
		symBin := filepath.Join(t.TempDir(), "sym-plugin")
		if err := os.Symlink(stagedFile, symBin); err != nil {
			t.Fatal(err)
		}
		_, err := l.Launch(context.Background(), pluginhost.VerifiedImage{
			PluginID:   "com.plumeai.test",
			StagedPath: symBin,
		}, pluginhost.LaunchPolicy{TempDir: tempDir})
		assertPluginCodeDirect(t, err, pluginapi.CodeUntrusted)

		symTemp := filepath.Join(t.TempDir(), "sym-temp")
		if err := os.Symlink(tempDir, symTemp); err != nil {
			t.Fatal(err)
		}
		_, err = l.Launch(context.Background(), pluginhost.VerifiedImage{
			PluginID:   "com.plumeai.test",
			StagedPath: stagedFile,
		}, pluginhost.LaunchPolicy{TempDir: symTemp})
		assertPluginCodeDirect(t, err, pluginapi.CodeIsolationUnavailable)
	}

	// RuntimeNode 缺少或使用软链 NodeBinaryPath 必须拒绝；未知 Runtime 必须拒绝。
	_, nodeMissingErr := l.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.node",
		Runtime:    pluginapi.RuntimeNode,
		StagedPath: stagedFile,
	}, pluginhost.LaunchPolicy{TempDir: tempDir, Runtime: pluginapi.RuntimeNode})
	assertPluginCodeDirect(t, nodeMissingErr, pluginapi.CodeIsolationUnavailable)

	_, badRuntimeErr := l.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.unknown",
		Runtime:    pluginapi.RuntimeKind("python"),
		StagedPath: stagedFile,
	}, pluginhost.LaunchPolicy{TempDir: tempDir, Runtime: pluginapi.RuntimeKind("python")})
	assertPluginCodeDirect(t, badRuntimeErr, pluginapi.CodeIsolationUnavailable)

	// 已取消上下文直接返回 context.Canceled，绝不派生进程。
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	ch, err := l.Launch(cancelCtx, pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.cancel",
		StagedPath: stagedFile,
	}, pluginhost.LaunchPolicy{TempDir: tempDir})
	if ch != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 ctx 应返回 context.Canceled，got ch=%v err=%v", ch, err)
	}
}

func TestBuildDirectEnvSanitizesInjectionAndHardensNoProxy(t *testing.T) {
	base := []string{
		"PATH=/usr/local/bin:/usr/bin",
		"HOME=/fake/home",
		"USERPROFILE=/fake/profile",
		"HTTPS_PROXY=http://proxy.example.com:8080",
		"CUSTOM_USER_VAR=keep-me",
		"DYLD_INSERT_LIBRARIES=/evil/inject.dylib",
		"dyld_framework_path=/evil/fw",
		"LD_PRELOAD=/evil/inject.so",
		"LD_LIBRARY_PATH=/evil/lib",
		"ld_audit=/evil/audit.so",
		"NODE_OPTIONS=--require=/evil/preload.js",
		"BASH_ENV=/evil/bash_env.sh",
		"ENV=/evil/sh_env.sh",
		"IFS=:",
		"PROMPT_COMMAND=evil",
		"CDPATH=/evil",
		"ZDOTDIR=/evil",
		"PYTHONSTARTUP=/evil.py",
		"RUBYOPT=-revil",
		"PERL5OPT=-Mevil",
		"BASH_FUNC_evil%%=() { evil; }",
		"NO_PROXY=corp.example.com,127.0.0.1",
		"no_proxy=internal.example.com,LOCALHOST",
		"PLUME_PLUGIN_ID=spoofed.id",
		"PLUME_PLUGIN_DATA_DIR=/spoofed/data",
		"PLUME_TEMP_DIR=/spoofed/tmp",
		"PLUME_LOCALE=xx-BAD",
	}

	img := pluginhost.VerifiedImage{PluginID: "com.plumeai.acp", Generation: "gen-42"}
	policy := pluginhost.LaunchPolicy{PluginID: "com.plumeai.acp", Locale: "en-US"}

	for _, caseInsensitive := range []bool{false, true} {
		env := buildDirectEnv(base, img, policy, "/tmp/plume-real-tmp", "/var/plume-real-data", caseInsensitive)
		kv := make(map[string]string, len(env))
		for _, entry := range env {
			k, v, ok := strings.Cut(entry, "=")
			if !ok {
				t.Fatalf("非法环境变量项：%q", entry)
			}
			if k == "no_proxy" {
				t.Fatalf("小写 no_proxy 必须彻底删除（caseInsensitive=%v）", caseInsensitive)
			}
			kv[k] = v
		}

		// 常规用户环境必须保留。
		if kv["PATH"] != "/usr/local/bin:/usr/bin" || kv["HOME"] != "/fake/home" ||
			kv["USERPROFILE"] != "/fake/profile" || kv["CUSTOM_USER_VAR"] != "keep-me" ||
			kv["HTTPS_PROXY"] != "http://proxy.example.com:8080" {
			t.Fatalf("常规用户环境变量被误删：%v", kv)
		}

		// 注入类环境变量必须全部剥离。
		for _, forbidden := range []string{
			"DYLD_INSERT_LIBRARIES", "dyld_framework_path", "LD_PRELOAD", "LD_LIBRARY_PATH", "ld_audit",
			"NODE_OPTIONS", "BASH_ENV", "ENV", "IFS", "PROMPT_COMMAND", "CDPATH", "ZDOTDIR",
			"PYTHONSTARTUP", "RUBYOPT", "PERL5OPT", "BASH_FUNC_evil%%",
		} {
			if _, exists := kv[forbidden]; exists {
				t.Fatalf("注入类变量 %q 未被剥离（caseInsensitive=%v）", forbidden, caseInsensitive)
			}
		}

		// NO_PROXY 必须合并大小写条目并包含回环三元组。
		noProxyNorm := "," + strings.ToLower(kv["NO_PROXY"]) + ","
		for _, want := range []string{"corp.example.com", "internal.example.com", "127.0.0.1", "localhost", "::1"} {
			if !strings.Contains(noProxyNorm, ","+want+",") {
				t.Fatalf("NO_PROXY=%q 缺少必需项 %q", kv["NO_PROXY"], want)
			}
		}

		// 宿主权威变量必须覆写伪造值。
		if kv[envPlumePluginID] != "com.plumeai.acp" ||
			kv[envPlumePluginGeneration] != "gen-42" ||
			kv[envPlumeTempDir] != "/tmp/plume-real-tmp" ||
			kv[envPlumePluginDataDir] != "/var/plume-real-data" ||
			kv[pluginapi.EnvPluginLocale] != pluginapi.LocaleEn {
			t.Fatalf("Plume 权威环境变量不符：%v", kv)
		}
	}

	// 当 dataReal 为空时，不得继承父环境中的伪造 PLUME_PLUGIN_DATA_DIR。
	noDataEnv := buildDirectEnv(base, img, policy, "/tmp/plume-real-tmp", "", false)
	for _, entry := range noDataEnv {
		if strings.HasPrefix(entry, envPlumePluginDataDir+"=") {
			t.Fatalf("未配置 PluginDataDir 时不得泄漏继承值：%q", entry)
		}
	}
}

func TestDirectLauncherExecutesStagedNativeAndNodeWithSanitizedEnv(t *testing.T) {
	probeBin := buildDirectProbeBytes(t)
	stagedBin := stageProbeCopy(t, probeBin)
	tempDir := t.TempDir()
	dataDir := filepath.Join(t.TempDir(), "plugin-data")

	// 注入待剥离的危险变量与待保留的常规变量。
	t.Setenv(directProbeModeEnv, "inspect")
	t.Setenv("PLUME_DIRECT_KEEP_USER", "user-ok")
	t.Setenv("DYLD_INSERT_LIBRARIES", "/fake/evil.dylib")
	t.Setenv("LD_PRELOAD", "/fake/evil.so")
	t.Setenv("LD_LIBRARY_PATH", "/fake/evil-lib")
	t.Setenv("NODE_OPTIONS", "--require=/fake/evil.js")
	t.Setenv("BASH_ENV", "/fake/evil.sh")
	t.Setenv("ENV", "/fake/evil-env.sh")
	t.Setenv("IFS", ":")
	t.Setenv("NO_PROXY", "corp.example.com")
	t.Setenv("no_proxy", "legacy.example.com")
	t.Setenv("PLUME_PLUGIN_DATA_DIR", "/fake/spoofed")

	launcher := NewDirectLauncher()
	child, err := launcher.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.acp",
		Generation: "g-native",
		Runtime:    pluginapi.RuntimeNativeBin,
		StagedPath: stagedBin,
	}, pluginhost.LaunchPolicy{
		PluginID:      "com.plumeai.acp",
		Generation:    "g-native",
		Runtime:       pluginapi.RuntimeNativeBin,
		TempDir:       tempDir,
		PluginDataDir: dataDir,
		Locale:        "en",
	})
	if err != nil {
		t.Fatalf("DirectLauncher 启动 native-bin 失败：%v", err)
	}
	outBytes, _ := io.ReadAll(child.Stdout())
	errBytes, _ := io.ReadAll(child.Stderr())
	if waitErr := child.Wait(); waitErr != nil {
		t.Fatalf("native-bin 探针异常退出：%v stderr=%s", waitErr, string(errBytes))
	}

	var rep struct {
		Args []string `json:"args"`
		CWD  string   `json:"cwd"`
		Exe  string   `json:"exe"`
		Env  []string `json:"env"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(outBytes), &rep); err != nil {
		t.Fatalf("解析探针输出失败：%v raw=%q", err, string(outBytes))
	}
	wantStagedReal, _ := filepath.EvalSymlinks(stagedBin)
	wantTempReal, _ := filepath.EvalSymlinks(tempDir)
	wantDataReal, _ := filepath.EvalSymlinks(dataDir)
	gotExeReal, _ := filepath.EvalSymlinks(rep.Exe)
	gotCWDReal, _ := filepath.EvalSymlinks(rep.CWD)
	if gotExeReal != wantStagedReal {
		t.Fatalf("必须执行 staged 产物 %q，实际执行了 %q", wantStagedReal, gotExeReal)
	}
	if gotCWDReal != wantTempReal {
		t.Fatalf("工作目录应为私有 tempDir %q，实际 %q", wantTempReal, gotCWDReal)
	}

	kv := make(map[string]string, len(rep.Env))
	for _, entry := range rep.Env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			if k == "no_proxy" {
				t.Fatal("子进程环境中残留了小写 no_proxy")
			}
			kv[k] = v
		}
	}
	if kv["PLUME_DIRECT_KEEP_USER"] != "user-ok" || kv["PATH"] == "" {
		t.Fatalf("常规用户环境未继承：keep=%q pathLen=%d", kv["PLUME_DIRECT_KEEP_USER"], len(kv["PATH"]))
	}
	for _, stripped := range []string{"DYLD_INSERT_LIBRARIES", "LD_PRELOAD", "LD_LIBRARY_PATH", "NODE_OPTIONS", "BASH_ENV", "ENV", "IFS"} {
		if _, exists := kv[stripped]; exists {
			t.Fatalf("危险环境变量 %q 泄漏到了直跑插件子进程", stripped)
		}
	}
	noProxyNorm := "," + strings.ToLower(kv["NO_PROXY"]) + ","
	for _, want := range []string{"corp.example.com", "legacy.example.com", "127.0.0.1", "localhost", "::1"} {
		if !strings.Contains(noProxyNorm, ","+want+",") {
			t.Fatalf("子进程 NO_PROXY=%q 缺少 %q", kv["NO_PROXY"], want)
		}
	}
	if kv[envPlumePluginID] != "com.plumeai.acp" ||
		kv[envPlumePluginDataDir] != wantDataReal ||
		kv[envPlumeTempDir] != wantTempReal ||
		kv[pluginapi.EnvPluginLocale] != pluginapi.LocaleEn {
		t.Fatalf("子进程 Plume 上下文变量不符：id=%q data=%q tmp=%q locale=%q",
			kv[envPlumePluginID], kv[envPlumePluginDataDir], kv[envPlumeTempDir], kv[pluginapi.EnvPluginLocale])
	}

	// 验证 RuntimeNode 走 policy.NodeBinaryPath + image.StagedPath（使用探针二进制模拟托管 node 可执行文件）。
	stagedScript := filepath.Join(t.TempDir(), "index.mjs")
	if err := os.WriteFile(stagedScript, []byte("export default 1;\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	wantScriptReal, _ := filepath.EvalSymlinks(stagedScript)
	nodeChild, err := launcher.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.node",
		Generation: "g-node",
		Runtime:    pluginapi.RuntimeNode,
		StagedPath: stagedScript,
	}, pluginhost.LaunchPolicy{
		PluginID:       "com.plumeai.node",
		Generation:     "g-node",
		Runtime:        pluginapi.RuntimeNode,
		TempDir:        t.TempDir(),
		NodeBinaryPath: stagedBin,
		Locale:         "zh-Hans",
	})
	if err != nil {
		t.Fatalf("DirectLauncher 启动 node 模式失败：%v", err)
	}
	nodeOut, _ := io.ReadAll(nodeChild.Stdout())
	if err := nodeChild.Wait(); err != nil {
		t.Fatalf("node 模式探针退出失败：%v", err)
	}
	var nodeRep struct {
		Args []string `json:"args"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(nodeOut), &nodeRep); err != nil {
		t.Fatalf("解析 node 探针输出失败：%v raw=%q", err, string(nodeOut))
	}
	if len(nodeRep.Args) != 2 || nodeRep.Args[1] != wantScriptReal {
		t.Fatalf("RuntimeNode 应以 [nodeBinary, stagedScript] 启动，got args=%v want arg1=%q", nodeRep.Args, wantScriptReal)
	}
}

func readGrandchildPID(t *testing.T, r io.Reader) int {
	t.Helper()
	type result struct {
		pid int
		err error
	}
	ch := make(chan result, 1)
	go func() {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if raw, ok := strings.CutPrefix(line, "GRANDCHILD_PID="); ok {
				pid, err := strconv.Atoi(strings.TrimSpace(raw))
				ch <- result{pid: pid, err: err}
				return
			}
		}
		if err := sc.Err(); err != nil {
			ch <- result{err: err}
			return
		}
		ch <- result{err: io.EOF}
	}()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case res := <-ch:
		if res.err != nil || res.pid <= 0 {
			t.Fatalf("读取孙子进程 PID 失败：pid=%d err=%v", res.pid, res.err)
		}
		return res.pid
	case <-timer.C:
		t.Fatal("等待孙子进程启动输出 GRANDCHILD_PID 超时")
		return 0
	}
}

func TestDirectLauncherProcessTreeReapGrandchildOnKillAndEarlyExit(t *testing.T) {
	probeBin := buildDirectProbeBytes(t)
	stagedBin := stageProbeCopy(t, probeBin)
	launcher := NewDirectLauncher()

	// 1. 插件拉起忽略 SIGTERM 的孙子进程后，触发 Kill() 确认主进程与孙子进程全部原子退出无孤儿。
	t.Setenv(directProbeModeEnv, "spawn-grandchild")
	child, err := launcher.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.tree",
		Generation: "g-tree",
		StagedPath: stagedBin,
	}, pluginhost.LaunchPolicy{
		PluginID: "com.plumeai.tree",
		TempDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("启动进程树探针失败：%v", err)
	}
	gcPID := readGrandchildPID(t, child.Stdout())
	if runtime.GOOS != "windows" && (!isDirectProcAlive(child.PID()) || !isDirectProcAlive(gcPID)) {
		t.Fatalf("Kill 前主进程(%d)与孙子进程(%d)应均存活", child.PID(), gcPID)
	}

	if err := child.Kill(); err != nil {
		t.Fatalf("Kill 失败：%v", err)
	}
	_ = child.Wait()
	_, _ = io.Copy(io.Discard, child.Stdout())
	_ = child.Stdin().Close()
	_ = child.Stdout().Close()
	_ = child.Stderr().Close()

	if runtime.GOOS != "windows" {
		waitUntilDirect(t, 5*time.Second, "主进程与孙子进程均退出", func() bool {
			return !isDirectProcAlive(child.PID()) && !isDirectProcAlive(gcPID)
		})
	}

	// 2. 插件未清理孙子进程就先行退出时，Wait() 仍须兜底清扫共享进程组/JobObject 内的孙子进程。
	t.Setenv(directProbeModeEnv, "exit-with-grandchild")
	earlyChild, err := launcher.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.early",
		Generation: "g-early",
		StagedPath: stagedBin,
	}, pluginhost.LaunchPolicy{
		PluginID: "com.plumeai.early",
		TempDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("启动先行退出探针失败：%v", err)
	}
	earlyGCPID := readGrandchildPID(t, earlyChild.Stdout())
	_ = earlyChild.Wait()
	_, _ = io.Copy(io.Discard, earlyChild.Stdout())
	_ = earlyChild.Stdin().Close()
	_ = earlyChild.Stdout().Close()
	_ = earlyChild.Stderr().Close()

	if runtime.GOOS != "windows" {
		waitUntilDirect(t, 5*time.Second, "先行退出插件的孤儿孙子进程被 Wait 清理", func() bool {
			return !isDirectProcAlive(earlyGCPID)
		})
	}
}

func TestDirectLauncherCancelDuringStartAndConcurrentClose(t *testing.T) {
	probeBin := buildDirectProbeBytes(t)
	stagedBin := stageProbeCopy(t, probeBin)
	launcher := NewDirectLauncher()

	// 1. 启动途中在 afterStart 阶段命中取消：验证立即强杀已派生的子进程并零孤儿、零管道泄漏。
	t.Setenv(directProbeModeEnv, "hold")
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.Command(stagedBin)
	cmd.Dir = t.TempDir()
	cmd.Env = os.Environ()

	var startedPID int
	closedCalled := false
	canceledChild, err := startWithPipes(cmd, func(_ int) error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}, func(pid int) error {
		startedPID = pid
		cancel()
		return ctx.Err()
	}, func() {
		closedCalled = true
	})
	if canceledChild != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("启动途中取消应返回 context.Canceled 且 child=nil，got ch=%v err=%v", canceledChild, err)
	}
	if !closedCalled || startedPID <= 0 {
		t.Fatalf("取消回滚应完成 closeFn 且记录 startedPID，got closed=%v pid=%d", closedCalled, startedPID)
	}
	if runtime.GOOS != "windows" {
		waitUntilDirect(t, 5*time.Second, "取消回滚后已启动子进程退出", func() bool {
			return !isDirectProcAlive(startedPID)
		})
	}

	// 2. 并发多次 Kill() + Wait() 压测（在 -race 下零数据竞态、零死锁、整棵进程树干净退出）。
	t.Setenv(directProbeModeEnv, "spawn-grandchild")
	child, err := launcher.Launch(context.Background(), pluginhost.VerifiedImage{
		PluginID:   "com.plumeai.race",
		Generation: "g-race",
		StagedPath: stagedBin,
	}, pluginhost.LaunchPolicy{
		PluginID: "com.plumeai.race",
		TempDir:  t.TempDir(),
	})
	if err != nil {
		t.Fatalf("启动并发关闭探针失败：%v", err)
	}
	gcPID := readGrandchildPID(t, child.Stdout())

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = child.Kill()
		}()
	}
	waitErrs := make([]error, 4)
	for i := range waitErrs {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			waitErrs[idx] = child.Wait()
		}()
	}
	wg.Wait()
	for i := 1; i < len(waitErrs); i++ {
		if (waitErrs[i] == nil) != (waitErrs[0] == nil) {
			t.Fatalf("并发 Wait 返回结果不一致：%v vs %v", waitErrs[0], waitErrs[i])
		}
	}
	_ = child.Stdin().Close()
	_ = child.Stdout().Close()
	_ = child.Stderr().Close()

	if runtime.GOOS != "windows" {
		waitUntilDirect(t, 5*time.Second, "并发关闭后主进程与孙子进程均退出", func() bool {
			return !isDirectProcAlive(child.PID()) && !isDirectProcAlive(gcPID)
		})
	}
}
