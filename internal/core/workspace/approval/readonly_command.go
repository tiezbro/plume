// readonly_command.go 实现单一权威只读命令判定、复合命令检测与「以后不再问」命令合格性校验。
package approval

import "strings"

var (
	// readOnlyPrograms 严格不含 env/xargs 等任意命令转发器。
	readOnlyPrograms = map[string]bool{
		"ls": true, "ll": true, "pwd": true, "cat": true, "head": true, "tail": true,
		"wc": true, "which": true, "type": true, "whoami": true, "uname": true, "date": true,
		"echo": true, "printf": true, "rg": true, "grep": true, "egrep": true, "fgrep": true,
		"ag": true, "fd": true, "tree": true, "stat": true, "file": true, "du": true, "df": true,
		"printenv": true, "id": true, "ps": true, "diff": true, "cmp": true, "jq": true, "yq": true,
		"cut": true, "tr": true, "uniq": true, "nl": true, "column": true,
		"md5": true, "md5sum": true, "shasum": true, "sha256sum": true,
		"realpath": true, "dirname": true, "basename": true,
		"get-childitem": true, "get-content": true, "get-location": true, "select-string": true,
		"get-item": true, "test-path": true, "measure-object": true, "write-output": true,
	}
	readOnlyGitSubs = map[string]bool{
		"status": true, "log": true, "diff": true, "show": true, "branch": true,
		"remote": true, "config": true,
		"rev-parse": true, "ls-files": true, "ls-tree": true, "blame": true,
		"describe": true, "shortlog": true, "cat-file": true, "merge-base": true, "rev-list": true,
	}
	readOnlyGoSubs = map[string]bool{
		"version": true, "env": true, "list": true, "doc": true, "vet": true,
	}
	// safeStrictEnvVars 为高能力只读工具（git/go/rg/fd/sed/find/jq/yq/diff）唯一允许的前导本地化/着色环境变量。
	safeStrictEnvVars = map[string]bool{
		"LC_ALL": true, "LC_CTYPE": true, "LC_COLLATE": true, "LC_MESSAGES": true,
		"LANG": true, "TZ": true, "NO_COLOR": true, "TERM": true, "COLORTERM": true,
		"CLICOLOR": true, "CLICOLOR_FORCE": true, "FORCE_COLOR": true, "COLUMNS": true, "LINES": true,
	}
	strictEnvPrograms = map[string]bool{
		"git": true, "go": true, "rg": true, "fd": true, "sed": true, "find": true,
		"jq": true, "yq": true, "diff": true, "cmp": true, "sort": true,
	}
	// dangerousReadOnlyEnvVars 与前缀拦截动态链接、libc/malloc、Shell/解释器、工具链、终端配置与代理等高危注入变量。
	dangerousReadOnlyEnvVars = map[string]bool{
		"PATH": true, "FPATH": true, "CDPATH": true, "IFS": true, "ENV": true, "BASH_ENV": true,
		"GLOBIGNORE": true, "PROMPT_COMMAND": true, "PS4": true, "SHELL": true, "SHELLOPTS": true,
		"BASHOPTS": true, "ZDOTDIR": true, "HOME": true, "TMPDIR": true, "TEMP": true, "TMP": true,
		"PAGER": true, "MANPAGER": true, "EDITOR": true, "VISUAL": true, "BROWSER": true,
		"LESSOPEN": true, "LESSCLOSE": true, "LESSFILTER": true, "RIPGREP_CONFIG_PATH": true,
		"CC": true, "CXX": true, "GCCGO": true, "HOSTCC": true, "AR": true, "LD": true,
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
		"SSLKEYLOGFILE": true, "NODE_OPTIONS": true, "JAVA_TOOL_OPTIONS": true,
		"GCONV_PATH": true, "LOCPATH": true, "HOSTALIASES": true, "RESOLV_HOST_CONF": true,
		"RES_OPTIONS": true, "INPUTRC": true, "EXINIT": true, "VIMINIT": true,
		"GETCONF_DIR": true, "NLSPATH": true, "TZDIR": true, "LOCALDOMAIN": true,
	}
	dangerousReadOnlyEnvPrefixes = []string{
		"LD_", "DYLD_", "GIT_", "GO", "CGO_", "PKG_CONFIG", "MALLOC", "GLIBC_",
		"PYTHON", "PERL", "RUBY", "NODE_", "NPM_", "PNPM_", "YARN_", "JAVA_", "JDK_", "JVM_",
		"CARGO_", "RUST", "SSH_", "CURL_", "SSL_", "OPENSSL_", "AWS_", "BASH_", "ZSH_",
		"XDG_", "JQ_", "YQ_", "TERMINFO", "MAIL", "GSETTINGS_",
	}
	allowAlwaysBlockedWords = map[string]bool{
		"env": true, "command": true, "time": true, "nohup": true,
		"exec": true, "xargs": true, "nice": true, "timeout": true,
		"stdbuf": true, "builtin": true, "sh": true, "bash": true,
		"zsh": true, "dash": true, "fish": true, "powershell": true, "pwsh": true, "cmd": true,
		"eval": true, "sudo": true, "doas": true, "su": true,
	}
)

