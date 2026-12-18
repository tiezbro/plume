// bookmarks_rpc.go 实现 plume.browser 私有的书签 KV 存储（CapStoreRead/CapStoreWrite）
// 与 browser.bookmarks 私有 ui.rpc 处理器，供浏览器面板与设置页读写书签并实时广播同步。
package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	rpcMethodBrowserBookmarks    = "browser.bookmarks"
	eventSurfaceBookmarksUpdated = "browser.bookmarks_updated"
	bookmarksKVKey               = "browser.bookmarks.v1"
	maxBrowserBookmarks          = 200
)

type browserBookmark struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

type browserBookmarksRequest struct {
	Op          string           `json:"op"`
	Bookmark    *browserBookmark `json:"bookmark,omitempty"`
	BookmarkKey string           `json:"bookmarkKey,omitempty"`
}

type browserBookmarksResponse struct {
	Version   uint64            `json:"version,omitempty"`
	Bookmarks []browserBookmark `json:"bookmarks"`
}

func (p *browserPlugin) handleBrowserBookmarksRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	in, err := decodeBrowserBookmarksRequest(req.Args)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	var (
		list []browserBookmark
		ver  uint64
	)
	switch in.Op {
	case "list":
		list, ver, err = p.listBookmarks(ctx, host)
	case "add":
		if in.Bookmark == nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "add requires bookmark")
		}
		list, ver, err = p.addBookmark(ctx, host, in.Bookmark.ID, in.Bookmark.Title, in.Bookmark.URL)
	case "remove":
		list, ver, err = p.removeBookmark(ctx, host, in.BookmarkKey)
	case "toggle":
		if in.Bookmark == nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "toggle requires bookmark")
		}
		list, ver, err = p.toggleBookmark(ctx, host, in.Bookmark.Title, in.Bookmark.URL)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported browser.bookmarks op")
	}
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return encodeBrowserBookmarksResponse(list, ver)
}

func decodeBrowserBookmarksRequest(raw json.RawMessage) (browserBookmarksRequest, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return browserBookmarksRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "browser.bookmarks requires JSON args")
	}
	var in browserBookmarksRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return browserBookmarksRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid browser.bookmarks args: "+err.Error())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return browserBookmarksRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected trailing data in browser.bookmarks args")
	}

	in.Op = strings.TrimSpace(in.Op)
	in.BookmarkKey = strings.TrimSpace(in.BookmarkKey)
	switch in.Op {
	case "list":
		return in, nil
	case "add", "toggle":
		if in.Bookmark == nil {
			return browserBookmarksRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, in.Op+" requires bookmark")
		}
		bm := *in.Bookmark
		bm.ID = strings.TrimSpace(bm.ID)
		bm.URL = strings.TrimSpace(bm.URL)
		if !pluginapi.IsSafeHTTPURL(bm.URL) {
			return browserBookmarksRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bookmark requires valid http/https URL")
		}
		// 保留空标题透传至 addBookmark，避免对已存在 URL 补加时用 URL 覆写用户自定义标题。
		bm.Title = sanitizeSingleLine(bm.Title, pluginapi.MaxViewShortTextRunes)
		in.Bookmark = &bm
		return in, nil
	case "remove":
		if in.BookmarkKey == "" || len(in.BookmarkKey) > pluginapi.MaxViewURLLen {
			return browserBookmarksRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "remove requires non-empty bookmarkKey")
		}
		return in, nil
	default:
		return browserBookmarksRequest{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported browser.bookmarks op")
	}
}

func (p *browserPlugin) preloadBookmarks(ctx context.Context, host *pluginsdk.Host) {
	// 启动预热尽力恢复缓存；若宿主尚未就绪会在后续 RPC 重试。
	_, _, _ = p.listBookmarks(ctx, host)
}

func (p *browserPlugin) listBookmarks(ctx context.Context, host *pluginsdk.Host) ([]browserBookmark, uint64, error) {
	p.bookmarksMu.Lock()
	defer p.bookmarksMu.Unlock()
	if err := p.ensureBookmarksLoadedLocked(ctx, host); err != nil {
		return nil, 0, err
	}
	return cloneBookmarks(p.bookmarks), p.bookmarksVer, nil
}

