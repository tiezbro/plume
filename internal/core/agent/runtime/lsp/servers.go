// servers.go 定义多语言扩展名识别、LSP 服务器探测优先级、登录 Shell PATH 解析与缺失安装指引。
package lsp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"plume/internal/core/workspace/sandbox"
)

// Language 标识进程池维度上的语言服务大类（TS/JS 共用 typescript 服务，C/C++ 共用 cpp 服务）。
type Language string

// LangTypeScript 等常量标识内置支持自动探测的编程语言服务器类型。
const (
	LangTypeScript Language = "typescript"
	LangPython     Language = "python"
	LangGo         Language = "go"
	LangRust       Language = "rust"
	LangCPP        Language = "cpp"
)

// ServerCandidate 描述某个语言的候选 LSP 二进制名与启动参数。
type ServerCandidate struct {
	Name string
	Args []string
}

// ServerSpec 描述已解析出可执行路径的语言服务器启动规格。
type ServerSpec struct {
	Language Language
	Name     string
	Command  string
	Args     []string
	Env      []string
}

// LookPathFunc 允许测试或调用方替换二进制探测实现。
type LookPathFunc func(workspaceRoot string, lang Language, candidate ServerCandidate, env []string) (string, bool)

// ServerCandidates 返回各语言按权威优先级排列的候选服务器列表：
//   - TS/JS：typescript-language-server --stdio → vtsls --stdio
//   - Python：basedpyright-langserver --stdio → pyright-langserver --stdio → pylsp
//   - Go：gopls serve
//   - Rust：rust-analyzer
//   - C/C++：clangd
func ServerCandidates(lang Language) []ServerCandidate {
	switch lang {
	case LangTypeScript:
		return []ServerCandidate{
			{Name: "typescript-language-server", Args: []string{"--stdio"}},
			{Name: "vtsls", Args: []string{"--stdio"}},
		}
	case LangPython:
		return []ServerCandidate{
			{Name: "basedpyright-langserver", Args: []string{"--stdio"}},
			{Name: "pyright-langserver", Args: []string{"--stdio"}},
			{Name: "pylsp"},
		}
	case LangGo:
		return []ServerCandidate{
			{Name: "gopls", Args: []string{"serve"}},
		}
	case LangRust:
		return []ServerCandidate{
			{Name: "rust-analyzer"},
		}
	case LangCPP:
		return []ServerCandidate{
			{Name: "clangd"},
		}
	default:
		return nil
	}
}

// DetectLanguage 根据文件路径扩展名返回所属 LSP 语言大类与标准 textDocument/didOpen languageId。
func DetectLanguage(filePath string) (Language, string, bool) {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filePath)))
	switch ext {
	case ".ts", ".mts", ".cts":
		return LangTypeScript, "typescript", true
	case ".tsx":
		return LangTypeScript, "typescriptreact", true
	case ".js", ".mjs", ".cjs":
		return LangTypeScript, "javascript", true
	case ".jsx":
		return LangTypeScript, "javascriptreact", true
	case ".py", ".pyi":
		return LangPython, "python", true
	case ".go":
		return LangGo, "go", true
	case ".rs":
		return LangRust, "rust", true
	case ".c":
		return LangCPP, "c", true
	case ".h", ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx":
		return LangCPP, "cpp", true
	case ".m":
		return LangCPP, "objective-c", true
	case ".mm":
		return LangCPP, "objective-cpp", true
	default:
		return "", "", false
	}
}

// ParseLanguage 将用户或调用方传入的语言简称规范化为 Language。
func ParseLanguage(raw string) (Language, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ts", "tsx", "js", "jsx", "typescript", "javascript":
		return LangTypeScript, true
	case "py", "python":
		return LangPython, true
	case "go", "golang":
		return LangGo, true
	case "rs", "rust":
		return LangRust, true
	case "c", "cc", "cpp", "cxx", "c++", "objc", "objcpp":
		return LangCPP, true
	default:
		return "", false
	}
}