func isDangerousReadOnlyEnvVar(name string) bool {
	up := strings.ToUpper(strings.TrimSpace(name))
	if up == "" || dangerousReadOnlyEnvVars[up] {
		return true
	}
	for _, pfx := range dangerousReadOnlyEnvPrefixes {
		if strings.HasPrefix(up, pfx) {
			return true
		}
	}
	return false
}

// IsCompoundCommand 判断命令是否包含管道、重定向、后台符、链式符或子 Shell 等复合语法。
func IsCompoundCommand(command string) bool {
	return strings.ContainsAny(command, "><;&|`\n") || strings.Contains(command, "$(")
}

// CanAllowAlwaysCommand 判断命令是否允许记录「以后不再问」（拒绝变量赋值、包装器与复合命令）。
func CanAllowAlwaysCommand(cmd string) bool {
	if IsCompoundCommand(cmd) {
		return false
	}
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return false
	}
	if strings.Contains(fields[0], "=") {
		return false
	}
	word := normalizeProgName(fields[0])
	return word != "" && !allowAlwaysBlockedWords[word]
}

// IsReadOnlyCommand 是全仓单一权威只读命令判定（支持管道、引号、2>/dev/null、前导变量赋值、cd && 与严格参数白名单）。
func IsReadOnlyCommand(command string) bool {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return true
	}
	if strings.ContainsAny(cmd, "`\n") || strings.Contains(cmd, "$(") || strings.Contains(cmd, "<(") || hasEncodedANSICQuote(cmd) {
		return false
	}
	if hasUnquotedBackgroundAmp(cmd) {
		return false
	}
	pieces := SplitPieces(cmd, DialectPOSIX)
	if len(pieces) == 0 {
		return false
	}
	hasRealRead := false
	for _, piece := range pieces {
		for _, stage := range SplitPipeline(piece, DialectPOSIX) {
			words := SplitWords(stage, DialectPOSIX)
			if len(words) == 0 {
				return false
			}
			var clean []string
			for i := 0; i < len(words); i++ {
				w := words[i]
				if !w.Quoted && strings.Contains(w.Text, ">") {
					if !isHarmlessStderrRedirect(words, &i) {
						return false
					}
					continue
				}
				if !w.Quoted && strings.HasPrefix(w.Text, "<") {
					continue
				}
				clean = append(clean, cleanWord(w.Text))
			}
			idx := 0
			var envNames []string
			for idx < len(clean) && envAssignRe.MatchString(clean[idx]) {
				eq := strings.IndexByte(clean[idx], '=')
				if eq <= 0 || isDangerousReadOnlyEnvVar(clean[idx][:eq]) {
					return false
				}
				envNames = append(envNames, clean[idx][:eq])
				idx++
			}
			clean = clean[idx:]
			if len(clean) == 0 {
				continue
			}
			prog := normalizeProgName(clean[0])
			if strictEnvPrograms[prog] {
				for _, en := range envNames {
					if !safeStrictEnvVars[strings.ToUpper(en)] {
						return false
					}
				}
			}
			// 含通配符且可能匹配密钥/凭据文件时拒绝静默只读放行。
			for _, tok := range clean[1:] {
				if matchesSecretGlob(tok) {
					return false
				}
			}
			args := clean[1:]
			if prog == "cd" || prog == "pushd" || prog == "popd" {
				continue
			}
			if !isReadOnlyStageSafe(prog, args) {
				return false
			}
			hasRealRead = true
		}
	}
	return hasRealRead
}

func isReadOnlyStageSafe(prog string, args []string) bool {
	if readOnlyPrograms[prog] {
		return isReadOnlyProgramArgsSafe(prog, args)
	}
	switch prog {
	case "find":
		for _, a := range args {
			switch strings.ToLower(a) {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprint0", "-fprintf", "-fls":
				return false
			}
		}
		return true
	case "sed":
		return isReadOnlySedArgs(args)
	case "sort":
		return isReadOnlySortArgs(args)
	case "git":
		return isReadOnlyGitCommand(args)
	case "go":
		return isReadOnlyGoCommand(args)
	default:
		return isReadOnlyVersionQuery(prog, args)
	}
}

