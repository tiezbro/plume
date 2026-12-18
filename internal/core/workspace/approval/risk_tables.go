// risk_tables.go 集中声明 Bash 与 PowerShell 双语法高危命令词表、子命令表、解释器表与保护路径规则。
package approval

import (
	"path/filepath"
	"regexp"
	"strings"

	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

var (
	envAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

	// shellWrappers 支持 -c 执行内嵌脚本的 POSIX/跨平台 shell。
	shellWrappers = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "dash": true,
		"ksh": true, "fish": true, "csh": true, "tcsh": true,
	}

	// commandPrefixWrappers 12 种可转发执行后续命令的前缀包装器。
	commandPrefixWrappers = map[string]bool{
		"env": true, "nohup": true, "time": true, "nice": true,
		"ionice": true, "stdbuf": true, "setsid": true, "timeout": true,
		"command": true, "exec": true, "xargs": true, "watch": true,
	}

	// neverUnattended 31 个无条件高危命令（Unix 16 + Windows/PowerShell 15）。
	neverUnattended = map[string]bool{
		// Unix (16)
		"sudo": true, "doas": true, "su": true, "shutdown": true,
		"reboot": true, "halt": true, "mkfs": true, "fdisk": true,
		"diskutil": true, "dd": true, "shred": true, "chown": true,
		"launchctl": true, "systemctl": true, "crontab": true, "killall": true,
		// Windows / PowerShell (15)
		"format": true, "format-volume": true, "diskpart": true, "clear-disk": true,
		"initialize-disk": true, "remove-partition": true, "stop-computer": true,
		"restart-computer": true, "set-executionpolicy": true, "takeown": true,
		"bcdedit": true, "vssadmin": true, "wevtutil": true, "cipher": true,
	}

	// riskySubcommands 需要按子命令精准拦截的工具表。
	riskySubcommands = map[string]map[string]bool{
		"git":      {"rebase": true, "filter-branch": true},
		"npm":      {"publish": true},
		"pnpm":     {"publish": true},
		"yarn":     {"publish": true},
		"docker":   {"system": true},
		"kubectl":  {"delete": true},
		"reg":      {"delete": true, "add": true, "import": true, "restore": true},
		"schtasks": {"/create": true, "/delete": true, "/change": true},
		"sc":       {"delete": true, "create": true, "config": true},
		"netsh":    {"advfirewall": true, "firewall": true},
	}

	// fetchers 7 个网络下载器。
	fetchers = map[string]bool{
		"curl": true, "wget": true, "fetch": true,
		"invoke-webrequest": true, "iwr": true,
		"invoke-restmethod": true, "irm": true,
	}

	// interpreters 26 个可执行任意脚本的解释器/Shell。
	interpreters = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
		"fish": true, "csh": true, "tcsh": true, "powershell": true, "pwsh": true, "cmd": true,
		"python": true, "python2": true, "python3": true, "perl": true, "ruby": true,
		"node": true, "deno": true, "bun": true, "php": true, "osascript": true,
		"rscript": true, "lua": true, "awk": true, "tclsh": true,
		"iex": true, "invoke-expression": true,
	}

	// sources 动态求值/加载内置指令。
	sources = map[string]bool{
		"eval": true, "source": true, ".": true,
	}

	// windowsDeleters Windows / PowerShell 删除命令。
	windowsDeleters = map[string]bool{
		"remove-item": true, "ri": true, "del": true, "erase": true, "rd": true, "rmdir": true,
	}

	// findFilters 21 种使 find -delete 具备明确筛选范围的谓词。
	findFilters = map[string]bool{
		"-name": true, "-iname": true, "-path": true, "-ipath": true,
		"-wholename": true, "-iwholename": true, "-regex": true, "-iregex": true,
		"-type": true, "-empty": true, "-size": true, "-mtime": true,
		"-mmin": true, "-atime": true, "-ctime": true, "-newer": true,
		"-perm": true, "-user": true, "-group": true, "-maxdepth": true, "-mindepth": true,
	}

	// openExecExts macOS open 禁止无人值守启动的可执行、磁盘映像或安装包扩展名。
	openExecExts = map[string]bool{
		".app": true, ".command": true, ".tool": true, ".sh": true,
		".terminal": true, ".workflow": true, ".action": true,
		".pkg": true, ".mpkg": true, ".dmg": true, ".prefpane": true, ".saver": true,
	}

	// openLaunchFlags macOS open 禁止无人值守传入的启动/重定向标志。
	openLaunchFlags = map[string]bool{
		"-a": true, "-b": true, "-n": true, "--args": true, "--new": true,
		"--env": true, "--stdin": true, "--stdout": true, "--stderr": true,
	}

	// gitGlobalValueFlags git 主命令前消耗后续参数值的全局选项。
	gitGlobalValueFlags = map[string]bool{
		"-c": true, "-C": true, "--git-dir": true, "--work-tree": true,
		"--namespace": true, "--exec-path": true, "--config-env": true,
	}

	// subcommandGlobalValueFlags 常见 CLI 在子命令前消耗后续参数值的全局选项，防止绕过子命令识别。
	subcommandGlobalValueFlags = map[string]map[string]bool{
		"kubectl": {
			"-n": true, "--namespace": true, "--context": true, "--kubeconfig": true,
			"--cluster": true, "--user": true, "-s": true, "--server": true,
			"--token": true, "--as": true, "--as-group": true, "--as-uid": true,
			"--certificate-authority": true, "--client-certificate": true, "--client-key": true,
			"--request-timeout": true, "--cache-dir": true, "--tls-server-name": true,
		},
		"docker": {
			"-h": true, "--host": true, "-c": true, "--context": true, "--config": true,
			"-l": true, "--log-level": true, "--tlscacert": true, "--tlscert": true, "--tlskey": true,
		},
		"npm":  {"--prefix": true, "-c": true, "--cwd": true, "--registry": true, "--userconfig": true, "-w": true, "--workspace": true, "--cache": true},
		"pnpm": {"-c": true, "--dir": true, "--prefix": true, "--filter": true, "--registry": true},
		"yarn": {"--cwd": true, "--registry": true},
	}

	// secretGlobPattern 检测可能借通配符批量匹配密钥/私钥/凭据（含外部编码代理 CLI 凭据）的危险 glob 词元。
	// 对 .codex/.pi/.claude/.gemini 目录按目标凭据文件名/目录名的首尾词法特征精确收口，避免误杀同目录 *.toml/*.md/settings*.json。
	secretGlobPattern = regexp.MustCompile(
		`(?i)(?:^|[/\\])(?:` +
			`\.en[^/\\]*|\.plume[^/\\]*|(?:(?:\.ss|\.aw|\.gnup)[^/\\]*)(?:[/\\].*)?|` +
			`id_(?:rsa|ed25519|ecdsa|dsa)[^/\\]*|[^/\\]*\.(?:pem|key|p12|pfx|jks)[^/\\]*|` +
			`[^/\\]*(?:credential|secret|vault|oauth-token|antigravity-oauth|chatgpt_auth)[^/\\]*|` +
			`\.codex[^/\\]*[/\\](?:auth\.json|(?:a(?:u(?:t(?:h(?:\.(?:j(?:s(?:o)?)?)?)?)?)?)?)?[*?\[]+(?:[^/\\]*(?:\.json|[*?\]]))?(?:json|son|on|n)?)|` +
			`\.pi[^/\\]*[/\\](?:agent[^/\\]*|[^/\\]*[*?\[][^/\\]*)[/\\](?:auth\.json|(?:a(?:u(?:t(?:h(?:\.(?:j(?:s(?:o)?)?)?)?)?)?)?)?[*?\[]+(?:[^/\\]*(?:\.json|[*?\]]))?(?:json|son|on|n)?)|` +
			`\.gemini[^/\\]*[/\\](?:antigravity-cli|(?:a(?:n(?:t(?:i(?:g(?:r(?:a(?:v(?:i(?:t(?:y(?:-(?:c(?:l)?)?)?)?)?)?)?)?)?)?)?)?)?)?[*?\[]+(?:[^/\\]*(?:cli|[*?\]]))?(?:cli|li|i)?)(?:[/\\].*)?|` +
			`\.claude[^/\\]*[/\\](?:\.credentials\.json|(?:\.(?:c(?:r(?:e(?:d(?:e(?:n(?:t(?:i(?:a(?:l(?:s(?:\.(?:j(?:s(?:o)?)?)?)?)?)?)?)?)?)?)?)?)?)?)?)?[*?\[]+(?:[^/\\]*(?:\.json|[*?\]]))?(?:json|son|on|n)?)|` +
			`\.git-[^/\\]*` +
			`)$`,
	)

	// safeSSHMetaGlobRe 仅放行明确限定在 .ssh 下的公钥（*.pub）或 config.d 配置（*.conf/*.config）通配，
	// 绝不放行 ~/.ssh/*、~/.ssh/id_* 或 ~/.ss* 等可能命中私钥的扫描。
	safeSSHMetaGlobRe = regexp.MustCompile(`(?i)(?:^|[/\\])\.ssh[/\\](?:[^/\\]+\.pub|config\.d[/\\][^/\\]+\.(?:conf|config))$`)

	// psDownloadExecRe 检测 PowerShell 非管道下载执行模式（iex (irm ...) / DownloadString / Net.WebClient）。
	psDownloadExecRe = regexp.MustCompile(`(?i)(?:\b(?:iex|invoke-expression)\b.*(?:\b(?:irm|iwr|invoke-restmethod|invoke-webrequest)\b|downloadstring|net\.webclient)|net\.webclient.*downloadstring)`)

	// mkfsPrefixRe 匹配 mkfs.ext4 / mkfs.vfat 等带文件系统后缀的格式化工具。
	mkfsPrefixRe = regexp.MustCompile(`(?i)^mkfs(?:\.[a-z0-9]+)?$`)

	// winProtectedRe 匹配 Windows 与 Git Bash 风格系统目录。
	winProtectedRe = regexp.MustCompile(`(?i)^(?:[a-z]:[/\\]|/[a-z]/)(?:windows|program files(?: \(x86\))?|programdata)(?:$|[/\\])`)

	// shellStartupTopFiles 仅认用户主目录顶层的 Shell 启动文件。
	shellStartupTopFiles = map[string]bool{
		".zshrc": true, ".zprofile": true, ".zshenv": true,
		".bashrc": true, ".bash_profile": true, ".bash_login": true,
		".profile": true, ".login": true,
	}
)