// LanguageExtensions 返回指定语言大类对应的源码文件扩展名集合（用于降级文本搜索过滤同语言文件）。
func LanguageExtensions(lang Language) []string {
	switch lang {
	case LangTypeScript:
		return []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}
	case LangPython:
		return []string{".py", ".pyi"}
	case LangGo:
		return []string{".go"}
	case LangRust:
		return []string{".rs"}
	case LangCPP:
		return []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx", ".m", ".mm"}
	default:
		return nil
	}
}

// LanguageDisplayName 返回面向用户与模型的语言可读名称。
func LanguageDisplayName(lang Language) string {
	switch lang {
	case LangTypeScript:
		return "TypeScript / JavaScript"
	case LangPython:
		return "Python"
	case LangGo:
		return "Go"
	case LangRust:
		return "Rust"
	case LangCPP:
		return "C / C++"
	default:
		return string(lang)
	}
}

// InstallHint 返回对应语言服务器缺失时的明确安装指引文案（安装后下次提问立即可用）。
func InstallHint(lang Language) string {
	switch lang {
	case LangTypeScript:
		return "未检测到 TypeScript/JavaScript 语言服务器（typescript-language-server 或 vtsls）。请安装其一后重试：\n" +
			"  • npm install -g typescript-language-server typescript\n" +
			"  • 或 npm install -g @vtsls/language-server typescript"
	case LangPython:
		return "未检测到 Python 语言服务器（basedpyright-langserver / pyright-langserver / pylsp）。请安装其一后重试：\n" +
			"  • pip install basedpyright\n" +
			"  • 或 npm install -g pyright\n" +
			"  • 或 pip install python-lsp-server"
	case LangGo:
		return "未检测到 Go 语言服务器（gopls）。请安装后重试：\n" +
			"  • go install golang.org/x/tools/gopls@latest"
	case LangRust:
		return "未检测到 Rust 语言服务器（rust-analyzer）。请安装后重试：\n" +
			"  • rustup component add rust-analyzer"
	case LangCPP:
		return "未检测到 C/C++ 语言服务器（clangd）。请安装后重试：\n" +
			"  • macOS: brew install llvm（并将 llvm/bin 加入 PATH）\n" +
			"  • Linux: sudo apt install clangd\n" +
			"  • Windows: winget install LLVM.LLVM"
	default:
		return fmt.Sprintf("未检测到语言 %q 对应的语言服务器。", lang)
	}
}

// ResolveServerSpec 按覆盖表与系统登录 Shell PATH 探测指定语言对应的可用服务器。
// 出于安全考虑，默认不自动扫描工作区本地二进制目录（如 node_modules/.bin、.venv/bin）；
// 如需在已信任且非只读工作区启用项目本地二进制，请调用 ResolveServerSpecWithOptions。
func ResolveServerSpec(
	workspaceRoot string,
	lang Language,
	overrides map[Language]ServerSpec,
	envFn func() []string,
	lookFn LookPathFunc,
) (ServerSpec, error) {
	return ResolveServerSpecWithOptions(workspaceRoot, lang, overrides, envFn, lookFn, false)
}

// ResolveServerSpecWithOptions 按覆盖表、可选项目本地工具目录（仅在 allowProjectBinaries=true 时扫描）
// 与登录 Shell PATH 探测指定语言对应的可用服务器。
func ResolveServerSpecWithOptions(
	workspaceRoot string,
	lang Language,
	overrides map[Language]ServerSpec,
	envFn func() []string,
	lookFn LookPathFunc,
	allowProjectBinaries bool,
) (ServerSpec, error) {
	if envFn == nil {
		envFn = func() []string { return sandbox.CommandEnv(nil) }
	}
	env := envFn()
	if ov, ok := overrides[lang]; ok {
		if strings.TrimSpace(ov.Command) == "" {
			return ServerSpec{}, fmt.Errorf("%w: %s", ErrServerNotFound, InstallHint(lang))
		}
		spec := ov
		spec.Language = lang
		if spec.Name == "" {
			spec.Name = filepath.Base(spec.Command)
		}
		if len(spec.Env) == 0 {
			spec.Env = env
		}
		return spec, nil
	}
	candidates := ServerCandidates(lang)
	if len(candidates) == 0 {
		return ServerSpec{}, fmt.Errorf("%w: %s", ErrUnsupportedLanguage, lang)
	}
	if lookFn == nil {
		lookFn = func(ws string, l Language, cand ServerCandidate, e []string) (string, bool) {
			return defaultLookPath(ws, l, cand, e, allowProjectBinaries)
		}
	}
	for _, cand := range candidates {
		if binPath, ok := lookFn(workspaceRoot, lang, cand, env); ok && binPath != "" {
			return ServerSpec{
				Language: lang,
				Name:     cand.Name,
				Command:  binPath,
				Args:     append([]string(nil), cand.Args...),
				Env:      env,
			}, nil
		}
	}
	return ServerSpec{}, fmt.Errorf("%w: %s", ErrServerNotFound, InstallHint(lang))
}

