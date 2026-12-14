// storage.go 实现插件设置（settings）、持久 KV（store）、会话 KV（session_store）业务动作、会话数据清理与 vault 隔离密钥加解密。
package capimpl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
)

const (
	pluginDataDirName   = "plugin-data"
	sessionStoreDirName = "session-store"
	maxStorageKeyLen    = 256
)

type kvPayload struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Prefix    string          `json:"prefix"`
	SessionID string          `json:"sessionId"`
}

func (r *Router) handleSettings(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	path, err := r.pluginStorageFile(req.Caller.PluginID, "settings.json")
	if err != nil {
		return nil, err
	}
	var in kvPayload
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		if req.Capability == pluginapi.CapSettingsRead {
			if strings.TrimSpace(in.Key) != "" {
				action = "get"
			} else {
				action = "all"
			}
		} else if len(bytes.TrimSpace(in.Value)) > 0 {
			action = "set"
		}
	}
	switch action {
	case "get", "all":
		if req.Capability != pluginapi.CapSettingsRead {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "settings.write does not permit read action")
		}
	case "set", "delete":
		if req.Capability != pluginapi.CapSettingsWrite {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "settings.read does not permit write action")
		}
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown settings action %q", action))
	}
	return r.execAndNotify(req.Caller.PluginID, "settings", "", path, action, in, true)
}

func (r *Router) handleStore(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	path, err := r.pluginStorageFile(req.Caller.PluginID, "store.json")
	if err != nil {
		return nil, err
	}
	var in kvPayload
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	action, err := normalizeKVAction(req.Action, req.Capability == pluginapi.CapStoreRead, in)
	if err != nil {
		return nil, err
	}
	return r.execAndNotify(req.Caller.PluginID, "store", "", path, action, in, false)
}

func (r *Router) handleSessionStore(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	var in kvPayload
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sessionID := firstNonEmpty(req.SessionID, in.SessionID)
	if sessionID == "" {
		if tc, ok := r.LookupCall(req.CallID); ok {
			sessionID = strings.TrimSpace(tc.SessionID)
		}
	}
	if !isSafeSessionID(sessionID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid or missing sessionId")
	}
	path, err := r.pluginSessionFile(req.Caller.PluginID, sessionID)
	if err != nil {
		return nil, err
	}
	action, err := normalizeKVAction(req.Action, req.Capability == pluginapi.CapSessionStoreRead, in)
	if err != nil {
		return nil, err
	}
	return r.execAndNotify(req.Caller.PluginID, "session_store", sessionID, path, action, in, false)
}

// DeleteSessionData 在会话删除时清理所有插件下对应的 session-store/<sessionID>.json 文件。
func (r *Router) DeleteSessionData(sessionID string) error {
	_, err := r.removeSessionStoreFiles(context.Background(), sessionID)
	return err
}

// ClearSessionStore 清理指定 sessionID 下所有插件持久化在 session_store 中的条目，返回受影响的 pluginID 列表，
// 并在释放文件锁后对每个受影响插件触发 onStateChanged(pluginID, "sessionStore", sessionID, "")。
func (r *Router) ClearSessionStore(ctx context.Context, sessionID string) ([]string, error) {
	affected, err := r.removeSessionStoreFiles(ctx, sessionID)
	if r != nil && r.onStateChanged != nil {
		for _, pluginID := range affected {
			r.onStateChanged(pluginID, "sessionStore", sessionID, "")
		}
	}
	return affected, err
}

// ClearSessionStoreForPlugin 在与正常 KV 写入共用同一文件锁的保护下，仅清理指定插件对应会话的 session-store 文件，
// 并在释放文件锁后向该插件推送 onStateChanged(pluginID, "sessionStore", sessionID, "")。
func (r *Router) ClearSessionStoreForPlugin(ctx context.Context, pluginID, sessionID string) (bool, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return false, err
	}
	if r == nil || r.dataDir == "" {
		return false, nil
	}
	pid, sid := strings.TrimSpace(pluginID), strings.TrimSpace(sessionID)
	if !isSafePluginID(pid) || !isSafeSessionID(sid) {
		return false, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid pluginId or sessionId")
	}
	sessDir := filepath.Join(r.dataDir, pluginDataDirName, pid, sessionStoreDirName)
	for _, dir := range []string{filepath.Join(r.dataDir, pluginDataDirName), filepath.Join(r.dataDir, pluginDataDirName, pid), sessDir} {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false, pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin session store path is not a regular directory")
		}
	}
	removed, err := r.removeSinglePluginSessionFile(sessDir, sid)
	if err == nil && removed && r.onStateChanged != nil {
		r.onStateChanged(pid, "sessionStore", sid, "")
	}
	return removed, err
}

func (r *Router) removeSinglePluginSessionFile(sessDir, sessionID string) (bool, error) {
	target := filepath.Join(sessDir, sessionID+".json")
	unlock := r.lockStore(target)
	defer unlock()
	tInfo, tErr := os.Lstat(target)
	if errors.Is(tErr, os.ErrNotExist) {
		return false, nil
	}
	if tErr != nil {
		return false, tErr
	}
	if tInfo.Mode()&os.ModeSymlink != 0 {
		return false, pluginapi.NewError(pluginapi.CodePermissionDenied, "refusing symlink target")
	}
	if rErr := os.Remove(target); rErr != nil && !errors.Is(rErr, os.ErrNotExist) {
		return false, rErr
	}
	return true, nil
}

