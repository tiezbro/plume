// command_writes.go 解析命令行写目标、DataDir 改写检测与安全 cp 只读备份白名单。
package approval

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"plume/internal/core/workspace"
)

var (
	writesEveryArgPrograms = map[string]bool{
		"rm": true, "rmdir": true, "unlink": true, "touch": true, "mkdir": true,
		"chmod": true, "chown": true, "chflags": true, "xattr": true, "truncate": true,
		"tee": true, "mv": true,
		"set-content": true, "add-content": true, "out-file": true, "new-item": true,
		"remove-item": true, "rename-item": true, "move-item": true, "clear-content": true,
		"del": true, "erase": true, "move": true, "ren": true,
	}
	writesLastArgPrograms = map[string]bool{
		"cp": true, "install": true, "rsync": true, "ln": true,
		"copy-item": true, "copy": true, "xcopy": true, "robocopy": true,
	}
	editsInPlacePrograms = map[string]bool{
		"sed": true, "gsed": true, "perl": true,
	}
	writePrefixWrappers = map[string]bool{
		"sudo": true, "env": true, "nohup": true, "time": true,
		"nice": true, "command": true, "exec": true, "doas": true,
	}
	redirectPrefixRe = regexp.MustCompile(`^\d*(?:>>|>\||>&|>|&>>|&>)`)
	inlineRedirectRe = regexp.MustCompile(`(?:\d*(?:>>|>\||>&|>)|&>>|&>)([^>&\s]+)`)
	inPlaceFlagRe    = regexp.MustCompile(`^-[a-zA-Z]*i`)
	writeWrapperVal  = map[string]bool{"-n": true, "-u": true, "-c": true, "-s": true}
)

// ExpandShellHomePrefix 展开 $HOME、${HOME}、$env:USERPROFILE 与 %USERPROFILE% 前缀，保留原始 ".." 段供 workspace.ExpandAndAbs 先解软链。
func ExpandShellHomePrefix(tok, homeDir string) string {
	if homeDir == "" {
		return tok
	}
	joinRaw := func(base, rest string) string {
		trimmed := strings.TrimRight(base, `/\`)
		cleanRest := strings.TrimLeft(rest, `/\`)
		if cleanRest == "" {
			return base
		}
		if filepath.Separator == '/' {
			cleanRest = strings.ReplaceAll(cleanRest, `\`, "/")
		}
		return trimmed + string(filepath.Separator) + cleanRest
	}
	switch {
	case strings.HasPrefix(tok, "$HOME/"), strings.HasPrefix(tok, `$HOME\`):
		return joinRaw(homeDir, tok[len("$HOME/"):])
	case strings.HasPrefix(tok, "${HOME}/"), strings.HasPrefix(tok, `${HOME}\`):
		return joinRaw(homeDir, tok[len("${HOME}/"):])
	case tok == "$HOME" || tok == "${HOME}":
		return homeDir
	}
	low := strings.ToLower(tok)
	for _, pfx := range []string{"$env:userprofile", "%userprofile%"} {
		if low == pfx {
			return homeDir
		}
		if strings.HasPrefix(low, pfx+"/") || strings.HasPrefix(low, pfx+`\`) {
			return joinRaw(homeDir, tok[len(pfx)+1:])
		}
	}
	return tok
}

func expandShellHomePrefix(tok, homeDir string) string {
	return ExpandShellHomePrefix(tok, homeDir)
}

var winUserProfileEnvRe = regexp.MustCompile(`(?i)(?:\$env:userprofile|%userprofile%)[/\\]`)

func replaceHomeEnvInToken(tok, homeSlash string) string {
	if !strings.Contains(strings.ToLower(tok), "userprofile") {
		return tok
	}
	return winUserProfileEnvRe.ReplaceAllString(tok, homeSlash+"/")
}

func matchesDataDirAlias(tok, dataDir string) bool {
	normData := strings.ToLower(strings.TrimRight(filepath.ToSlash(workspace.Canonical(dataDir)), "/"))
	normTok := strings.ToLower(filepath.ToSlash(tok))
	return normData != "" && strings.Contains(normTok, normData)
}

func isPathSegmentBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '"', '\'', '`', ',', ';', ')', ']', '}', '|', '&', '<', '>':
		return true
	}
	return false
}