func defaultLookPath(workspaceRoot string, lang Language, cand ServerCandidate, env []string, allowProjectBinaries bool) (string, bool) {
	var searchDirs []string
	if allowProjectBinaries {
		searchDirs = append(searchDirs, projectLocalToolDirs(workspaceRoot, lang, runtime.GOOS)...)
	}
	pathVal := lookupEnvCaseAware(env, "PATH", runtime.GOOS == "windows")
	for _, entry := range filepath.SplitList(pathVal) {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			searchDirs = append(searchDirs, trimmed)
		}
	}
	searchDirs = append(searchDirs, fallbackToolDirs(lang, env, runtime.GOOS)...)
	pathExt := lookupEnvCaseAware(env, "PATHEXT", true)
	return lookupExecutableInDirs(cand.Name, searchDirs, runtime.GOOS, pathExt)
}

func projectLocalToolDirs(workspaceRoot string, lang Language, goos string) []string {
	if workspaceRoot == "" {
		return nil
	}
	switch lang {
	case LangTypeScript:
		return []string{filepath.Join(workspaceRoot, "node_modules", ".bin")}
	case LangPython:
		binSub := "bin"
		if goos == "windows" {
			binSub = "Scripts"
		}
		return []string{
			filepath.Join(workspaceRoot, ".venv", binSub),
			filepath.Join(workspaceRoot, "venv", binSub),
		}
	default:
		return nil
	}
}

func fallbackToolDirs(lang Language, env []string, goos string) []string {
	if lang != LangGo {
		return nil
	}
	var dirs []string
	if gopath := strings.TrimSpace(lookupEnvCaseAware(env, "GOPATH", goos == "windows")); gopath != "" {
		for _, gp := range filepath.SplitList(gopath) {
			if gp != "" {
				dirs = append(dirs, filepath.Join(gp, "bin"))
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, "go", "bin"))
	}
	return dirs
}

func lookupExecutableInDirs(name string, dirs []string, goos, pathExt string) (string, bool) {
	if strings.TrimSpace(name) == "" {
		return "", false
	}
	exts := []string{""}
	if goos == "windows" {
		exts = windowsPathExts(name, pathExt)
	}
	seen := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		cleanDir := filepath.Clean(strings.TrimSpace(dir))
		if cleanDir == "" || cleanDir == "." {
			continue
		}
		key := cleanDir
		if goos == "windows" || goos == "darwin" {
			key = strings.ToLower(cleanDir)
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		for _, ext := range exts {
			cand := filepath.Join(cleanDir, name+ext)
			if isExecutableFile(cand, goos) {
				return cand, true
			}
		}
	}
	return "", false
}

func windowsPathExts(name, pathExt string) []string {
	if filepath.Ext(name) != "" {
		return []string{""}
	}
	if strings.TrimSpace(pathExt) == "" {
		pathExt = ".EXE;.CMD;.BAT;.COM"
	}
	var out []string
	for _, item := range strings.Split(pathExt, ";") {
		ext := strings.TrimSpace(item)
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		out = append(out, strings.ToLower(ext))
	}
	if len(out) == 0 {
		return []string{".exe", ".cmd", ".bat"}
	}
	return out
}

