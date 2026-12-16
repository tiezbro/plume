// risk_assess.go 实现命令综合风控引擎：双语法展开、密钥与 DataDir 保护、无条件拦截、高危子命令、Git/上传/下载即执行与保护目录写入审查。
package approval

import (
	"os"
	"path/filepath"
	"strings"

	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

// AssessCommand 综合评估一条 shell 命令在指定权限档下的风险（自动按 POSIX + PowerShell 双语法展开包装器）。
func AssessCommand(command string, scope workspace.Scope, perm PermissionMode) CommandRisk {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return CommandRisk{}
	}
	perm = NormalizeMode(perm)
	homeDir, _ := os.UserHomeDir()

	// 汇总 POSIX 与 PowerShell 两套语法展开结果，防止反斜杠/反引号方言绕过；嵌套超限则 fail-closed 拦截。
	expandedList, depthExceeded := collectAllExpandedCommands(cmd)
	if depthExceeded {
		return CommandRisk{Risky: true, Reason: locales.RiskPipeToShell(), MustAskHuman: true, AllowAlways: false}
	}

	// 1. 密钥、Plume 数据目录与持久化后门/凭证写入硬保护（跨所有展开层优先判定，防止被普通 Risky 提前短路掩盖）。
	for _, subCmd := range expandedList {
		if r := assessSecretsAndDataDir(subCmd, scope, perm, homeDir); r.Risky {
			return r
		}
		writeTargets, _ := commandWriteTargetsChecked(subCmd, scope.CWD)
		for _, target := range writeTargets {
			if isMustAskWriteTarget(scope, target, homeDir) {
				return CommandRisk{
					Risky:        true,
					Reason:       locales.RiskShellStartup(),
					MustAskHuman: true,
					AllowAlways:  false,
				}
			}
		}
	}

	// 2. 逐展开层与逐语句/管道阶段做结构化高危判定。
	for _, subCmd := range expandedList {
		if psDownloadExecRe.MatchString(subCmd) || psDownloadExecRe.MatchString(stripPSBackticksOutsideSingleQuotes(subCmd)) {
			return CommandRisk{Risky: true, Reason: locales.RiskPipeToShell(), AllowAlways: false}
		}
		for _, dialect := range []Dialect{DialectPOSIX, DialectPowerShell} {
			curDir := scope.CWD
			staysInside := scope.CWD != ""
			for _, piece := range SplitPieces(subCmd, dialect) {
				stages := SplitPipeline(piece, dialect)
				if r := assessPipelineDownloadExec(stages, dialect); r.Risky {
					return r
				}
				for _, stage := range stages {
					words := SplitWords(stage, dialect)
					prog, args := extractStageCommand(words)
					if prog == "" {
						continue
					}
					if isChangeDirCmd(prog) {
						nextDir, known := advanceTrackedCWD(curDir, args, homeDir)
						if !known || scope.CWD == "" || !workspace.WithinOrIs(scope.CWD, nextDir) {
							staysInside = false
						}
						if known {
							curDir = nextDir
						} else {
							curDir = ""
						}
						continue
					}
					stageScope := scope
					if curDir != "" {
						stageScope.CWD = curDir
					}
					if r := assessSimpleStage(prog, args, stage, stageScope, staysInside); r.Risky {
						return r
					}
				}
			}
		}
		// 3. 写入保护系统目录、用户主目录顶层 Shell 启动文件，或经未知 cd 目标后的 fail-closed 相对路径写入。
		writeTargets, unknownDirWrite := commandWriteTargetsChecked(subCmd, scope.CWD)
		if unknownDirWrite {
			return CommandRisk{Risky: true, Reason: locales.RiskShellStartup(), AllowAlways: false}
		}
		for _, target := range writeTargets {
			if isProtectedWriteTarget(scope, target, homeDir) {
				return CommandRisk{Risky: true, Reason: locales.RiskShellStartup(), AllowAlways: false}
			}
		}
	}
	return CommandRisk{}
}

