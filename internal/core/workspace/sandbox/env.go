// env.go 实现非 Windows 登录 Shell 完整环境采集、环境变量消毒、常见工具目录补全与安静环境变量注入。
package sandbox

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	envProbeMarker  = "__PLUME_ENV__"
	envProbeTimeout = 5 * time.Second
)

var (
	// dropEnvKeys 剔除会话瞬态、提示符、终端尺寸与宿主运行时泄漏的环境变量。
	dropEnvKeys = map[string]bool{
		"PWD": true, "OLDPWD": true, "SHLVL": true, "_": true,
		"PS1": true, "PS2": true, "PS3": true, "PS4": true,
		"PROMPT": true, "RPROMPT": true, "COLUMNS": true, "LINES": true,
		"TERM": true, "COLORTERM": true, "WINDOWID": true, "STY": true,
		"SHELL_SESSION_ID": true, "ZSH_EXECUTION_STRING": true,
		"ELECTRON_RUN_AS_NODE": true, "ELECTRON_NO_ATTACH_CONSOLE": true,
		"DISABLE_AUTO_UPDATE": true, "ZSH_TMUX_AUTOSTARTED": true, "ZSH_TMUX_AUTOSTART": true,
	}

	dropEnvPrefixes = []string{
		"TERM_", "ITERM_", "TMUX", "KITTY_", "WEZTERM_", "ALACRITTY_", "VTE_", "GHOSTTY_",
	}

	// quietEnv 固定覆写 9 项安静变量，确保子进程禁用分页器、ANSI 彩色与交互提示。
	quietEnv = map[string]string{
		"TERM":                "dumb",
		"NO_COLOR":            "1",
		"GIT_PAGER":           "cat",
		"PAGER":               "cat",
		"GIT_EDITOR":          "true",
		"GIT_TERMINAL_PROMPT": "0",
		"AWS_PAGER":           "",
		"DEBIAN_FRONTEND":     "noninteractive",
		"PYTHONIOENCODING":    "utf-8",
	}

	loginEnvMu     sync.Mutex
	loginEnvDone   bool
	loginEnvWaitCh chan struct{}
	loginEnvCached map[string]string
)

// startOrGetLoginEnvWait 返回已缓存的登录 Shell 环境；若尚未采集完成则启动唯一单飞后台探测并返回等待通道。
func startOrGetLoginEnvWait(always bool) (map[string]string, bool, <-chan struct{}) {
	if runtime.GOOS == "windows" {
		return nil, true, nil
	}
	if !always && !shouldProbeLoginEnv(os.Environ()) {
		return nil, true, nil
	}
	loginEnvMu.Lock()
	if loginEnvDone {
		cached := loginEnvCached
		loginEnvMu.Unlock()
		return cached, true, nil
	}
	if wait := loginEnvWaitCh; wait != nil {
		loginEnvMu.Unlock()
		return nil, false, wait
	}
	wait := make(chan struct{})
	loginEnvWaitCh = wait
	loginEnvMu.Unlock()

	// 单飞探测内部受 envProbeTimeout(5s) 有界限制；异步执行让短预算调用方可在超时后安全回退且不重复拉起。
	go func() {
		captured := probeLoginShellEnv()
		loginEnvMu.Lock()
		loginEnvCached = captured
		loginEnvDone = true
		loginEnvWaitCh = nil
		close(wait)
		loginEnvMu.Unlock()
	}()
	return nil, false, wait
}

// PrimeLoginEnv 在非 Windows 环境下采集用户登录 Shell 的完整环境变量并缓存（单飞防并发重复拉起）。
func PrimeLoginEnv(always bool) {
	_, done, wait := startOrGetLoginEnvWait(always)
	if !done && wait != nil {
		<-wait
	}
}