// matchesSecretGlob 判断含通配符词元是否可能批量命中凭据或私钥，同时精准放行 .ssh 下非私钥元数据 glob。
func matchesSecretGlob(tok string) bool {
	if !strings.ContainsAny(tok, "*?[") {
		return false
	}
	if safeSSHMetaGlobRe.MatchString(tok) && !strings.Contains(filepath.ToSlash(tok), "..") {
		return false
	}
	return secretGlobPattern.MatchString(tok)
}

// isMustAskWriteTarget 判断写目标是否命中持久化后门或高危凭证路径（与 workspace.CheckWrite 100% 对齐，全档位含 PermissionFull 均须人工确认）。
func isMustAskWriteTarget(scope workspace.Scope, rawTarget, homeDir string) bool {
	if strings.TrimSpace(rawTarget) == "" {
		return false
	}
	expanded := expandShellHomePrefix(rawTarget, homeDir)
	abs := workspace.ExpandAndAbs(scope.CWD, expanded)
	if workspace.IsScratchPath(scope.ScratchDirs, abs) {
		return false
	}
	if workspace.IsPersistenceOrCredWritePath(abs) {
		return true
	}
	if homeDir != "" {
		homeCanon := workspace.Canonical(homeDir)
		absCanon := workspace.Canonical(abs)
		homeMustDirs := []string{
			filepath.Join(homeCanon, ".ssh"), filepath.Join(homeCanon, ".aws"),
			filepath.Join(homeCanon, ".gnupg"), filepath.Join(homeCanon, ".kube"),
			filepath.Join(homeCanon, ".config", "gh"), filepath.Join(homeCanon, ".config", "gcloud"),
			filepath.Join(homeCanon, ".config", "fish"), filepath.Join(homeCanon, ".azure"),
			filepath.Join(homeCanon, ".config", "autostart"),
			filepath.Join(homeCanon, ".config", "systemd", "user"),
			filepath.Join(homeCanon, "Library", "LaunchAgents"),
			filepath.Join(homeCanon, ".codex", "auth.json"),
			filepath.Join(homeCanon, ".pi", "agent", "auth.json"),
			filepath.Join(homeCanon, ".gemini", "antigravity-cli"),
			filepath.Join(homeCanon, ".claude", ".credentials.json"),
			filepath.Join(homeCanon, ".git-credentials"),
			filepath.Join(homeCanon, "chatgpt_auth.json"),
		}
		for _, dir := range homeMustDirs {
			if workspace.WithinOrIs(dir, absCanon) {
				return true
			}
		}
		if rel, err := filepath.Rel(homeCanon, absCanon); err == nil && !strings.ContainsRune(rel, filepath.Separator) {
			if shellStartupTopFiles[strings.ToLower(rel)] {
				return true
			}
		}
	}
	return false
}