// tokenTouchesProtectedDataDir 逐段扫描词元中所有命中 Plume 数据目录的路径片段（支持粘连引号/括号如 Path("...") 与 ~/、$HOME/ 展开）：
// 仅当全部命中片段均严格落在当前会话允许的 ScratchDirs 且无 .. 越界时才豁免；任意非 scratch DataDir 引用均返回 true 强拦。
func tokenTouchesProtectedDataDir(tok, homeDir, dataDir string, scratchDirs []string) bool {
	canonData := strings.TrimRight(filepath.ToSlash(workspace.Canonical(dataDir)), "/")
	normData := strings.ToLower(canonData)
	if normData == "" || strings.TrimSpace(tok) == "" {
		return false
	}
	expanded := tok
	if homeDir != "" {
		homeSlash := strings.TrimRight(filepath.ToSlash(homeDir), "/")
		expanded = strings.ReplaceAll(expanded, "${HOME}/", homeSlash+"/")
		expanded = strings.ReplaceAll(expanded, "$HOME/", homeSlash+"/")
		expanded = strings.ReplaceAll(expanded, "~/", homeSlash+"/")
		expanded = strings.ReplaceAll(expanded, `~\`, homeSlash+"/")
		expanded = replaceHomeEnvInToken(expanded, homeSlash)
	}
	slashTok := filepath.ToSlash(expanded)
	lowTok := strings.ToLower(slashTok)
	for offset := 0; offset < len(lowTok); {
		rel := strings.Index(lowTok[offset:], normData)
		if rel < 0 {
			return false
		}
		idx := offset + rel
		afterData := idx + len(normData)
		if afterData < len(lowTok) && lowTok[afterData] != '/' && !isPathSegmentBoundary(lowTok[afterData]) {
			offset = afterData
			continue
		}
		end := afterData
		for end < len(slashTok) && !isPathSegmentBoundary(slashTok[end]) {
			end++
		}
		seg := filepath.FromSlash(slashTok[idx:end])
		if !workspace.IsScratchPath(scratchDirs, seg) {
			return true
		}
		offset = end
	}
	return false
}

// CommandWriteTargets 提取 shell 命令中明确声明的写目标绝对路径（逐段追踪 cd、递归展开包装器，支持 POSIX 与 PowerShell）。
func CommandWriteTargets(command, cwd string) []string {
	targets, _ := commandWriteTargetsChecked(command, cwd)
	return targets
}

// commandWriteTargetsChecked 逐段追踪 cd 提取写目标；若经历未知目录（如 cd $VAR / cd - / popd）后发生相对路径写入则 fail-closed 标记。
func commandWriteTargetsChecked(command, cwd string) ([]string, bool) {
	homeDir, _ := os.UserHomeDir()
	seen := map[string]bool{}
	var out []string
	unknownDirWrite := false

	for _, dialect := range []Dialect{DialectPOSIX, DialectPowerShell} {
		for _, expandedCmd := range UnwrapCommands(command, dialect) {
			curDir := cwd
			unknownDir := false
			for _, piece := range SplitPieces(expandedCmd, dialect) {
				for _, stage := range SplitPipeline(piece, dialect) {
					words := SplitWords(stage, dialect)
					prog, args := extractStageCommand(words)
					if isChangeDirCmd(prog) || prog == "popd" {
						if prog == "popd" {
							curDir, unknownDir = "", true
						} else if nextDir, known := advanceTrackedCWD(curDir, args, homeDir); known {
							curDir, unknownDir = nextDir, false
						} else {
							curDir, unknownDir = "", true
						}
						continue
					}
					addTarget := func(raw string) {
						tok := cleanWord(raw)
						if tok == "" || tok == "/dev/null" || len(tok) > 400 {
							return
						}
						expanded := expandShellHomePrefix(tok, homeDir)
						if idx := strings.IndexAny(expanded, "*?["); idx >= 0 {
							expanded = filepath.Dir(expanded[:idx])
						}
						if unknownDir && !filepath.IsAbs(expanded) && !strings.HasPrefix(expanded, "~") {
							unknownDirWrite = true
							return
						}
						abs := workspace.ExpandAndAbs(curDir, expanded)
						if abs != "" && !seen[abs] {
							seen[abs] = true
							out = append(out, abs)
						}
					}
					collectStageWriteTargets(stage, dialect, addTarget)
				}
			}
		}
	}
	return out, unknownDirWrite
}

func collectStageWriteTargets(stage string, dialect Dialect, addTarget func(string)) {
	words := SplitWords(stage, dialect)
	if len(words) == 0 {
		return
	}
	var cmdWords []string
	for i := 0; i < len(words); i++ {
		sw := words[i]
		w := sw.Text
		if !sw.Quoted {
			w = strings.TrimLeft(w, "({")
			if loc := redirectPrefixRe.FindStringIndex(w); loc != nil {
				op := w[:loc[1]]
				rest := w[loc[1]:]
				isFDJoin := strings.HasSuffix(op, ">&")
				if rest != "" {
					if !isFDJoin || !isFDTarget(rest) {
						addTarget(rest)
					}
				} else if i+1 < len(words) {
					i++
					nextTok := words[i].Text
					if !isFDJoin || !isFDTarget(nextTok) {
						addTarget(nextTok)
					}
				}
				continue
			}
			if idx := strings.IndexByte(w, '>'); idx > 0 {
				if m := inlineRedirectRe.FindStringSubmatch(w[idx:]); len(m) == 2 && !strings.HasPrefix(m[1], "&") {
					addTarget(m[1])
					w = w[:idx]
				}
			}
			if strings.HasPrefix(w, "<") {
				continue
			}
		}
		if w != "" {
			cmdWords = append(cmdWords, w)
		}
	}

	start := 0
	for start < len(cmdWords) {
		w := strings.ToLower(cleanWord(cmdWords[start]))
		if envAssignRe.MatchString(cmdWords[start]) {
			start++
			continue
		}
		if writePrefixWrappers[w] {
			start++
			for start < len(cmdWords) {
				opt := cleanWord(cmdWords[start])
				if !strings.HasPrefix(opt, "-") {
					break
				}
				start++
				if writeWrapperVal[opt] && start < len(cmdWords) {
					start++
				}
			}
			continue
		}
		break
	}
	if start >= len(cmdWords) {
		return
	}
	prog := normalizeProgName(cmdWords[start])
	args := cmdWords[start+1:]

	var operands []string
	hasInPlace := false
	parseTargetDir := writesLastArgPrograms[prog] || prog == "mv"
	for i := 0; i < len(args); i++ {
		clean := cleanWord(args[i])
		if clean == "--" {
			for _, rest := range args[i+1:] {
				operands = append(operands, cleanWord(rest))
			}
			break
		}
		if strings.HasPrefix(clean, "-") {
			if inPlaceFlagRe.MatchString(clean) {
				hasInPlace = true
			}
			if parseTargetDir {
				if td, consumedNext := extractTargetDirOption(clean, args, i); td != "" {
					addTarget(td)
					if consumedNext {
						i++
					}
				}
			}
			continue
		}
		operands = append(operands, clean)
	}

	switch {
	case writesEveryArgPrograms[prog]:
		for _, op := range operands {
			addTarget(op)
		}
	case writesLastArgPrograms[prog]:
		if len(operands) > 0 {
			addTarget(operands[len(operands)-1])
		}
	case editsInPlacePrograms[prog] && hasInPlace:
		for _, op := range operands {
			addTarget(op)
		}
	case prog == "dd":
		for _, a := range args {
			clean := cleanWord(a)
			if strings.HasPrefix(strings.ToLower(clean), "of=") {
				addTarget(clean[3:])
			}
		}
	case prog == "curl":
		for i := 0; i < len(args); i++ {
			c := cleanWord(args[i])
			switch {
			case (c == "-o" || c == "--output") && i+1 < len(args):
				addTarget(args[i+1])
				i++
			case strings.HasPrefix(c, "--output="):
				addTarget(c[len("--output="):])
			case strings.HasPrefix(c, "-o") && len(c) > 2:
				addTarget(c[2:])
			}
		}
	case prog == "wget":
		for i := 0; i < len(args); i++ {
			c := cleanWord(args[i])
			switch {
			case (c == "-O" || c == "--output-document") && i+1 < len(args):
				addTarget(args[i+1])
				i++
			case strings.HasPrefix(c, "--output-document="):
				addTarget(c[len("--output-document="):])
			case strings.HasPrefix(c, "-O") && len(c) > 2:
				addTarget(c[2:])
			}
		}
	}
}

// CommandWritesDataDir 判断命令行是否明确向 Plume 数据目录执行写/改/删操作（豁免同脉 ScratchDirs）。
func CommandWritesDataDir(command string, scope workspace.Scope) bool {
	if scope.DataDir == "" {
		return false
	}
	homeDir, _ := os.UserHomeDir()
	for _, abs := range CommandWriteTargets(command, scope.CWD) {
		if workspace.IsScratchPath(scope.ScratchDirs, abs) {
			continue
		}
		if workspace.IsDataDirPath(scope.DataDir, abs) || tokenTouchesProtectedDataDir(abs, homeDir, scope.DataDir, scope.ScratchDirs) {
			return true
		}
	}
	return false
}

func extractTargetDirOption(opt string, args []string, idx int) (string, bool) {
	lower := strings.ToLower(opt)
	if lower == "--target-directory" {
		if idx+1 < len(args) {
			return cleanWord(args[idx+1]), true
		}
		return "", false
	}
	if strings.HasPrefix(lower, "--target-directory=") {
		return opt[len("--target-directory="):], false
	}
	if !strings.HasPrefix(opt, "--") && strings.HasPrefix(opt, "-") && len(opt) >= 2 {
		if pos := strings.IndexByte(opt[1:], 't'); pos >= 0 {
			rest := opt[pos+2:]
			if rest != "" {
				return rest, false
			}
			if idx+1 < len(args) {
				return cleanWord(args[idx+1]), true
			}
		}
	}
	return "", false
}

func isFDTarget(s string) bool {
	if s == "-" {
		return true
	}
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