func collectAllExpandedCommands(cmd string) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	exceeded := false
	for _, d := range []Dialect{DialectPOSIX, DialectPowerShell} {
		items, over := UnwrapCommandsChecked(cmd, d)
		if over {
			exceeded = true
		}
		for _, item := range items {
			if !seen[item] {
				seen[item] = true
				out = append(out, item)
			}
		}
	}
	return out, exceeded
}

func assessSecretsAndDataDir(cmd string, scope workspace.Scope, perm PermissionMode, homeDir string) CommandRisk {
	for _, tk := range extractPathTokensWithCWD(cmd, scope.CWD, homeDir) {
		expanded := expandShellHomePrefix(tk.Token, homeDir)
		baseDir := tk.BaseDir
		if baseDir == "" {
			baseDir = scope.CWD
		}
		abs := workspace.ExpandAndAbs(baseDir, expanded)
		if workspace.IsScratchPath(scope.ScratchDirs, abs) {
			continue
		}
		if workspace.IsSecretPath(expanded) || workspace.IsSecretPath(abs) || workspace.IsDataDirSecretPath(scope.DataDir, abs) ||
			matchesSecretGlob(expanded) {
			// 完全访问下对称放行严格位于当前工作区内的本地 .env 配置文件（排除通配符、宿主机凭据、DataDir 与软链逃逸）。
			if isFullAccessWorkspaceEnvToken(scope, perm, expanded, abs) {
				continue
			}
			// 完全访问/帮我批准下允许只读读取 .ssh 非私钥元数据（config/known_hosts/*.pub）；任何写 .ssh 仍由 isMustAskWriteTarget 强拦。
			if isAllowedSSHMetaReadToken(scope, perm, expanded, abs) {
				continue
			}
			return CommandRisk{
				Risky:        true,
				Reason:       locales.RiskTouchSecret(),
				MustAskHuman: true,
				AllowAlways:  false,
			}
		}
	}
	if CommandWritesDataDir(cmd, scope) {
		return CommandRisk{
			Risky:        true,
			Reason:       locales.RiskModifyDataDir(),
			MustAskHuman: true,
			AllowAlways:  false,
		}
	}
	if commandTouchesDataDir(cmd, scope, homeDir) {
		if isSessionMediaNonDestructiveAccess(cmd, scope, homeDir) {
			if perm == PermissionFull {
				return CommandRisk{}
			}
			mediaRoot := filepath.Join(workspace.Canonical(scope.DataDir), "session-media")
			return CommandRisk{
				Risky:        true,
				Reason:       locales.RiskModifyDataDir(),
				MustAskHuman: false,
				AllowAlways:  true,
				Subject:      "read:" + mediaRoot,
			}
		}
		if perm != PermissionFull || (!IsReadOnlyCommand(cmd) && !IsSafeDataDirCopyOut(cmd, scope)) {
			return CommandRisk{
				Risky:        true,
				Reason:       locales.RiskModifyDataDir(),
				MustAskHuman: true,
				AllowAlways:  false,
			}
		}
	}
	return CommandRisk{}
}