func isExecutableFile(path, goos string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if goos == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func lookupEnvCaseAware(env []string, key string, caseInsensitive bool) string {
	for _, item := range env {
		idx := strings.IndexByte(item, '=')
		if idx <= 0 {
			continue
		}
		k := item[:idx]
		if caseInsensitive {
			if strings.EqualFold(k, key) {
				return item[idx+1:]
			}
		} else if k == key {
			return item[idx+1:]
		}
	}
	return ""
}

// bundledTypeScriptSpec 只从应用可执行目录读取构建期锁定的语言服务，所有包内容复核后才解析托管 Node。
func bundledTypeScriptSpec(ctx context.Context, resolveNode func(context.Context) (string, error)) (ServerSpec, error) {
	executable, err := os.Executable()
	if err != nil {
		return ServerSpec{}, err
	}
	root := bundledTypeScriptRootForExecutable(executable, runtime.GOOS)
	if err := verifyBundledTypeScript(root); err != nil {
		return ServerSpec{}, err
	}
	node, err := resolveNode(ctx)
	if err != nil {
		return ServerSpec{}, fmt.Errorf("resolve managed Node for TypeScript: %w", err)
	}
	return ServerSpec{
		Language: LangTypeScript,
		Name:     "typescript-language-server",
		Command:  node,
		Args:     []string{filepath.Join(root, "typescript-language-server", "lib", "cli.mjs"), "--stdio"},
		Env:      sandbox.CommandEnv(nil),
	}, nil
}

// bundledTypeScriptRootForExecutable 解析可执行文件对应的随包 TypeScript node_modules 目录。
// 因为 Linux 原生包（.deb/.rpm/install.sh）可能经 /usr/bin/plume 等符号链接启动，所以先解析符号链接再定位资源目录。
func bundledTypeScriptRootForExecutable(executable, goos string) string {
	if resolved, err := filepath.EvalSymlinks(executable); err == nil && resolved != "" {
		executable = resolved
	}
	binDir := filepath.Dir(executable)
	resourceDir := binDir
	if goos == "darwin" && filepath.Base(binDir) == "MacOS" && filepath.Base(filepath.Dir(binDir)) == "Contents" {
		resourceDir = filepath.Join(binDir, "..", "Resources")
	}
	return filepath.Join(resourceDir, "tools", "typescript", "node_modules")
}

func verifyBundledTypeScript(root string) error {
	// 摘要由锁定 npm 官方归档经确定性运行裁剪（保留标准库、zh-cn 诊断与全部许可证，移除 _tsc/sourcemap/多余语种）后所有普通文件的路径与内容组成，拒绝删件、加件与软链。
	packages := []struct{ name, digest string }{
		{"typescript-language-server", "8eaddc85daeb2fc61e52583e806af0c5b5a629f338e32fc066062bf8a911daea"},
		{"typescript", "9ec25028586fd4b54795662b11223062d7712cc75a1dba7605640572689044f6"},
	}
	for _, pkg := range packages {
		packageRoot := filepath.Join(root, pkg.name)
		hash := sha256.New()
		err := filepath.WalkDir(packageRoot, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("bundled TypeScript symlink: %s", entry.Name())
			}
			if entry.IsDir() {
				return nil
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("bundled TypeScript special file: %s", entry.Name())
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			contentHash := sha256.New()
			_, readErr := io.Copy(contentHash, file)
			closeErr := file.Close()
			if readErr != nil {
				return readErr
			}
			if closeErr != nil {
				return closeErr
			}
			rel, err := filepath.Rel(packageRoot, path)
			if err != nil {
				return err
			}
			fmt.Fprintf(hash, "%s%c%s\n", filepath.ToSlash(rel), byte(0), hex.EncodeToString(contentHash.Sum(nil)))
			return nil
		})
		if err != nil {
			return fmt.Errorf("bundled %s unavailable: %w", pkg.name, err)
		}
		if hex.EncodeToString(hash.Sum(nil)) != pkg.digest {
			return fmt.Errorf("bundled %s integrity mismatch", pkg.name)
		}
	}
	return nil
}