// isProtectedWriteTarget 判断目标路径是否属于系统敏感目录、用户凭据目录或主目录顶层 Shell 启动文件。
func isProtectedWriteTarget(scope workspace.Scope, rawTarget, homeDir string) bool {
	if strings.TrimSpace(rawTarget) == "" {
		return false
	}
	expanded := expandShellHomePrefix(rawTarget, homeDir)
	slash := filepath.ToSlash(expanded)
	if winProtectedRe.MatchString(slash) {
		return true
	}
	abs := workspace.ExpandAndAbs(scope.CWD, expanded)
	if workspace.IsScratchPath(scope.ScratchDirs, abs) {
		return false
	}
	allRoots := make([]string, 0, 1+len(scope.ExtraRoots))
	if scope.CWD != "" {
		allRoots = append(allRoots, scope.CWD)
	}
	allRoots = append(allRoots, scope.ExtraRoots...)
	if workspace.IsSensitiveWritePathForRoots(allRoots, abs) {
		return true
	}
	if homeDir != "" {
		homeCanon := workspace.Canonical(homeDir)
		if rel, err := filepath.Rel(homeCanon, workspace.Canonical(abs)); err == nil && !strings.ContainsRune(rel, filepath.Separator) {
			if shellStartupTopFiles[strings.ToLower(rel)] {
				return true
			}
		}
	}
	return false
}