// isSessionMediaNonDestructiveAccess 识别仅针对 <dataDir>/session-media（会话截图/媒体缓存，零密钥与配置）
// 的非破坏性查看/拷出命令（如 ls + cp 最新截图到工作区），避免在完全访问模式下误报为「试图修改 Plume 数据目录」。
func isSessionMediaNonDestructiveAccess(command string, scope workspace.Scope, homeDir string) bool {
	if scope.DataDir == "" || CommandWritesDataDir(command, scope) || commandPlumeHomeTouchesDataDir(command, scope, homeDir) {
		return false
	}
	canonDataDir := workspace.Canonical(scope.DataDir)
	if canonDataDir == "" {
		return false
	}
	mediaRoot := filepath.Join(canonDataDir, "session-media")
	for _, dialect := range []Dialect{DialectPOSIX, DialectPowerShell} {
		for _, piece := range SplitPieces(command, dialect) {
			for _, stage := range SplitPipeline(piece, dialect) {
				prog, _ := extractStageCommand(SplitWords(stage, dialect))
				switch prog {
				case "rm", "unlink", "shred", "mv", "truncate", "rmdir", "remove-item", "del", "erase":
					return false
				}
			}
		}
	}
	matchedMedia := false
	for _, tk := range extractPathTokensWithCWD(command, scope.CWD, homeDir) {
		expanded := expandShellHomePrefix(tk.Token, homeDir)
		baseDir := tk.BaseDir
		if baseDir == "" {
			baseDir = scope.CWD
		}
		abs := workspace.ExpandAndAbs(baseDir, expanded)
		if workspace.IsScratchPath(scope.ScratchDirs, abs) {
			continue
		}
		touches := workspace.IsDataDirPath(scope.DataDir, abs) ||
			tokenTouchesProtectedDataDir(expanded, homeDir, scope.DataDir, scope.ScratchDirs) ||
			tokenTouchesProtectedDataDir(abs, homeDir, scope.DataDir, scope.ScratchDirs)
		if !touches {
			continue
		}
		if strings.Contains(filepath.ToSlash(expanded), "/..") || strings.HasPrefix(filepath.ToSlash(expanded), "../") {
			return false
		}
		checkPath := abs
		if strings.ContainsAny(checkPath, "*?[") {
			checkPath = filepath.Dir(checkPath)
		}
		canonCheck := workspace.Canonical(checkPath)
		if canonCheck == "" || !workspace.WithinOrIs(mediaRoot, canonCheck) {
			return false
		}
		matchedMedia = true
	}
	return matchedMedia
}

func isFullAccessWorkspaceEnvToken(scope workspace.Scope, perm PermissionMode, expanded, abs string) bool {
	if perm != PermissionFull || strings.ContainsAny(expanded, "*?[") {
		return false
	}
	if workspace.IsHostSecretPath(expanded) || workspace.IsHostSecretPath(abs) {
		return false
	}
	if workspace.IsDataDirPath(scope.DataDir, abs) || workspace.IsDataDirSecretPath(scope.DataDir, abs) {
		return false
	}
	if !workspace.IsWorkspaceEnvPath(scope, abs) {
		return false
	}
	_, escaped := workspace.CheckSymlinkWriteEscape(scope, expanded)
	return !escaped
}

