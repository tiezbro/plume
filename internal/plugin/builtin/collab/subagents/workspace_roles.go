// workspace_roles.go 实现项目级 .plume/agents/<name>.md 角色文件的受控读写与删除，
// 强制校验角色名防路径穿越、宿主已授权项目/会话目录归属，并通过 os.OpenRoot 消除符号链接 TOCTOU 与提供原子落盘。
package subagents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	maxWorkspaceRoleBytes = 256 << 10
	workspacePlumeDir     = ".plume"
)

var strictWorkspaceRoleNameRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9_-]{0,62}[a-z0-9])?$`)

func validateStrictWorkspaceRoleName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "role name is required")
	}
	if strings.ContainsAny(trimmed, "/\\.\x00") || !strictWorkspaceRoleNameRE.MatchString(trimmed) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid workspace role name %q", raw))
	}
	return trimmed, nil
}

func validateWorkspaceRoot(rawCWD string) (string, error) {
	cwd := strings.TrimSpace(rawCWD)
	if cwd == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace cwd is required")
	}
	if strings.ContainsRune(cwd, 0) || !filepath.IsAbs(cwd) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace cwd must be an absolute path")
	}
	root, err := filepath.Abs(filepath.Clean(cwd))
	if err != nil {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid workspace cwd")
	}
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace cwd does not exist")
		}
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to inspect workspace cwd")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "workspace cwd must not be a symlink")
	}
	if !info.IsDir() {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace cwd must be a directory")
	}
	return root, nil
}

func canonicalWorkspaceDir(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsRune(trimmed, 0) || !filepath.IsAbs(trimmed) {
		return "", false
	}
	cleaned, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", false
	}
	if realPath, err := filepath.EvalSymlinks(cleaned); err == nil {
		return realPath, true
	}
	return cleaned, true
}

// authorizeWorkspaceRoot 验证目标目录是真实绝对目录且属于宿主已登记项目根目录或已知会话工作目录，
// 拒绝前端或调用方传入任意宿主机路径。
func (s *subagentsService) authorizeWorkspaceRoot(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID, rawCWD string,
) (string, error) {
	root, err := validateWorkspaceRoot(rawCWD)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "failed to resolve workspace root")
	}
	if host == nil {
		return root, nil
	}
	matchesRoot := func(candidate string) bool {
		canon, ok := canonicalWorkspaceDir(candidate)
		return ok && canon == realRoot
	}

	// 1. 优先命中本插件已追踪的会话工作目录缓存。
	s.mu.Lock()
	for _, cachedDir := range s.sessionCWD {
		if matchesRoot(cachedDir) {
			s.mu.Unlock()
			return root, nil
		}
	}
	s.mu.Unlock()

	// 2. 查询宿主已注册项目根目录及扩展目录列表。
	if res, capErr := host.Capability(ctx, pluginapi.CapSessionsRead, "projects", "", "", nil); capErr == nil && len(res.Data) > 0 {
		var projResp struct {
			Projects []struct {
				Path    string   `json:"path,omitempty"`
				Root    string   `json:"root,omitempty"`
				Folders []string `json:"folders,omitempty"`
			} `json:"projects,omitempty"`
		}
		if json.Unmarshal(res.Data, &projResp) == nil {
			for _, p := range projResp.Projects {
				if matchesRoot(p.Path) || matchesRoot(p.Root) {
					return root, nil
				}
				for _, folder := range p.Folders {
					if matchesRoot(folder) {
						return root, nil
					}
				}
			}
		}
	}

	// 3. 查询当前请求会话的工作目录（覆盖 worktree 等派生会话目录）。
	if sid := strings.TrimSpace(sessionID); sid != "" {
		rawReq, _ := json.Marshal(map[string]string{"sessionId": sid})
		if res, capErr := host.Capability(ctx, pluginapi.CapSessionsRead, "get", "", sid, rawReq); capErr == nil && len(res.Data) > 0 {
			var getResp struct {
				Session struct {
					CWD string `json:"cwd,omitempty"`
				} `json:"session"`
			}
			if json.Unmarshal(res.Data, &getResp) == nil && matchesRoot(getResp.Session.CWD) {
				return root, nil
			}
		}
	}

	// 4. 兜底查询宿主所有已知会话工作目录。
	if res, capErr := host.Capability(ctx, pluginapi.CapSessionsRead, "list", "", "", nil); capErr == nil && len(res.Data) > 0 {
		var listResp struct {
			Sessions []struct {
				CWD string `json:"cwd,omitempty"`
			} `json:"sessions,omitempty"`
		}
		if json.Unmarshal(res.Data, &listResp) == nil {
			for _, sess := range listResp.Sessions {
				if matchesRoot(sess.CWD) {
					return root, nil
				}
			}
		}
	}

	return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "workspace cwd is not an authorized project or session directory")
}

func checkRootSegmentsNoSymlink(r *os.Root, targetRel string) error {
	segments := []string{workspacePlumeDir, workspaceAgentsDir}
	if targetRel != "" {
		segments = append(segments, targetRel)
	}
	for _, seg := range segments {
		info, err := r.Lstat(seg)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "failed to verify workspace agent path")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "symlink segment is not allowed in workspace agents path")
		}
		if seg != targetRel && !info.IsDir() {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace agents parent path is not a directory")
		}
	}
	return nil
}

func readLimitedRegularFromRoot(r *os.Root, relPath string) ([]byte, error) {
	info, err := r.Lstat(relPath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "target role file must not be a symlink")
	}
	if !info.Mode().IsRegular() {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "target role path is not a regular file")
	}
	f, err := r.Open(relPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	// 对已打开的文件句柄复验常规文件类型，防止 Lstat 与 Open 之间被替换为 FIFO/设备或目录。
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "target role path is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxWorkspaceRoleBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxWorkspaceRoleBytes {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace role file exceeds size limit")
	}
	return data, nil
}

func createTempFileInRoot(r *os.Root, dirRel, baseName string) (string, *os.File, error) {
	var buf [8]byte
	for range 8 {
		if _, err := rand.Read(buf[:]); err != nil {
			return "", nil, err
		}
		tmpRel := fmt.Sprintf("%s/.tmp-%s-%s", dirRel, baseName, hex.EncodeToString(buf[:]))
		f, err := r.OpenFile(tmpRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		return tmpRel, f, nil
	}
	return "", nil, errors.New("failed to allocate unique temp role file")
}

// writeAtomicPrivateInRoot 在 os.OpenRoot 目录边界内通过同目录独占临时文件 + Sync + r.Rename 原子落盘。
func writeAtomicPrivateInRoot(r *os.Root, dirRel, fileName, content string) error {
	targetRel := dirRel + "/" + fileName
	if info, err := r.Lstat(targetRel); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return pluginapi.NewError(pluginapi.CodePermissionDenied, "target role file must not be a symlink")
		}
		if !info.Mode().IsRegular() {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "target role path is not a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	tmpRel, f, err := createTempFileInRoot(r, dirRel, fileName)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(content)
	serr := f.Sync()
	cerr := f.Close()
	if writeErr := errors.Join(werr, serr, cerr); writeErr != nil {
		_ = r.Remove(tmpRel)
		return writeErr
	}
	if err := r.Rename(tmpRel, targetRel); err != nil {
		_ = r.Remove(tmpRel)
		return err
	}
	return nil
}

func (s *subagentsService) saveWorkspaceRole(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID string,
	in saveRoleRequest,
) (RoleSpec, error) {
	name, err := validateStrictWorkspaceRoleName(in.Name)
	if err != nil {
		return RoleSpec{}, err
	}
	rootPath, err := s.authorizeWorkspaceRoot(ctx, host, sessionID, in.CWD)
	if err != nil {
		return RoleSpec{}, err
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return RoleSpec{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "role prompt is required")
	}

	r, err := os.OpenRoot(rootPath)
	if err != nil {
		return RoleSpec{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "failed to open workspace root")
	}
	defer func() { _ = r.Close() }()

	fileName := name + ".md"
	targetRel := workspaceAgentsDir + "/" + fileName
	if err := checkRootSegmentsNoSymlink(r, targetRel); err != nil {
		return RoleSpec{}, err
	}
	if err := r.MkdirAll(workspaceAgentsDir, 0o755); err != nil {
		return RoleSpec{}, fmt.Errorf("create workspace agents dir: %w", err)
	}
	if err := checkRootSegmentsNoSymlink(r, targetRel); err != nil {
		return RoleSpec{}, err
	}

	existingRaw := ""
	if rawBytes, rerr := readLimitedRegularFromRoot(r, targetRel); rerr == nil {
		existingRaw = string(rawBytes)
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return RoleSpec{}, rerr
	}

	readOnly := isBuiltinReadOnlyRole(name) || in.ReadOnly
	allTools := in.AllTools
	tools := slices.Clone(in.Tools)
	if readOnly {
		allTools = false
		tools = sanitizeReadOnlyToolList(tools)
	}
	draft := RoleDraft{
		Name:            name,
		Label:           strings.TrimSpace(in.Label),
		Description:     strings.TrimSpace(in.Description),
		Color:           strings.TrimSpace(in.Color),
		Avatar:          strings.TrimSpace(in.Avatar),
		Tag:             strings.TrimSpace(in.Tag),
		AllTools:        allTools,
		Tools:           tools,
		DisallowedTools: slices.Clone(in.DisallowedTools),
		ReadOnly:        readOnly,
		Model:           strings.TrimSpace(in.Model),
		Thinking:        normalizeThinking(in.Thinking),
		CheckpointTurns: in.CheckpointTurns,
		OutputSchema:    append(json.RawMessage(nil), in.OutputSchema...),
		YieldMode:       in.YieldMode,
		Prompt:          prompt,
	}

	var builtinBase *RoleSpec
	if existingRaw == "" {
		for _, b := range BuiltinRoles() {
			if b.Name == name {
				cp := b
				builtinBase = &cp
				break
			}
		}
	}
	rendered, err := RenderAgentMarkdown(draft, existingRaw, builtinBase)
	if err != nil {
		return RoleSpec{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}

	if err := checkRootSegmentsNoSymlink(r, targetRel); err != nil {
		return RoleSpec{}, err
	}
	if err := writeAtomicPrivateInRoot(r, workspaceAgentsDir, fileName, rendered); err != nil {
		return RoleSpec{}, err
	}

	s.invalidateWorkspaceCache()

	absTarget := filepath.Join(rootPath, ".plume", "agents", fileName)
	parsed, err := ParseRoleMarkdown(fileName, rendered, RoleSourceWorkspace, absTarget)
	if err != nil {
		return RoleSpec{}, err
	}
	s.mu.Lock()
	customSnap := make(map[string]CustomRoleRecord, len(s.customRoles))
	for k, v := range s.customRoles {
		customSnap[k] = v
	}
	s.mu.Unlock()
	for _, spec := range mergeRoles(customSnap, []RoleSpec{parsed}) {
		if spec.Name == name {
			return spec, nil
		}
	}
	return parsed, nil
}

func (s *subagentsService) deleteWorkspaceRole(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID, rawName, rawCWD string,
) (string, error) {
	name, err := validateStrictWorkspaceRoleName(rawName)
	if err != nil {
		return "", err
	}
	rootPath, err := s.authorizeWorkspaceRoot(ctx, host, sessionID, rawCWD)
	if err != nil {
		return "", err
	}

	r, err := os.OpenRoot(rootPath)
	if err != nil {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "failed to open workspace root")
	}
	defer func() { _ = r.Close() }()

	targetRel := workspaceAgentsDir + "/" + name + ".md"
	if err := checkRootSegmentsNoSymlink(r, targetRel); err != nil {
		return "", err
	}
	info, err := r.Lstat(targetRel)
	if errors.Is(err, os.ErrNotExist) {
		return "", pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("workspace role %q does not exist", name))
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "target role file must not be a symlink")
	}
	if !info.Mode().IsRegular() {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "target role path is not a regular file")
	}

	if err := r.Remove(targetRel); err != nil {
		return "", err
	}
	s.invalidateWorkspaceCache()
	return name, nil
}

func (s *subagentsService) loadAuthorizedWorkspaceRoles(
	ctx context.Context,
	host *pluginsdk.Host,
	sessionID, rawCWD string,
) ([]RoleSpec, error) {
	rootPath, err := s.authorizeWorkspaceRoot(ctx, host, sessionID, rawCWD)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "failed to open workspace root")
	}
	defer func() { _ = r.Close() }()

	if err := checkRootSegmentsNoSymlink(r, ""); err != nil {
		return nil, err
	}
	info, err := r.Lstat(workspaceAgentsDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace agents path is not a directory")
	}

	dirFile, err := r.Open(workspaceAgentsDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dirFile.Close() }()

	entries, err := dirFile.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.EqualFold(filepath.Ext(name), ".md") {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) > maxWorkspaceRoleFiles {
		names = names[:maxWorkspaceRoleFiles]
	}

	absDir := filepath.Join(rootPath, ".plume", "agents")
	out := make([]RoleSpec, 0, len(names))
	for _, name := range names {
		relFile := workspaceAgentsDir + "/" + name
		rawBytes, rerr := readLimitedRegularFromRoot(r, relFile)
		if rerr != nil {
			continue
		}
		if spec, perr := ParseRoleMarkdown(name, string(rawBytes), RoleSourceWorkspace, filepath.Join(absDir, name)); perr == nil {
			out = append(out, spec)
		}
	}
	return out, nil
}