// CommandEnv 生成供命令沙箱使用的干净环境变量切片：
// 合并当前环境与登录 Shell 环境，剔除终端瞬态键，补齐常用工具 PATH 与 PLUME_RIPGREP，并注入 9 项安静变量。
// Windows 下按键名大小写不敏感去重合并，避免 Temp/TEMP 或 Path/PATH 重复键导致私有临时目录失效。
func CommandEnv(extra map[string]string) []string {
	return CommandEnvContext(nil, extra)
}

// CommandEnvContext 生成干净环境变量切片，并尊重 ctx 对首次登录 Shell 探测的等待上限；
// 当 ctx 提前截止时立即回退到当前环境与常用工具路径补全，避免慢速登录 Shell 探测吃光业务命令预算。
func CommandEnvContext(ctx context.Context, extra map[string]string) []string {
	caseInsensitive := runtime.GOOS == "windows"
	merged := envSliceToMapCaseAware(os.Environ(), caseInsensitive)
	if !caseInsensitive {
		cached, done, wait := startOrGetLoginEnvWait(false)
		if !done && wait != nil {
			if ctx == nil {
				<-wait
			} else {
				select {
				case <-wait:
				case <-ctx.Done():
				}
			}
			loginEnvMu.Lock()
			cached = loginEnvCached
			loginEnvMu.Unlock()
		}
		for k, v := range cached {
			if shouldDropEnvKey(k) {
				continue
			}
			if k == "PATH" {
				merged["PATH"] = mergePathEntries(v, merged["PATH"])
				continue
			}
			if _, exists := merged[k]; !exists || merged[k] == "" {
				merged[k] = v
			}
		}
		merged["PATH"] = appendLikelyPaths(merged["PATH"])
	}
	if rg := strings.TrimSpace(os.Getenv("PLUME_RIPGREP")); rg != "" && filepath.IsAbs(rg) {
		pathKey := findEnvKeyCaseAware(merged, "PATH", caseInsensitive)
		merged[pathKey] = mergePathEntries(merged[pathKey], filepath.Dir(rg))
	}
	SanitizeEnvMap(merged)
	for k, v := range quietEnv {
		setEnvKeyCaseAware(merged, k, v, caseInsensitive)
	}
	for k, v := range extra {
		setEnvKeyCaseAware(merged, k, v, caseInsensitive)
	}
	return envMapToSlice(merged)
}

// SanitizeEnvMap 原地移除 20 个瞬态/宿主键和 8 类终端前缀键。
func SanitizeEnvMap(env map[string]string) {
	for k := range env {
		if shouldDropEnvKey(k) {
			delete(env, k)
		}
	}
}