func (p *browserPlugin) addBookmark(ctx context.Context, host *pluginsdk.Host, id, title, rawURL string) ([]browserBookmark, uint64, error) {
	u := strings.TrimSpace(rawURL)
	if !pluginapi.IsSafeHTTPURL(u) {
		return nil, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bookmark requires valid http/https URL")
	}
	rawTitle := sanitizeSingleLine(title, pluginapi.MaxViewShortTextRunes)
	cleanTitle := firstNonEmpty(rawTitle, u)
	cleanID := strings.TrimSpace(id)

	next, ver, err := p.mutateBookmarks(ctx, host, func(cur []browserBookmark) ([]browserBookmark, error) {
		for i := range cur {
			if strings.EqualFold(cur[i].URL, u) {
				if rawTitle != "" {
					cur[i].Title = rawTitle
				}
				return cur, nil
			}
		}
		if len(cur) >= maxBrowserBookmarks {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bookmark limit exceeded")
		}
		if cleanID == "" || hasBookmarkID(cur, cleanID) {
			cleanID = nextBookmarkID(cur)
		}
		return append(cur, browserBookmark{ID: cleanID, Title: cleanTitle, URL: u}), nil
	})
	if err != nil {
		return nil, 0, err
	}
	p.broadcastBookmarksUpdated(ctx, host, next, ver)
	return next, ver, nil
}

func (p *browserPlugin) removeBookmark(ctx context.Context, host *pluginsdk.Host, idOrURL string) ([]browserBookmark, uint64, error) {
	key := strings.TrimSpace(idOrURL)
	if key == "" {
		return nil, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "remove requires non-empty bookmarkKey")
	}
	next, ver, err := p.mutateBookmarks(ctx, host, func(cur []browserBookmark) ([]browserBookmark, error) {
		kept := make([]browserBookmark, 0, len(cur))
		for _, bm := range cur {
			if bm.ID == key || strings.EqualFold(bm.URL, key) {
				continue
			}
			kept = append(kept, bm)
		}
		return kept, nil
	})
	if err != nil {
		return nil, 0, err
	}
	p.broadcastBookmarksUpdated(ctx, host, next, ver)
	return next, ver, nil
}

func (p *browserPlugin) toggleBookmark(ctx context.Context, host *pluginsdk.Host, title, rawURL string) ([]browserBookmark, uint64, error) {
	u := strings.TrimSpace(rawURL)
	if !pluginapi.IsSafeHTTPURL(u) {
		return nil, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bookmark requires valid http/https URL")
	}
	cleanTitle := sanitizeSingleLine(firstNonEmpty(title, u), pluginapi.MaxViewShortTextRunes)

	next, ver, err := p.mutateBookmarks(ctx, host, func(cur []browserBookmark) ([]browserBookmark, error) {
		for i, bm := range cur {
			if strings.EqualFold(bm.URL, u) {
				return append(cur[:i], cur[i+1:]...), nil
			}
		}
		if len(cur) >= maxBrowserBookmarks {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bookmark limit exceeded")
		}
		return append(cur, browserBookmark{ID: nextBookmarkID(cur), Title: cleanTitle, URL: u}), nil
	})
	if err != nil {
		return nil, 0, err
	}
	p.broadcastBookmarksUpdated(ctx, host, next, ver)
	return next, ver, nil
}

