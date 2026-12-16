// ui_prefs_rpc.go 实现 plume.ssh 私有 KV 界面偏好持久化（主机收藏置顶与侧栏分组折叠态）
// 及对应私有 ui.rpc 方法 ssh.ui_prefs 与同步广播事件 ssh.ui_prefs_updated。
package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	rpcMethodSSHUIPrefs = "ssh.ui_prefs"
	eventUIPrefsUpdated = "ssh.ui_prefs_updated"
	uiPrefsKVKey        = "ssh.ui_prefs.v1"

	maxPinnedHosts     = 500
	maxCollapsedGroups = 200
)

type sshUIPrefs struct {
	PinnedHostIDs   []string `json:"pinnedHostIds"`
	CollapsedGroups []string `json:"collapsedGroups"`
}

type sshUIPrefsRequest struct {
	Op        string `json:"op"`
	HostID    string `json:"hostId,omitempty"`
	Pinned    *bool  `json:"pinned,omitempty"`
	GroupKey  string `json:"groupKey,omitempty"`
	Collapsed *bool  `json:"collapsed,omitempty"`
}

type sshUIPrefsResponse struct {
	Version         uint64   `json:"version,omitempty"`
	PinnedHostIDs   []string `json:"pinnedHostIds"`
	CollapsedGroups []string `json:"collapsedGroups"`
}

func (p *sshPlugin) preloadUIPrefs(ctx context.Context, host *pluginsdk.Host) {
	p.uiPrefsMu.Lock()
	defer p.uiPrefsMu.Unlock()
	// 启动期预加载允许失败并保持未加载态，交由后续首次 RPC 重试读取，避免瞬时错误覆盖已有 KV。
	_, _ = p.ensureUIPrefsLoadedLocked(ctx, host)
}

func (p *sshPlugin) ensureUIPrefsLoadedLocked(ctx context.Context, host *pluginsdk.Host) (sshUIPrefs, error) {
	if p.uiPrefsLoaded {
		return cloneUIPrefs(p.uiPrefs), nil
	}
	if host == nil {
		return normalizeUIPrefs(sshUIPrefs{}), nil
	}
	raw, found, err := host.Store().Get(ctx, uiPrefsKVKey)
	if err != nil {
		return sshUIPrefs{}, err
	}
	loaded := normalizeUIPrefs(sshUIPrefs{})
	if found && len(bytes.TrimSpace(raw)) > 0 {
		var stored sshUIPrefs
		if json.Unmarshal(raw, &stored) == nil {
			loaded = normalizeUIPrefs(stored)
		}
	}
	p.uiPrefs = loaded
	p.uiPrefsLoaded = true
	return cloneUIPrefs(p.uiPrefs), nil
}

func (p *sshPlugin) handleUIPrefsRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}

	var in sshUIPrefsRequest
	if trimmed := bytes.TrimSpace(req.Args); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ssh.ui_prefs args: "+err.Error())
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid ssh.ui_prefs args: trailing data")
		}
	}

	op := strings.TrimSpace(in.Op)
	if op == "" {
		op = "get"
	}

	var (
		snapshot sshUIPrefs
		version  uint64
		changed  bool
		err      error
	)

	switch op {
	case "get":
		p.uiPrefsMu.Lock()
		snapshot, err = p.ensureUIPrefsLoadedLocked(ctx, host)
		version = p.uiPrefsVer
		p.uiPrefsMu.Unlock()
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}

	case "toggle_pin":
		hostID := strings.TrimSpace(in.HostID)
		if !isValidPrefKey(hostID) {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid hostId")
		}
		snapshot, version, changed, err = p.mutateUIPrefs(ctx, host, func(cur *sshUIPrefs) bool {
			if idx := slices.Index(cur.PinnedHostIDs, hostID); idx >= 0 {
				cur.PinnedHostIDs = slices.Delete(cur.PinnedHostIDs, idx, idx+1)
				return true
			}
			cur.PinnedHostIDs = append(cur.PinnedHostIDs, hostID)
			return true
		})
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}

	case "set_pin":
		hostID := strings.TrimSpace(in.HostID)
		if !isValidPrefKey(hostID) || in.Pinned == nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "hostId and pinned are required")
		}
		want := *in.Pinned
		snapshot, version, changed, err = p.mutateUIPrefs(ctx, host, func(cur *sshUIPrefs) bool {
			return setPrefKey(&cur.PinnedHostIDs, hostID, want)
		})
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}

	case "set_group_collapsed":
		groupKey := strings.TrimSpace(in.GroupKey)
		if !isValidPrefKey(groupKey) || in.Collapsed == nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "groupKey and collapsed are required")
		}
		want := *in.Collapsed
		snapshot, version, changed, err = p.mutateUIPrefs(ctx, host, func(cur *sshUIPrefs) bool {
			return setPrefKey(&cur.CollapsedGroups, groupKey, want)
		})
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}

	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported ssh.ui_prefs op")
	}

	if changed {
		p.broadcastUIPrefs(ctx, host, snapshot, version)
	}
	return encodeUIPrefsResponse(snapshot, version)
}