func (r *Router) removeSessionStoreFiles(ctx context.Context, sessionID string) ([]string, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if r == nil || r.dataDir == "" {
		return nil, nil
	}
	if !isSafeSessionID(sessionID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid sessionId")
	}
	root := filepath.Join(r.dataDir, pluginDataDirName)
	info, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "plugin-data root is not a regular directory")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var affected []string
	var errs []error
	for _, entry := range entries {
		if err := capgate.ContextError(ctx); err != nil {
			errs = append(errs, err)
			break
		}
		name := entry.Name()
		if !isSafePluginID(name) || entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		sessDir := filepath.Join(root, name, sessionStoreDirName)
		sInfo, sErr := os.Lstat(sessDir)
		if sErr != nil {
			if errors.Is(sErr, os.ErrNotExist) {
				continue
			}
			errs = append(errs, sErr)
			continue
		}
		if sInfo.Mode()&os.ModeSymlink != 0 || !sInfo.IsDir() {
			continue
		}
		if removed, rErr := r.removeSinglePluginSessionFile(sessDir, sessionID); rErr != nil {
			errs = append(errs, rErr)
		} else if removed {
			affected = append(affected, name)
		}
	}
	return affected, errors.Join(errs...)
}

func (r *Router) handleSecretsSeal(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	if r.vault == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "secrets vault is not configured")
	}
	if !isSafePluginID(req.Caller.PluginID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller pluginId")
	}
	var in struct {
		Plaintext string `json:"plaintext"`
	}
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	sealed, err := r.vault.PluginSecrets(req.Caller.PluginID).Seal(in.Plaintext)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to seal secret: "+err.Error())
	}
	return marshalJSON(map[string]string{"sealed": sealed})
}

func (r *Router) handleSecretsUnseal(_ context.Context, req capgate.Request) (json.RawMessage, error) {
	if r.vault == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "secrets vault is not configured")
	}
	if !isSafePluginID(req.Caller.PluginID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller pluginId")
	}
	var in struct {
		Sealed string `json:"sealed"`
	}
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Sealed) == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "secrets.unseal requires sealed value")
	}
	plain, ok, err := r.vault.PluginSecrets(req.Caller.PluginID).Unseal(in.Sealed)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to unseal secret: "+err.Error())
	}
	if !ok {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "secret cannot be unsealed by caller plugin")
	}
	return marshalJSON(map[string]string{"plaintext": plain})
}

func normalizeKVAction(rawAction string, isRead bool, in kvPayload) (string, error) {
	action := strings.ToLower(strings.TrimSpace(rawAction))
	if action == "" {
		if isRead {
			if strings.TrimSpace(in.Key) != "" {
				action = "get"
			} else {
				action = "list"
			}
		} else if len(bytes.TrimSpace(in.Value)) > 0 {
			action = "set"
		}
	}
	switch action {
	case "get", "list":
		if !isRead {
			return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "write capability does not permit read action")
		}
		return action, nil
	case "set", "delete":
		if isRead {
			return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "read capability does not permit write action")
		}
		return action, nil
	default:
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown kv action %q", action))
	}
}

func (r *Router) execAndNotify(pluginID, scope, sessionID, path, action string, in kvPayload, allowAll bool) (json.RawMessage, error) {
	raw, changed, err := r.execJSONKV(path, action, in, allowAll)
	if err != nil {
		return nil, err
	}
	// 回调在 execJSONKV 释放文件锁之后触发，避免监听方重入读取同一存储文件造成死锁。
	if changed && r.onStateChanged != nil {
		r.onStateChanged(pluginID, scope, sessionID, in.Key)
	}
	return raw, nil
}

