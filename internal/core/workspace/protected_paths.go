// protected_paths.go 定义全仓唯一的宿主机敏感目录、启动脚本与凭据文件清单，供应用层审批与各平台沙箱共享。
package workspace

import (
	"path/filepath"
	"strings"
)

// HostProtectedPathSet 汇集相对用户主目录（$HOME）的受保护目录与文件基线。
// HomeDirs 与 HomeStartupFiles 在应用层命中 IsPersistenceOrCredWritePath（即使完全访问也强制人审）；
// SandboxExtraHomeDirs / HomeCredFiles / SandboxExtraHomeFiles 叠加给 OS 沙箱用于后置写拦截。
type HostProtectedPathSet struct {
	HomeDirs              []string
	SandboxExtraHomeDirs  []string
	HomeStartupFiles      []string
	HomeCredFiles         []string
	SandboxExtraHomeFiles []string
}

var hostProtectedPaths = HostProtectedPathSet{
	HomeDirs: []string{
		".ssh",
		".aws",
		".gnupg",
		".kube",
		filepath.Join(".config", "gh"),
		filepath.Join(".config", "gcloud"),
		filepath.Join(".config", "fish"),
		".azure",
		filepath.Join(".config", "autostart"),
		filepath.Join(".config", "systemd", "user"),
		filepath.Join("Library", "LaunchAgents"),
		filepath.Join(".gemini", "antigravity-cli"),
	},
	SandboxExtraHomeDirs: []string{
		filepath.Join(".config", "git"),
	},
	HomeStartupFiles: []string{
		".zshrc",
		".zprofile",
		".zshenv",
		".bashrc",
		".bash_profile",
		".bash_login",
		".profile",
		".login",
	},
	HomeCredFiles: []string{
		filepath.Join(".codex", "auth.json"),
		filepath.Join(".pi", "agent", "auth.json"),
		filepath.Join(".claude", ".credentials.json"),
		filepath.Join(".docker", "config.json"),
		".git-credentials",
		".netrc",
		".npmrc",
		".pypirc",
	},
	SandboxExtraHomeFiles: []string{
		".gitconfig",
	},
}

// HostProtectedPaths 返回全仓共享的宿主敏感路径集合副本。
func HostProtectedPaths() HostProtectedPathSet {
	return HostProtectedPathSet{
		HomeDirs:              append([]string(nil), hostProtectedPaths.HomeDirs...),
		SandboxExtraHomeDirs:  append([]string(nil), hostProtectedPaths.SandboxExtraHomeDirs...),
		HomeStartupFiles:      append([]string(nil), hostProtectedPaths.HomeStartupFiles...),
		HomeCredFiles:         append([]string(nil), hostProtectedPaths.HomeCredFiles...),
		SandboxExtraHomeFiles: append([]string(nil), hostProtectedPaths.SandboxExtraHomeFiles...),
	}
}

// SandboxDenyHomeDirs 返回 OS 沙箱需要整目录后置禁写的主目录相对路径列表。
func (s HostProtectedPathSet) SandboxDenyHomeDirs() []string {
	out := make([]string, 0, len(s.HomeDirs)+len(s.SandboxExtraHomeDirs))
	out = append(out, s.HomeDirs...)
	out = append(out, s.SandboxExtraHomeDirs...)
	return out
}

// SandboxDenyHomeFiles 返回 OS 沙箱需要按文件后置禁写的主目录相对路径列表。
func (s HostProtectedPathSet) SandboxDenyHomeFiles() []string {
	out := make([]string, 0, len(s.HomeCredFiles)+len(s.HomeStartupFiles)+len(s.SandboxExtraHomeFiles))
	out = append(out, s.HomeCredFiles...)
	out = append(out, s.HomeStartupFiles...)
	out = append(out, s.SandboxExtraHomeFiles...)
	return out
}

func isHomeStartupFile(name string) bool {
	low := strings.ToLower(name)
	for _, f := range hostProtectedPaths.HomeStartupFiles {
		if low == f {
			return true
		}
	}
	return false
}

// isGitAdminWritePath 识别 Git 仓库可执行控制文件：.git/hooks、.git/config、.git/config.worktree，
// 以及子模块与 linked worktree 对应的 config/config.worktree/hooks 路径。
func isGitAdminWritePath(canon string) bool {
	slash := strings.ToLower(filepath.ToSlash(canon))
	idx := strings.Index(slash, "/.git/")
	if idx < 0 {
		return false
	}
	rel := strings.TrimPrefix(slash[idx+len("/.git/"):], "/")
	switch {
	case rel == "hooks" || strings.HasPrefix(rel, "hooks/"):
		return true
	case rel == "config" || rel == "config.worktree":
		return true
	case strings.HasPrefix(rel, "modules/") || strings.HasPrefix(rel, "worktrees/"):
		return strings.HasSuffix(rel, "/config") ||
			strings.HasSuffix(rel, "/config.worktree") ||
			strings.HasSuffix(rel, "/hooks") ||
			strings.Contains(rel, "/hooks/")
	default:
		return false
	}
}