func (p *browserPlugin) mutateBookmarks(
	ctx context.Context,
	host *pluginsdk.Host,
	fn func([]browserBookmark) ([]browserBookmark, error),
) ([]browserBookmark, uint64, error) {
	if host == nil {
		return nil, 0, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	p.bookmarksMu.Lock()
	defer p.bookmarksMu.Unlock()
	if err := p.ensureBookmarksLoadedLocked(ctx, host); err != nil {
		return nil, 0, err
	}
	next, err := fn(cloneBookmarks(p.bookmarks))
	if err != nil {
		return nil, 0, err
	}
	norm := normalizeBrowserBookmarks(next)
	if err := host.Store().Set(ctx, bookmarksKVKey, norm); err != nil {
		return nil, 0, err
	}
	p.bookmarks = norm
	p.bookmarksLoaded = true
	p.bookmarksVer++
	return cloneBookmarks(norm), p.bookmarksVer, nil
}

func (p *browserPlugin) ensureBookmarksLoadedLocked(ctx context.Context, host *pluginsdk.Host) error {
	if p.bookmarksLoaded {
		return nil
	}
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	raw, found, err := host.Store().Get(ctx, bookmarksKVKey)
	if err != nil {
		return err
	}
	var loaded []browserBookmark
	if found && len(bytes.TrimSpace(raw)) > 0 {
		// 书签 KV 损坏时直接报错阻断后续写入，防止下次增删静默覆盖清空全部历史书签。
		if err := json.Unmarshal(raw, &loaded); err != nil {
			return pluginapi.NewError(pluginapi.CodeInvalidResult, fmt.Sprintf("corrupt bookmarks store: %v", err))
		}
	}
	p.bookmarks = normalizeBrowserBookmarks(loaded)
	p.bookmarksLoaded = true
	return nil
}

func (p *browserPlugin) broadcastBookmarksUpdated(ctx context.Context, host *pluginsdk.Host, list []browserBookmark, version uint64) {
	// 通知失败不影响 KV 落盘结果；已挂载视图在下次聚焦或加载时会拉取权威列表。
	_ = p.publishPanelEvent(ctx, host, eventSurfaceBookmarksUpdated, map[string]any{
		"version":   version,
		"bookmarks": list,
		"refresh":   true,
	})
}

func encodeBrowserBookmarksResponse(list []browserBookmark, version uint64) (pluginapi.UIRPCResponse, error) {
	if list == nil {
		list = []browserBookmark{}
	}
	raw, err := json.Marshal(browserBookmarksResponse{Version: version, Bookmarks: list})
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidResult, "failed to encode browser.bookmarks response")
	}
	return pluginapi.UIRPCResponse{Result: raw}, nil
}

func normalizeBrowserBookmarks(src []browserBookmark) []browserBookmark {
	if len(src) == 0 {
		return []browserBookmark{}
	}
	seenURL := make(map[string]struct{}, len(src))
	seenID := make(map[string]struct{}, len(src))
	out := make([]browserBookmark, 0, min(len(src), maxBrowserBookmarks))
	seq := 1
	for _, bm := range src {
		u := strings.TrimSpace(bm.URL)
		if !pluginapi.IsSafeHTTPURL(u) {
			continue
		}
		key := strings.ToLower(u)
		if _, dup := seenURL[key]; dup {
			continue
		}
		seenURL[key] = struct{}{}
		id := strings.TrimSpace(bm.ID)
		if id == "" || hasSetKey(seenID, id) {
			for {
				cand := fmt.Sprintf("bm-%d", seq)
				seq++
				if !hasSetKey(seenID, cand) {
					id = cand
					break
				}
			}
		}
		seenID[id] = struct{}{}
		title := sanitizeSingleLine(firstNonEmpty(bm.Title, u), pluginapi.MaxViewShortTextRunes)
		out = append(out, browserBookmark{ID: id, Title: title, URL: u})
		if len(out) >= maxBrowserBookmarks {
			break
		}
	}
	return out
}

func cloneBookmarks(src []browserBookmark) []browserBookmark {
	if len(src) == 0 {
		return []browserBookmark{}
	}
	return append([]browserBookmark(nil), src...)
}

func hasBookmarkID(list []browserBookmark, id string) bool {
	for _, bm := range list {
		if bm.ID == id {
			return true
		}
	}
	return false
}

func hasSetKey(m map[string]struct{}, key string) bool {
	_, ok := m[key]
	return ok
}

func nextBookmarkID(list []browserBookmark) string {
	for i := 1; i <= len(list)+maxBrowserBookmarks+1; i++ {
		cand := fmt.Sprintf("bm-%d", i)
		if !hasBookmarkID(list, cand) {
			return cand
		}
	}
	return fmt.Sprintf("bm-%d", len(list)+1)
}
