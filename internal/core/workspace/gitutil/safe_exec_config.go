// safe_exec_config.go 定义 Git 只读/远端 fetch 的静态安全参数、环境变量黑名单及基于权威配置解析的动态驱动/协议拦截。
package gitutil

import (
	"context"
	"fmt"
	"os"
	"strings"
)

var (
	// safeBaseConfigArgs 为所有受控只读、worktree 与远端 fetch 共享的静态安全基线配置，
	// 强制协议白名单（默认 protocol.allow=never，仅放行 http/https/ssh/git/file），并置空外部钩子、过滤器、LFS 与代理。
	safeBaseConfigArgs = []string{
		"-c", "core.quotepath=false",
		"-c", "gc.auto=0",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "diff.external=",
		"-c", "core.pager=cat",
		"-c", "log.showSignature=false",
		"-c", "gpg.program=",
		"-c", "gpg.ssh.program=",
		"-c", "core.askPass=",
		"-c", "credential.helper=",
		"-c", "core.gitProxy=",
		"-c", "core.alternateRefsCommand=",
		"-c", "protocol.allow=never",
		"-c", "protocol.http.allow=always",
		"-c", "protocol.https.allow=always",
		"-c", "protocol.ssh.allow=always",
		"-c", "protocol.git.allow=always",
		"-c", "protocol.file.allow=always",
		"-c", "protocol.ext.allow=never",
		"-c", "credential.interactive=false",
		"-c", "filter.lfs.clean=",
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.process=",
		"-c", "filter.lfs.required=false",
		"-c", "lfs.standalonetransferagent=",
	}

	// safeReadConfigArgs 用于本地只读与 worktree 操作：在共享基线上额外压空 core.sshCommand 禁止任何隐式 SSH 调用。
	safeReadConfigArgs = append(
		append([]string(nil), safeBaseConfigArgs...),
		"-c", "core.sshCommand=",
	)

	// safeFetchConfigArgs 用于远端 fetch：不传入空 core.sshCommand=（避免正常 SSH 仓报错 cannot run : No such file or directory），
	// 改为显式覆写为非交互系统 ssh，同时配合 rejectUnsafeFetchConfig 拦截恶意局部 core.sshCommand / ssh.variant。
	safeFetchConfigArgs = append(
		append([]string(nil), safeBaseConfigArgs...),
		"-c", "core.sshCommand=ssh -o BatchMode=yes",
		"-c", "ssh.variant=ssh",
	)

	// safeMutationConfigArgs 用于用户主动触发的本地 Git 写操作：禁用后台监视器、隐式 SSH/代理、分页器与 ext 协议，
	// 同时保留用户合法的本地 hooks 与 Git LFS（Agent 写入 .git/config 与 .git/hooks 已由写策略强拦）。
	safeMutationConfigArgs = []string{
		"-c", "core.quotepath=false",
		"-c", "gc.auto=0",
		"-c", "core.fsmonitor=false",
		"-c", "core.sshCommand=",
		"-c", "core.gitProxy=",
		"-c", "core.pager=cat",
		"-c", "protocol.ext.allow=never",
	}

	// dangerousExecEnvKeys 为高危可执行/配置注入环境变量，在所有受控 Git 远程与隔离命令中强制剥离（保留 SSH_AUTH_SOCK 等）。
	dangerousExecEnvKeys = map[string]struct{}{
		"GIT_SSH":               {},
		"GIT_SSH_COMMAND":       {},
		"GIT_ASKPASS":           {},
		"SSH_ASKPASS":           {},
		"GIT_EXTERNAL_DIFF":     {},
		"GIT_CONFIG_PARAMETERS": {},
		"GIT_CONFIG_COUNT":      {},
		"GIT_CONFIG_GLOBAL":     {},
		"GIT_CONFIG_SYSTEM":     {},
		"GIT_PROXY_COMMAND":     {},
		"GIT_EXEC_PATH":         {},
		"GIT_TEMPLATE_DIR":      {},
		"GIT_UPLOAD_PACK":       {},
		"GIT_RECEIVE_PACK":      {},
	}
)

type gitConfigEntry struct {
	scope  string
	key    string
	val    string
	hasVal bool
}

// dynamicDriverDisableArgs 使用 Git 自身权威配置解析器（--show-scope --includes --null --list）读取有效配置，
// 原生覆盖引号转义、点分节小写化、同行键值、行尾注释、续航、include/includeIf、任意深度与 worktree commondir，
// 并将所有自定义 filter/diff/remote/lfs.customtransfer/merge 驱动与非白名单 protocol.<scheme>.allow 动态压空或 fail-closed 拦截。
func dynamicDriverDisableArgs(ctx context.Context, dir string) ([]string, error) {
	raw, err := listEffectiveNullConfig(ctx, dir)
	if err != nil {
		return nil, err
	}
	return parseDriverDisableArgsFromNullConfig(raw)
}