func isReadOnlyProgramArgsSafe(prog string, args []string) bool {
	switch prog {
	case "fd":
		return isReadOnlyFdArgs(args)
	case "rg":
		return isReadOnlyRgArgs(args)
	case "yq":
		return isReadOnlyYqArgs(args)
	case "uniq":
		return isReadOnlyUniqArgs(args)
	case "tree":
		return isReadOnlyTreeArgs(args)
	default:
		return true
	}
}

func isReadOnlyGitCommand(args []string) bool {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-c" || strings.HasPrefix(a, "-c") || a == "--config-env" || strings.HasPrefix(a, "--config-env=") ||
			a == "--exec-path" || strings.HasPrefix(a, "--exec-path=") {
			return false
		}
		if a == "-C" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" {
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
		return false
	}
	sub := strings.ToLower(args[i])
	rest := args[i+1:]
	if !readOnlyGitSubs[sub] {
		return false
	}
	for _, f := range rest {
		if f == "-c" || strings.HasPrefix(f, "-c") || f == "--config-env" || strings.HasPrefix(f, "--config-env=") ||
			f == "--exec-path" || strings.HasPrefix(f, "--exec-path=") ||
			f == "--output" || strings.HasPrefix(f, "--output=") {
			return false
		}
	}
	switch sub {
	case "branch":
		for _, f := range rest {
			switch {
			case f == "-a" || f == "--all" || f == "-r" || f == "--remotes" ||
				f == "-v" || f == "-vv" || f == "--verbose" ||
				f == "-l" || f == "--list" || f == "--show-current" ||
				f == "--contains" || f == "--no-contains" ||
				f == "--merged" || f == "--no-merged" ||
				strings.HasPrefix(f, "--sort=") || strings.HasPrefix(f, "--format="):
			default:
				return false
			}
		}
	case "remote":
		return isReadOnlyGitRemoteArgs(rest)
	case "config":
		return isReadOnlyGitConfigArgs(rest)
	}
	return true
}

func isReadOnlyGoCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	sub := strings.ToLower(args[0])
	if !readOnlyGoSubs[sub] {
		return false
	}
	for _, f := range args[1:] {
		switch sub {
		case "vet", "list":
			if strings.HasPrefix(f, "-vettool") || strings.HasPrefix(f, "--vettool") ||
				strings.HasPrefix(f, "-toolexec") || strings.HasPrefix(f, "--toolexec") {
				return false
			}
		case "env":
			if f == "-w" || f == "--w" || f == "-u" || f == "--u" ||
				strings.HasPrefix(f, "-w=") || strings.HasPrefix(f, "--w=") ||
				strings.HasPrefix(f, "-u=") || strings.HasPrefix(f, "--u=") {
				return false
			}
		}
	}
	return true
}

func hasEncodedANSICQuote(cmd string) bool {
	for i := 0; i+1 < len(cmd); i++ {
		if cmd[i] == '$' && cmd[i+1] == '\'' {
			end := skipANSICQuote(cmd, i)
			if end < i+2 || end >= len(cmd) || cmd[end] != '\'' {
				return true
			}
			body := cmd[i+2 : end]
			for j := 0; j+1 < len(body); j++ {
				if body[j] == '\\' {
					n := body[j+1]
					if n == 'x' || n == 'u' || n == 'U' || n == 'c' || (n >= '0' && n <= '7') {
						return true
					}
					j++
				}
			}
			i = end
		}
	}
	return false
}

func hasUnquotedBackgroundAmp(cmd string) bool {
	var quote byte
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '$' && i+1 < len(cmd) && cmd[i+1] == '\'' {
			i = skipANSICQuote(cmd, i)
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '&' {
			if i+1 < len(cmd) && (cmd[i+1] == '&' || cmd[i+1] == '>') {
				i++
				continue
			}
			if i > 0 && cmd[i-1] == '>' {
				continue
			}
			return true
		}
	}
	return false
}

func isHarmlessStderrRedirect(words []ShellWord, idx *int) bool {
	tok := words[*idx].Text
	if tok == "2>&1" || tok == "1>&2" || tok == "2>/dev/null" || tok == ">/dev/null" {
		return true
	}
	if (tok == "2>" || tok == "1>" || tok == ">") && *idx+1 < len(words) && cleanWord(words[*idx+1].Text) == "/dev/null" {
		*idx++
		return true
	}
	if (tok == "2>&" || tok == "1>&") && *idx+1 < len(words) && isFDTarget(cleanWord(words[*idx+1].Text)) {
		*idx++
		return true
	}
	return false
}