func (p *sshPlugin) mutateUIPrefs(
	ctx context.Context,
	host *pluginsdk.Host,
	mutate func(*sshUIPrefs) bool,
) (sshUIPrefs, uint64, bool, error) {
	p.uiPrefsMu.Lock()
	defer p.uiPrefsMu.Unlock()

	prev, err := p.ensureUIPrefsLoadedLocked(ctx, host)
	if err != nil {
		return sshUIPrefs{}, 0, false, err
	}
	next := cloneUIPrefs(prev)
	if !mutate(&next) {
		return prev, p.uiPrefsVer, false, nil
	}
	next = normalizeUIPrefs(next)
	if err := host.Store().Set(ctx, uiPrefsKVKey, next); err != nil {
		return prev, p.uiPrefsVer, false, err
	}
	p.uiPrefs = next
	p.uiPrefsLoaded = true
	p.uiPrefsVer++
	return cloneUIPrefs(next), p.uiPrefsVer, true, nil
}

func (p *sshPlugin) prunePinnedHost(ctx context.Context, host *pluginsdk.Host, hostID string) {
	hid := strings.TrimSpace(hostID)
	if hid == "" || host == nil {
		return
	}
	snapshot, version, changed, err := p.mutateUIPrefs(ctx, host, func(cur *sshUIPrefs) bool {
		return setPrefKey(&cur.PinnedHostIDs, hid, false)
	})
	if err == nil && changed {
		p.broadcastUIPrefs(ctx, host, snapshot, version)
	}
}

func (p *sshPlugin) broadcastUIPrefs(ctx context.Context, host *pluginsdk.Host, prefs sshUIPrefs, version uint64) {
	// 广播失败不回滚已落盘的 KV 偏好，前端下次挂载仍可从权威 KV 拉回一致状态。
	_ = p.publishTerminalEvent(ctx, host, eventUIPrefsUpdated, sshUIPrefsResponse{
		Version:         version,
		PinnedHostIDs:   prefs.PinnedHostIDs,
		CollapsedGroups: prefs.CollapsedGroups,
	})
}

func encodeUIPrefsResponse(prefs sshUIPrefs, version uint64) (pluginapi.UIRPCResponse, error) {
	raw, err := json.Marshal(sshUIPrefsResponse{
		Version:         version,
		PinnedHostIDs:   prefs.PinnedHostIDs,
		CollapsedGroups: prefs.CollapsedGroups,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}

func setPrefKey(list *[]string, key string, present bool) bool {
	idx := slices.Index(*list, key)
	if present {
		if idx >= 0 {
			return false
		}
		*list = append(*list, key)
		return true
	}
	if idx < 0 {
		return false
	}
	*list = slices.Delete(*list, idx, idx+1)
	return true
}

func isValidPrefKey(s string) bool {
	// 允许最多 260 个字符（对应宿主 256 字符分组名上限 + "grp-" 前缀），避免长中文分组名按字节误拒。
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 260 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func normalizeUIPrefs(in sshUIPrefs) sshUIPrefs {
	return sshUIPrefs{
		PinnedHostIDs:   normalizePrefKeys(in.PinnedHostIDs, maxPinnedHosts),
		CollapsedGroups: normalizePrefKeys(in.CollapsedGroups, maxCollapsedGroups),
	}
}

func normalizePrefKeys(vals []string, maxLen int) []string {
	out := make([]string, 0, min(len(vals), maxLen))
	seen := make(map[string]bool, len(vals))
	for _, raw := range vals {
		key := strings.TrimSpace(raw)
		if !isValidPrefKey(key) || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
		if len(out) >= maxLen {
			break
		}
	}
	return out
}

func cloneUIPrefs(in sshUIPrefs) sshUIPrefs {
	norm := normalizeUIPrefs(in)
	return sshUIPrefs{
		PinnedHostIDs:   slices.Clone(norm.PinnedHostIDs),
		CollapsedGroups: slices.Clone(norm.CollapsedGroups),
	}
}