func (r *Router) execJSONKV(path, action string, in kvPayload, allowAll bool) (json.RawMessage, bool, error) {
	unlock := r.lockStore(path)
	defer unlock()

	data, err := readJSONObjectFile(path)
	if err != nil {
		return nil, false, err
	}
	switch action {
	case "get":
		if err := validateStorageKey(in.Key); err != nil {
			return nil, false, err
		}
		v, ok := data[in.Key]
		if !ok {
			raw, mErr := marshalJSON(map[string]any{"found": false})
			return raw, false, mErr
		}
		raw, mErr := marshalJSON(map[string]any{"found": true, "value": cloneRaw(v)})
		return raw, false, mErr
	case "all":
		if !allowAll {
			return nil, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unknown kv action")
		}
		raw, mErr := marshalJSON(map[string]any{"values": data})
		return raw, false, mErr
	case "list":
		keys := make([]string, 0, len(data))
		vals := make(map[string]json.RawMessage, len(data))
		for k, v := range data {
			if in.Prefix != "" && !strings.HasPrefix(k, in.Prefix) {
				continue
			}
			keys = append(keys, k)
			vals[k] = cloneRaw(v)
		}
		sort.Strings(keys)
		raw, mErr := marshalJSON(map[string]any{"keys": keys, "values": vals})
		return raw, false, mErr
	case "set":
		if err := validateStorageKey(in.Key); err != nil {
			return nil, false, err
		}
		trimmed := bytes.TrimSpace(in.Value)
		if len(trimmed) == 0 || !json.Valid(trimmed) {
			return nil, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, "kv set requires valid JSON value")
		}
		data[in.Key] = cloneRaw(trimmed)
		if err := writeJSONObjectAtomic(path, data); err != nil {
			return nil, false, err
		}
		raw, mErr := marshalJSON(map[string]any{"ok": true})
		return raw, true, mErr
	case "delete":
		if err := validateStorageKey(in.Key); err != nil {
			return nil, false, err
		}
		_, existed := data[in.Key]
		if existed {
			delete(data, in.Key)
			if err := writeJSONObjectAtomic(path, data); err != nil {
				return nil, false, err
			}
		}
		raw, mErr := marshalJSON(map[string]any{"deleted": existed})
		return raw, existed, mErr
	default:
		return nil, false, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown storage action %q", action))
	}
}

// ReadStoreKey 从指定插件的持久 KV 存储（store.json）读取单个键值，供宿主在进程内读取插件设置与状态。
func (r *Router) ReadStoreKey(pluginID, key string) (json.RawMessage, bool, error) {
	if r == nil {
		return nil, false, pluginapi.NewError(pluginapi.CodeUnsupported, "capability router is nil")
	}
	pid := strings.TrimSpace(pluginID)
	path, err := r.pluginStorageFile(pid, "store.json")
	if err != nil {
		return nil, false, err
	}
	if err := validateStorageKey(key); err != nil {
		return nil, false, err
	}
	unlock := r.lockStore(path)
	defer unlock()

	data, err := readJSONObjectFile(path)
	if err != nil {
		return nil, false, err
	}
	v, ok := data[key]
	if !ok {
		return nil, false, nil
	}
	return cloneRaw(v), true, nil
}

// WriteStoreKey 向指定插件的持久 KV 存储（store.json）原子写入单个键值，并在释放文件锁后触发 onStateChanged 通知。
func (r *Router) WriteStoreKey(pluginID, key string, value json.RawMessage) error {
	if r == nil {
		return pluginapi.NewError(pluginapi.CodeUnsupported, "capability router is nil")
	}
	pid := strings.TrimSpace(pluginID)
	path, err := r.pluginStorageFile(pid, "store.json")
	if err != nil {
		return err
	}
	if err := validateStorageKey(key); err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "kv set requires valid JSON value")
	}
	if err := func() error {
		unlock := r.lockStore(path)
		defer unlock()
		data, err := readJSONObjectFile(path)
		if err != nil {
			return err
		}
		data[key] = cloneRaw(trimmed)
		return writeJSONObjectAtomic(path, data)
	}(); err != nil {
		return err
	}
	// 回调在释放文件锁后触发，避免监听方重入读取同一存储文件造成死锁。
	if r.onStateChanged != nil {
		r.onStateChanged(pid, "store", "", key)
	}
	return nil
}

// ImportLegacySettings 将历史偏好中的插件配置按排序后的 pluginID 一次性导入对应插件 store.json 的 "settings" 键。
// 仅处理通过 isSafePluginID 校验且载荷为非空、非 null 合法 JSON 的条目；若目标 store.json 已存在 "settings" 键则跳过，绝不覆盖已有设置。
func (r *Router) ImportLegacySettings(legacy map[string]json.RawMessage) (int, error) {
	if r == nil || r.dataDir == "" || len(legacy) == 0 {
		return 0, nil
	}
	ids := make([]string, 0, len(legacy))
	for pid := range legacy {
		ids = append(ids, pid)
	}
	sort.Strings(ids)

	imported := 0
	var errs []error
	for _, pid := range ids {
		if !isSafePluginID(pid) {
			continue
		}
		trimmed := bytes.TrimSpace(legacy[pid])
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || !json.Valid(trimmed) {
			continue
		}
		path, err := r.pluginStorageFile(pid, "store.json")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		written, err := r.importSingleLegacySetting(path, trimmed)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if written {
			imported++
			// 回调在释放文件锁后触发，避免监听方重入读取同一存储文件造成死锁。
			if r.onStateChanged != nil {
				r.onStateChanged(pid, "store", "", "settings")
			}
		}
	}
	return imported, errors.Join(errs...)
}

func (r *Router) importSingleLegacySetting(path string, value json.RawMessage) (bool, error) {
	unlock := r.lockStore(path)
	defer unlock()

	data, err := readJSONObjectFile(path)
	if err != nil {
		return false, err
	}
	// 绝不覆盖插件 KV 中已存在的 settings，保证重复启动导入严格幂等。
	if _, exists := data["settings"]; exists {
		return false, nil
	}
	data["settings"] = cloneRaw(value)
	if err := writeJSONObjectAtomic(path, data); err != nil {
		return false, err
	}
	return true, nil
}