func shouldDropEnvKey(key string) bool {
	if dropEnvKeys[key] {
		return true
	}
	for _, prefix := range dropEnvPrefixes {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func shouldProbeLoginEnv(environ []string) bool {
	m := envSliceToMap(environ)
	term := strings.TrimSpace(m["TERM"])
	if (term == "" || term == "dumb") && strings.TrimSpace(m["TERM_PROGRAM"]) == "" {
		return true
	}
	pathVal := m["PATH"]
	if pathVal == "" {
		return true
	}
	systemOnly := map[string]bool{"/usr/bin": true, "/bin": true, "/usr/sbin": true, "/sbin": true}
	for _, entry := range filepath.SplitList(pathVal) {
		e := strings.TrimSpace(entry)
		if e != "" && !systemOnly[e] {
			return false
		}
	}
	return true
}

func probeLoginShellEnv() map[string]string {
	shell := detectLoginShell()
	if shell == "" {
		return nil
	}
	script := `printf '` + envProbeMarker + `'; env -0 2>/dev/null || env; printf '` + envProbeMarker + `'`
	attempts := [][]string{
		{"-l", "-i", "-c", script},
		{"-l", "-c", script},
	}
	baseEnv := envSliceToMap(os.Environ())
	baseEnv["DISABLE_AUTO_UPDATE"] = "true"
	baseEnv["ZSH_TMUX_AUTOSTARTED"] = "true"
	baseEnv["ZSH_TMUX_AUTOSTART"] = "false"
	envSlice := envMapToSlice(baseEnv)

	for _, args := range attempts {
		ctx, cancel := context.WithTimeout(context.Background(), envProbeTimeout)
		cmd := exec.CommandContext(ctx, shell, args...)
		cmd.Env = envSlice
		configureProcessGroup(cmd)
		out, err := cmd.Output()
		cancel()
		if err != nil && len(out) == 0 {
			continue
		}
		if parsed := parseProbedEnv(string(out)); len(parsed) > 0 {
			SanitizeEnvMap(parsed)
			return parsed
		}
	}
	return nil
}

func parseProbedEnv(raw string) map[string]string {
	start := strings.Index(raw, envProbeMarker)
	if start < 0 {
		return nil
	}
	rest := raw[start+len(envProbeMarker):]
	end := strings.Index(rest, envProbeMarker)
	if end < 0 {
		return nil
	}
	payload := rest[:end]
	if strings.HasPrefix(strings.TrimSpace(payload), "{") {
		var m map[string]string
		if json.Unmarshal([]byte(payload), &m) == nil {
			return m
		}
	}
	sep := "\n"
	if strings.ContainsRune(payload, 0) {
		sep = "\x00"
	}
	res := map[string]string{}
	for _, entry := range strings.Split(payload, sep) {
		if idx := strings.IndexByte(entry, '='); idx > 0 {
			res[entry[:idx]] = entry[idx+1:]
		}
	}
	return res
}

func detectLoginShell() string {
	allowed := map[string]bool{"bash": true, "zsh": true, "sh": true, "dash": true, "ksh": true, "fish": true}
	if sh := strings.TrimSpace(os.Getenv("SHELL")); sh != "" {
		base := strings.ToLower(filepath.Base(sh))
		if allowed[base] {
			if _, err := os.Stat(sh); err == nil {
				return sh
			}
		}
	}
	for _, cand := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return ""
}

func appendLikelyPaths(pathVal string) string {
	home, _ := os.UserHomeDir()
	likely := []string{"/usr/local/bin", "/opt/homebrew/bin", "/opt/local/bin"}
	if home != "" {
		likely = append(likely,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "Library", "pnpm"),
			filepath.Join(home, ".local", "share", "pnpm"),
			filepath.Join(home, ".pnpm"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".nvm", "current", "bin"),
			filepath.Join(home, ".asdf", "shims"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
		)
	}
	var existing []string
	for _, dir := range likely {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			existing = append(existing, dir)
		}
	}
	return mergePathEntries(pathVal, strings.Join(existing, string(os.PathListSeparator)))
}

func mergePathEntries(primary, fallback string) string {
	seen := map[string]bool{}
	var out []string
	addList := func(list string) {
		for _, item := range filepath.SplitList(list) {
			p := strings.TrimSpace(item)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	addList(primary)
	addList(fallback)
	return strings.Join(out, string(os.PathListSeparator))
}

func envSliceToMap(slice []string) map[string]string {
	return envSliceToMapCaseAware(slice, false)
}

func envSliceToMapCaseAware(slice []string, caseInsensitive bool) map[string]string {
	m := make(map[string]string, len(slice))
	for _, item := range slice {
		if idx := strings.IndexByte(item, '='); idx > 0 {
			setEnvKeyCaseAware(m, item[:idx], item[idx+1:], caseInsensitive)
		}
	}
	return m
}

func findEnvKeyCaseAware(m map[string]string, key string, caseInsensitive bool) string {
	if !caseInsensitive {
		return key
	}
	upper := strings.ToUpper(key)
	for existing := range m {
		if strings.ToUpper(existing) == upper {
			return existing
		}
	}
	return key
}

func setEnvKeyCaseAware(m map[string]string, key, val string, caseInsensitive bool) {
	if !caseInsensitive {
		m[key] = val
		return
	}
	upper := strings.ToUpper(key)
	for existing := range m {
		if existing != key && strings.ToUpper(existing) == upper {
			delete(m, existing)
		}
	}
	m[key] = val
}

func envMapToSlice(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}
