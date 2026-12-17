// chat_workspace.go 负责无项目散聊回合的惰性临时工作区绑定、外部引擎物化与回合末持久化/空目录清理。
package turnctl

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
)

type turnChatWorkspaceSnap struct {
	projectID       string
	configuredRoot  string
	dataDir         string
	hadPersistedCWD bool
}

func captureTurnChatWorkspaceSnap(a *state.App, sessionID, newProjectID string, scope workspace.Scope) turnChatWorkspaceSnap {
	projID := newProjectID
	if projID == "" && sessionID != "" {
		if s, ok := a.FindSession(sessionID); ok {
			projID = s.ProjectID
		}
	}
	return turnChatWorkspaceSnap{
		projectID:       projID,
		configuredRoot:  a.Prefs.ChatWorkspaceRoot,
		dataDir:         a.DataDir,
		hadPersistedCWD: strings.TrimSpace(scope.CWD) != "",
	}
}

// prepareTurnChatWorkspace 为无项目且尚未绑定工作目录的散聊会话惰性填充专属聊天工作区路径（不提前建磁盘目录），
// 并为已绑定聊天工作区的历史散聊补齐 ChatWorkspace 标记。
func prepareTurnChatWorkspace(scope *workspace.Scope, sessionID string, snap turnChatWorkspaceSnap) {
	if scope == nil || sessionID == "" || snap.projectID != "" {
		return
	}
	root := workspace.ResolveChatWorkspaceRoot(snap.configuredRoot, snap.dataDir)
	if strings.TrimSpace(scope.CWD) == "" {
		dir, err := workspace.ChatWorkspaceDir(snap.configuredRoot, snap.dataDir, sessionID)
		if err != nil {
			return
		}
		scope.CWD = dir
		scope.ChatWorkspace = true
		scope.ChatWorkspaceRoot = root
		return
	}
	if workspace.IsChatWorkspacePath(snap.configuredRoot, snap.dataDir, scope.CWD) {
		scope.ChatWorkspace = true
		scope.ChatWorkspaceRoot = root
	}
}

func hasChatWorkspaceRegularFile(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == dir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		found = true
		return fs.SkipAll
	})
	if err != nil {
		return false, err
	}
	return found, nil
}

// finalizeTurnChatWorkspace 在回合结束后处理聊天工作区落库与空目录回收：
// 仅在目录可读、产出用户文件且 SetChatWorkspaceIfEmpty 原子确认落库时返回已持久化目录；
// 目录检查或写库出错时原样返回错误，绝不伪造 CWD；仅建了空目录且原先未落库时安全回收。
func finalizeTurnChatWorkspace(store *session.Store, sessionID string, scope workspace.Scope, snap turnChatWorkspaceSnap) (string, error) {
	cleanDir := strings.TrimSpace(scope.CWD)
	if !scope.ChatWorkspace || sessionID == "" || cleanDir == "" {
		return "", nil
	}
	lstat, statErr := os.Lstat(cleanDir)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", nil
		}
		return "", statErr
	}
	if lstat.Mode()&os.ModeSymlink != 0 || !lstat.IsDir() {
		return "", workspace.ErrChatWorkspaceSymlinkEscape
	}
	hasFile, walkErr := hasChatWorkspaceRegularFile(cleanDir)
	if walkErr != nil {
		return "", walkErr
	}
	if hasFile {
		if store == nil {
			return "", nil
		}
		_, updated, err := store.SetChatWorkspaceIfEmpty(context.Background(), sessionID, cleanDir)
		if err != nil {
			return "", err
		}
		if !updated {
			return "", nil
		}
		return cleanDir, nil
	}
	if !snap.hadPersistedCWD {
		if rmErr := workspace.RemoveChatWorkspace(snap.configuredRoot, snap.dataDir, cleanDir); rmErr != nil {
			log.Printf("plume: remove empty chat workspace %q warning: %v", cleanDir, rmErr)
		}
	}
	return "", nil
}