// dynamicDriverDisableArgsForFetch 在常规动态驱动压空之外，对无法仅靠末尾 -c 覆写或高危的远端执行键
// （core.gitProxy、局部 core.sshCommand/ssh.variant、remote.<name>.uploadpack/vcs、非白名单 protocol.<scheme>.allow）
// 执行 fail-closed 校验，杜绝 0-click fetch RCE。
func dynamicDriverDisableArgsForFetch(ctx context.Context, dir string) ([]string, error) {
	raw, err := listEffectiveNullConfig(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err := rejectUnsafeFetchConfig(raw); err != nil {
		return nil, err
	}
	return parseDriverDisableArgsFromNullConfig(raw)
}

func listEffectiveNullConfig(ctx context.Context, dir string) (string, error) {
	prefix := append([]string{"--no-pager"}, safeReadConfigArgs...)
	return runGitExec(ctx, dir, maxGitConfigListBytes, true, prefix, "config", "--show-scope", "--includes", "--null", "--list")
}

func isGitConfigScope(tok string) bool {
	switch tok {
	case "system", "global", "local", "worktree", "command", "submodule", "unknown":
		return true
	default:
		return false
	}
}

func parseScopedNullConfig(raw string) []gitConfigEntry {
	parts := strings.Split(raw, "\x00")
	entries := make([]gitConfigEntry, 0, len(parts)/2+1)
	for i := 0; i < len(parts); {
		if parts[i] == "" {
			i++
			continue
		}
		var scope, item string
		if isGitConfigScope(parts[i]) && i+1 < len(parts) {
			scope = parts[i]
			item = parts[i+1]
			i += 2
		} else {
			item = parts[i]
			i++
		}
		if item == "" {
			continue
		}
		key, val, hasVal := strings.Cut(item, "\n")
		entries = append(entries, gitConfigEntry{
			scope:  scope,
			key:    key,
			val:    val,
			hasVal: hasVal,
		})
	}
	return entries
}

func isAllowedGitProtocol(scheme string) bool {
	switch scheme {
	case "http", "https", "ssh", "git", "file":
		return true
	default:
		return false
	}
}

func isLocalConfigScope(scope string) bool {
	return scope == "" || scope == "local" || scope == "worktree"
}

// rejectUnsafeFetchConfig 拦截 fetch 期间高危与 first-wins 执行配置（core.gitProxy、局部 core.sshCommand/ssh.variant、
// remote.*.uploadpack/vcs 及任意非白名单 protocol.<scheme>.allow）。
func rejectUnsafeFetchConfig(raw string) error {
	for _, ent := range parseScopedNullConfig(raw) {
		if ent.scope == "command" {
			continue
		}
		key := ent.key
		trimmedVal := strings.TrimSpace(ent.val)
		lowerKey := strings.ToLower(key)

		if lowerKey == "core.gitproxy" && trimmedVal != "" && !strings.EqualFold(trimmedVal, "none") {
			return fmt.Errorf("unsafe git config core.gitProxy blocked during fetch")
		}
		if isLocalConfigScope(ent.scope) {
			if lowerKey == "core.sshcommand" && trimmedVal != "" {
				return fmt.Errorf("unsafe local git config core.sshCommand blocked during fetch")
			}
			if lowerKey == "ssh.variant" && trimmedVal != "" {
				return fmt.Errorf("unsafe local git config ssh.variant blocked during fetch")
			}
		}

		firstDot := strings.IndexByte(key, '.')
		lastDot := strings.LastIndexByte(key, '.')
		if firstDot <= 0 || lastDot <= firstDot || lastDot+1 >= len(key) {
			continue
		}
		section := strings.ToLower(key[:firstDot])
		subsec := key[firstDot+1 : lastDot]
		varName := strings.ToLower(key[lastDot+1:])

		switch section {
		case "remote":
			if trimmedVal == "" {
				continue
			}
			if varName == "uploadpack" && trimmedVal != "git-upload-pack" {
				return fmt.Errorf("unsafe git config %s blocked during fetch", key)
			}
			if varName == "vcs" {
				return fmt.Errorf("unsafe git config %s blocked during fetch", key)
			}
		case "protocol":
			if varName != "allow" || isAllowedGitProtocol(subsec) {
				continue
			}
			if strings.ContainsRune(subsec, '=') {
				return fmt.Errorf("unsafe git protocol subsection name %q blocked during fetch", subsec)
			}
			if !ent.hasVal || (trimmedVal != "" && !strings.EqualFold(trimmedVal, "never")) {
				return fmt.Errorf("unsafe git protocol config %s=%q blocked during fetch", key, trimmedVal)
			}
		}
	}
	return nil
}

// parseDriverDisableArgsFromNullConfig 解析 `git config --show-scope --includes --null --list` 的 NUL 分隔输出并生成压空参数。
// 若需压空的 filter/diff/remote/lfs/merge/protocol 子节名包含 '='（git -c 会按首个 '=' 截断导致覆盖失效），直接 fail-closed 返回错误阻断执行。
func parseDriverDisableArgsFromNullConfig(raw string) ([]string, error) {
	seen := map[string]bool{}
	var extra []string

	for _, ent := range parseScopedNullConfig(raw) {
		if ent.scope == "command" {
			continue
		}
		key := ent.key
		firstDot := strings.IndexByte(key, '.')
		lastDot := strings.LastIndexByte(key, '.')
		if firstDot <= 0 || lastDot <= firstDot || lastDot+1 >= len(key) {
			continue
		}
		section := strings.ToLower(key[:firstDot])
		// 保留 Git 还原后的精确子节名（含大小写、引号字符、甚至空子节 ""），使 -c 精确覆盖目标键。
		subsec := key[firstDot+1 : lastDot]
		varName := strings.ToLower(key[lastDot+1:])

		switch section {
		case "filter":
			if subsec == "lfs" {
				// filter.lfs.{clean,smudge,process} 与 filter.lfs.required=false 已在 safeBaseConfigArgs 中无条件静态压空。
				continue
			}
			if varName != "clean" && varName != "smudge" && varName != "process" && varName != "required" {
				continue
			}
			if strings.ContainsRune(subsec, '=') {
				return nil, fmt.Errorf("unsafe git filter subsection name %q", subsec)
			}
			dedup := "filter\x00" + subsec
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			extra = append(extra,
				"-c", "filter."+subsec+".clean=",
				"-c", "filter."+subsec+".smudge=",
				"-c", "filter."+subsec+".process=",
				"-c", "filter."+subsec+".required=false",
			)
		case "diff":
			if varName != "textconv" && varName != "command" {
				continue
			}
			if strings.ContainsRune(subsec, '=') {
				return nil, fmt.Errorf("unsafe git diff subsection name %q", subsec)
			}
			dedup := "diff\x00" + subsec
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			extra = append(extra,
				"-c", "diff."+subsec+".textconv=",
				"-c", "diff."+subsec+".command=",
			)
		case "remote":
			if varName != "uploadpack" && varName != "receivepack" && varName != "vcs" {
				continue
			}
			if strings.ContainsRune(subsec, '=') {
				return nil, fmt.Errorf("unsafe git remote subsection name %q", subsec)
			}
			dedup := "remote\x00" + subsec
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			extra = append(extra,
				"-c", "remote."+subsec+".uploadpack=",
				"-c", "remote."+subsec+".receivepack=",
				"-c", "remote."+subsec+".vcs=",
			)
		case "lfs":
			if !strings.HasPrefix(strings.ToLower(subsec), "customtransfer.") {
				continue
			}
			if varName != "path" && varName != "args" {
				continue
			}
			if strings.ContainsRune(subsec, '=') {
				return nil, fmt.Errorf("unsafe git lfs subsection name %q", subsec)
			}
			dedup := "lfs\x00" + subsec
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			extra = append(extra,
				"-c", "lfs."+subsec+".path=",
				"-c", "lfs."+subsec+".args=",
			)
		case "merge":
			if varName != "driver" && varName != "recursive" {
				continue
			}
			if strings.ContainsRune(subsec, '=') {
				return nil, fmt.Errorf("unsafe git merge subsection name %q", subsec)
			}
			dedup := "merge\x00" + subsec
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			extra = append(extra,
				"-c", "merge."+subsec+".driver=",
				"-c", "merge."+subsec+".recursive=",
			)
		case "protocol":
			if varName != "allow" || isAllowedGitProtocol(subsec) {
				continue
			}
			if strings.ContainsRune(subsec, '=') {
				return nil, fmt.Errorf("unsafe git protocol subsection name %q", subsec)
			}
			dedup := "protocol\x00" + subsec
			if seen[dedup] {
				continue
			}
			seen[dedup] = true
			extra = append(extra,
				"-c", "protocol."+subsec+".allow=never",
			)
		}
	}
	return extra, nil
}