func isAllowedSSHMetaReadToken(scope workspace.Scope, perm PermissionMode, expanded, abs string) bool {
	if perm != PermissionFull && perm != PermissionAuto {
		return false
	}
	if matchesSecretGlob(expanded) {
		return false
	}
	if strings.ContainsAny(expanded, "*?[") {
		return safeSSHMetaGlobRe.MatchString(expanded) && !strings.Contains(strings.ReplaceAll(expanded, `\`, "/"), "..")
	}
	if workspace.IsDataDirPath(scope.DataDir, abs) || workspace.IsDataDirSecretPath(scope.DataDir, abs) {
		return false
	}
	return workspace.IsSSHMetaPath(abs) && workspace.IsSSHMetaPath(expanded)
}

func commandTouchesDataDir(command string, scope workspace.Scope, homeDir string) bool {
	if scope.DataDir == "" {
		return false
	}
	if commandPlumeHomeTouchesDataDir(command, scope, homeDir) {
		return true
	}
	for _, tk := range extractPathTokensWithCWD(command, scope.CWD, homeDir) {
		expanded := expandShellHomePrefix(tk.Token, homeDir)
		baseDir := tk.BaseDir
		if baseDir == "" {
			baseDir = scope.CWD
		}
		abs := workspace.ExpandAndAbs(baseDir, expanded)
		if workspace.IsScratchPath(scope.ScratchDirs, abs) {
			continue
		}
		if workspace.IsDataDirPath(scope.DataDir, abs) ||
			tokenTouchesProtectedDataDir(expanded, homeDir, scope.DataDir, scope.ScratchDirs) ||
			tokenTouchesProtectedDataDir(abs, homeDir, scope.DataDir, scope.ScratchDirs) {
			return true
		}
	}
	return false
}

// commandPlumeHomeTouchesDataDir 精确判定命令中的 PLUME_MYGO_HOME 引用是否可能触及真实 DataDir：
// 仅当每一处出现都是明确指向远离真实 DataDir 的静态隔离路径赋值（如 PLUME_MYGO_HOME=/tmp/plume-e2e）时放行；
// 读取 $PLUME_MYGO_HOME、空值、含变量/命令替换或指向真实/默认数据目录的情况一律 fail-closed 拦截。
func commandPlumeHomeTouchesDataDir(command string, scope workspace.Scope, homeDir string) bool {
	if !strings.Contains(strings.ToUpper(command), "PLUME_MYGO_HOME") {
		return false
	}
	dialect := DialectPOSIX
	if strings.Contains(strings.ToLower(command), "$env:plume_mygo_home") {
		dialect = DialectPowerShell
	}
	seen := 0
	for _, piece := range SplitPieces(command, dialect) {
		for _, stage := range SplitPipeline(piece, dialect) {
			for _, w := range SplitWords(stage, dialect) {
				txt := strings.TrimSpace(w.Text)
				if !strings.Contains(strings.ToUpper(txt), "PLUME_MYGO_HOME") {
					continue
				}
				seen++
				val, ok := parsePlumeHomeAssignment(txt)
				if !ok || !isSafeIsolatedPlumeHomeValue(val, scope, homeDir) {
					return true
				}
			}
		}
	}
	return seen == 0
}

func parsePlumeHomeAssignment(tok string) (string, bool) {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return "", false
	}
	lhs := strings.ToUpper(strings.TrimSpace(tok[:eq]))
	if lhs != "PLUME_MYGO_HOME" && lhs != "$ENV:PLUME_MYGO_HOME" {
		return "", false
	}
	return strings.TrimSpace(tok[eq+1:]), true
}

func isSafeIsolatedPlumeHomeValue(val string, scope workspace.Scope, homeDir string) bool {
	if val == "" || strings.ContainsAny(val, "$`%*?[") {
		return false
	}
	expanded := expandShellHomePrefix(val, homeDir)
	abs := workspace.ExpandAndAbs(scope.CWD, expanded)
	if abs == "" {
		return false
	}
	if workspace.IsDataDirPath(scope.DataDir, abs) || workspace.WithinOrIs(abs, scope.DataDir) {
		return false
	}
	if homeDir != "" {
		for _, defName := range []string{".plume-mygo", ".plume"} {
			defDir := filepath.Join(homeDir, defName)
			if workspace.WithinOrIs(defDir, abs) || workspace.WithinOrIs(abs, defDir) {
				return false
			}
		}
	}
	if tokenTouchesProtectedDataDir(expanded, homeDir, scope.DataDir, scope.ScratchDirs) ||
		tokenTouchesProtectedDataDir(abs, homeDir, scope.DataDir, scope.ScratchDirs) {
		return false
	}
	if workspace.IsHostSecretPath(abs) || workspace.IsPersistenceOrCredWritePath(abs) {
		return false
	}
	return true
}

func assessPipelineDownloadExec(stages []string, dialect Dialect) CommandRisk {
	if len(stages) < 2 {
		return CommandRisk{}
	}
	hasFetcher := false
	for idx, stage := range stages {
		prog, _ := extractStageCommand(SplitWords(stage, dialect))
		if idx == 0 && fetchers[prog] {
			hasFetcher = true
			continue
		}
		if hasFetcher && (interpreters[prog] || sources[prog] || prog == "sudo" || prog == "doas") {
			return CommandRisk{Risky: true, Reason: locales.RiskPipeToShell(), AllowAlways: false}
		}
		// 任意非下载器管道把动态文本直接喂入交互式 Shell / 动态求值器（如 echo ... | bash、base64 -d | sh、... | iex）。
		if idx > 0 && (shellWrappers[prog] || sources[prog] || prog == "powershell" || prog == "pwsh" || prog == "iex" || prog == "invoke-expression") {
			return CommandRisk{Risky: true, Reason: locales.RiskPipeToShell(), AllowAlways: false}
		}
	}
	return CommandRisk{}
}

func assessSimpleStage(prog string, args []string, rawStage string, scope workspace.Scope, staysInside bool) CommandRisk {
	if neverUnattended[prog] || mkfsPrefixRe.MatchString(prog) {
		reason := locales.RiskDiskDestruct()
		if prog == "sudo" || prog == "su" || prog == "doas" || prog == "set-executionpolicy" || prog == "takeown" {
			reason = locales.RiskPrivEsc()
		}
		return CommandRisk{Risky: true, Reason: reason, AllowAlways: false}
	}
	if prog == "start-process" && hasPowerShellRunAs(args) {
		return CommandRisk{Risky: true, Reason: locales.RiskPrivEsc(), AllowAlways: false}
	}
	if prog == "curl" || prog == "wget" {
		if hasFileUploadFlag(args) {
			return CommandRisk{Risky: true, Reason: locales.RiskUploadFile(), AllowAlways: false}
		}
	}
	if prog == "git" {
		if r := assessGit(args); r.Risky {
			return r
		}
	}
	if subs, ok := riskySubcommands[prog]; ok {
		if r := assessRiskySubcommand(prog, args, subs); r.Risky {
			return r
		}
	}
	if prog == "rm" {
		return assessRM(args, scope, staysInside)
	}
	if prog == "xargs" {
		if r := assessXargs(args); r.Risky {
			return r
		}
	}
	if windowsDeleters[prog] {
		return assessWindowsDelete(prog, args, scope, staysInside)
	}
	if prog == "find" {
		return assessFind(args, scope, staysInside)
	}
	if prog == "open" {
		return assessOpen(args, scope)
	}
	// 拦 bash <<< ...、sh <(...)、bash <<EOF 与命令替换内含下载器配解释器/source。
	if shellWrappers[prog] || sources[prog] || prog == "powershell" || prog == "pwsh" {
		if strings.Contains(rawStage, "<<<") || strings.Contains(rawStage, "<<") || strings.Contains(rawStage, "<(") {
			return CommandRisk{Risky: true, Reason: locales.RiskPipeToShell(), AllowAlways: false}
		}
	}
	if (interpreters[prog] || sources[prog]) && argsContainFetcherSub(args) {
		return CommandRisk{Risky: true, Reason: locales.RiskPipeToShell(), AllowAlways: false}
	}
	return CommandRisk{}
}

func assessRiskySubcommand(prog string, args []string, subs map[string]bool) CommandRisk {
	first := ""
	second := ""
	valFlags := subcommandGlobalValueFlags[prog]
	for i := 0; i < len(args); i++ {
		raw := cleanWord(args[i])
		tok := strings.ToLower(raw)
		if prog == "git" && gitGlobalValueFlags[raw] {
			i++
			continue
		}
		if valFlags != nil && valFlags[tok] {
			i++
			continue
		}
		if prog != "schtasks" && strings.HasPrefix(tok, "-") {
			continue
		}
		if first == "" {
			first = tok
			continue
		}
		second = tok
		break
	}
	if subs[first] {
		return CommandRisk{Risky: true, Reason: locales.RiskDangerousSubcommand(prog + " " + first), AllowAlways: false}
	}
	if prog == "docker" && first == "volume" && second == "prune" {
		return CommandRisk{Risky: true, Reason: locales.RiskDangerousSubcommand("docker volume prune"), AllowAlways: false}
	}
	return CommandRisk{}
}

func hasPowerShellRunAs(args []string) bool {
	for i := 0; i < len(args); i++ {
		low := strings.ToLower(cleanWord(args[i]))
		if (low == "-verb" && i+1 < len(args) && strings.EqualFold(cleanWord(args[i+1]), "runas")) ||
			(strings.HasPrefix(low, "-verb:") && strings.EqualFold(low[len("-verb:"):], "runas")) {
			return true
		}
	}
	return false
}

func hasFileUploadFlag(args []string) bool {
	hasUploadVal := func(v string, allowLess bool) bool {
		return strings.Contains(v, "@") || (allowLess && strings.Contains(v, "=<"))
	}
	for i := 0; i < len(args); i++ {
		tok := cleanWord(args[i])
		low := strings.ToLower(tok)
		if tok == "-T" || strings.HasPrefix(tok, "-T") || shortFlagContains(tok, 'T') ||
			tok == "-K" || strings.HasPrefix(tok, "-K") || shortFlagContains(tok, 'K') ||
			low == "--config" || strings.HasPrefix(low, "--config=") ||
			low == "--upload-file" || strings.HasPrefix(low, "--upload-file=") ||
			low == "--post-file" || strings.HasPrefix(low, "--post-file=") ||
			low == "--body-file" || strings.HasPrefix(low, "--body-file=") {
			return true
		}
		if (tok == "-H" || strings.HasPrefix(tok, "-H") || shortFlagContains(tok, 'H') ||
			low == "--header" || strings.HasPrefix(low, "--header=")) &&
			(strings.Contains(tok, "@") || (i+1 < len(args) && strings.HasPrefix(strings.TrimSpace(cleanWord(args[i+1])), "@"))) {
			return true
		}
		if (strings.HasPrefix(low, "--form=") || strings.HasPrefix(low, "--form-string=")) && hasUploadVal(tok, true) {
			return true
		}
		if strings.HasPrefix(low, "--data") && strings.Contains(tok, "=") && strings.Contains(tok, "@") {
			return true
		}
		if (low == "--json" || strings.HasPrefix(low, "--json=")) &&
			(strings.Contains(tok, "@") || (i+1 < len(args) && strings.Contains(cleanWord(args[i+1]), "@"))) {
			return true
		}
		if tok == "-d" || tok == "-F" || low == "--form" || strings.HasPrefix(low, "--data") ||
			shortFlagContains(tok, 'F') || shortFlagContains(tok, 'd') {
			isForm := tok == "-F" || low == "--form" || shortFlagContains(tok, 'F')
			if hasUploadVal(tok, isForm) || (i+1 < len(args) && hasUploadVal(cleanWord(args[i+1]), isForm)) {
				return true
			}
		}
	}
	return false
}

func argsContainFetcherSub(args []string) bool {
	joined := strings.ToLower(strings.Join(args, " "))
	for f := range fetchers {
		if strings.Contains(joined, "$("+f+" ") || strings.Contains(joined, "<("+f+" ") || strings.Contains(joined, "`"+f+" ") {
			return true
		}
	}
	return false
}

func extractStageCommand(words []ShellWord) (string, []string) {
	words = skipLeadingShellSyntax(words)
	if len(words) == 0 {
		return "", nil
	}
	prog := normalizeProgName(words[0].Text)
	argWords := words[1:]
	args := make([]string, 0, len(argWords))
	for _, w := range argWords {
		args = append(args, w.Text)
	}
	return prog, args
}

func isChangeDirCmd(prog string) bool {
	switch prog {
	case "cd", "pushd", "chdir", "set-location", "sl", "push-location":
		return true
	default:
		return false
	}
}