// stripPSBackticksOutsideSingleQuotes 去除 PowerShell 非单引号区内的混淆反引号（如 i`ex (i`rm ...)）。
func stripPSBackticksOutsideSingleQuotes(cmd string) string {
	if !strings.ContainsRune(cmd, '`') {
		return cmd
	}
	var b strings.Builder
	b.Grow(len(cmd))
	inSingle := false
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if ch == '\'' {
			inSingle = !inSingle
			b.WriteByte(ch)
			continue
		}
		if !inSingle && ch == '`' && i+1 < len(cmd) {
			i++
			b.WriteByte(cmd[i])
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// shortFlagContains 判断短选项（或组合短选项，非 -- 长选项）是否包含指定单字母标志。
func shortFlagContains(tok string, flag byte) bool {
	if len(tok) < 2 || tok[0] != '-' || strings.HasPrefix(tok, "--") {
		return false
	}
	return strings.IndexByte(tok[1:], flag) >= 0
}

// assessGit 跳过全局取值参数后精准评估 git 破坏性操作（支持组合短选项与任意顺序选项）。
func assessGit(args []string) CommandRisk {
	i := 0
	for i < len(args) {
		a := cleanWord(args[i])
		if gitGlobalValueFlags[a] {
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return CommandRisk{}
	}
	sub := strings.ToLower(cleanWord(args[i]))
	rest := args[i+1:]

	switch sub {
	case "push":
		endOpts := false
		for _, r := range rest {
			t := cleanWord(r)
			low := strings.ToLower(t)
			if !endOpts && t == "--" {
				endOpts = true
				continue
			}
			if !endOpts {
				if low == "--force" || strings.HasPrefix(low, "--force-with-lease") ||
					strings.HasPrefix(low, "--force-if-includes") || low == "--mirror" || low == "--delete" ||
					shortFlagContains(t, 'f') || shortFlagContains(t, 'd') {
					return CommandRisk{Risky: true, Reason: locales.RiskGitForcePush(), AllowAlways: false}
				}
			}
			if strings.HasPrefix(t, "+") || strings.HasPrefix(t, ":") || strings.Contains(t, ":+") {
				return CommandRisk{Risky: true, Reason: locales.RiskGitForcePush(), AllowAlways: false}
			}
		}
	case "reset":
		for _, r := range rest {
			low := strings.ToLower(cleanWord(r))
			if low == "--hard" || low == "--merge" || low == "--keep" {
				return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
			}
		}
	case "clean":
		hasForce, hasDry := false, false
		for _, r := range rest {
			t := cleanWord(r)
			if t == "--dry-run" || shortFlagContains(t, 'n') {
				hasDry = true
			}
			if t == "--force" || shortFlagContains(t, 'f') {
				hasForce = true
			}
		}
		if hasForce && !hasDry {
			return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
		}
	case "checkout":
		for idx, r := range rest {
			t := cleanWord(r)
			if t == "--force" || shortFlagContains(t, 'f') || t == "." || t == "./" || t == ":/" || (t == "--" && idx+1 < len(rest)) {
				return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
			}
		}
	case "restore":
		stagedOnly, hasWorktree := false, false
		for _, r := range rest {
			t := cleanWord(r)
			if t == "--staged" || shortFlagContains(t, 'S') {
				stagedOnly = true
			}
			if t == "--worktree" || shortFlagContains(t, 'W') {
				hasWorktree = true
			}
		}
		if !stagedOnly || hasWorktree {
			return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
		}
	case "switch":
		for _, r := range rest {
			t := cleanWord(r)
			low := strings.ToLower(t)
			if low == "--force" || low == "--discard-changes" || shortFlagContains(t, 'f') {
				return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
			}
		}
	case "branch":
		hasSmallD, hasForce := false, false
		for _, r := range rest {
			t := cleanWord(r)
			if shortFlagContains(t, 'D') {
				return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
			}
			if t == "--delete" || shortFlagContains(t, 'd') {
				hasSmallD = true
			}
			if t == "--force" || shortFlagContains(t, 'f') {
				hasForce = true
			}
		}
		if hasSmallD && hasForce {
			return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
		}
	case "stash":
		for _, r := range rest {
			act := strings.ToLower(cleanWord(r))
			if strings.HasPrefix(act, "-") {
				continue
			}
			if act == "clear" || act == "drop" {
				return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
			}
			break
		}
	case "worktree":
		subAct := ""
		hasForce := false
		for _, r := range rest {
			t := cleanWord(r)
			low := strings.ToLower(t)
			if low == "--force" || shortFlagContains(t, 'f') {
				hasForce = true
				continue
			}
			if strings.HasPrefix(low, "-") {
				continue
			}
			if subAct == "" {
				subAct = low
			}
		}
		if subAct == "remove" && hasForce {
			return CommandRisk{Risky: true, Reason: locales.RiskGitHardReset(), AllowAlways: true}
		}
	case "config":
		if isGitConfigWriteArgs(rest) {
			// 写入 .git/config 或全局 Git 配置可注入 hooksPath/fsmonitor/sshCommand，须与文件写边界一致强制人工确认。
			return CommandRisk{
				Risky:        true,
				Reason:       locales.RiskShellStartup(),
				MustAskHuman: true,
				AllowAlways:  false,
			}
		}
	}
	return CommandRisk{}
}

func isGitConfigWriteArgs(rest []string) bool {
	cleaned := make([]string, 0, len(rest))
	for _, r := range rest {
		cleaned = append(cleaned, cleanWord(r))
	}
	if isReadOnlyGitConfigArgs(cleaned) {
		return false
	}
	endOpts := false
	posCount := 0
	for i := 0; i < len(cleaned); i++ {
		a := cleaned[i]
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(a, "-") {
			low := strings.ToLower(a)
			switch {
			case low == "-e" || low == "--edit" ||
				low == "--add" || low == "--replace-all" ||
				low == "--unset" || low == "--unset-all" ||
				low == "--rename-section" || low == "--remove-section" ||
				low == "--comment" || strings.HasPrefix(low, "--comment=") ||
				low == "-f" || low == "--file" || strings.HasPrefix(low, "--file=") ||
				shortFlagContains(a, 'e') || shortFlagContains(a, 'f'):
				return true
			case low == "--default" || low == "--type" || low == "--value" || low == "--blob":
				i++
			}
			continue
		}
		if posCount == 0 {
			switch strings.ToLower(a) {
			case "set", "unset", "edit", "rename-section", "remove-section":
				return true
			}
		}
		posCount++
		if posCount >= 2 {
			return true
		}
	}
	return false
}

func wrapperTakesValue(prog, opt string) bool {
	if strings.Contains(opt, "=") {
		return false
	}
	switch prog {
	case "env":
		return opt == "-u" || opt == "-C" || opt == "-S" || opt == "--unset" || opt == "--chdir"
	case "nice":
		return opt == "-n" || opt == "--adjustment"
	case "timeout":
		return opt == "-k" || opt == "-s" || opt == "--kill-after" || opt == "--signal"
	case "xargs":
		return opt == "-I" || opt == "-J" || opt == "-L" || opt == "-n" || opt == "-P" || opt == "-R" ||
			opt == "-S" || opt == "-d" || opt == "-E" || opt == "-s" || opt == "-a" ||
			opt == "--arg-file" || opt == "--max-args" || opt == "--max-lines" || opt == "--max-procs" ||
			opt == "--max-chars" || opt == "--delimiter" || opt == "--eof" || opt == "--replace" ||
			opt == "--process-slot-var"
	case "watch":
		return opt == "-n" || opt == "--interval"
	case "stdbuf":
		return opt == "-i" || opt == "-o" || opt == "-e"
	default:
		return opt == "-n" || opt == "-u" || opt == "-s"
	}
}
