// icons.go 实现市场远程图标流式下载解码与本地技能/原生插件目录 icon.png / icon.svg 异步加载。
package marketops

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/skills"
)

const maxLocalIconBytes int64 = 1 << 20

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func isSVGIconPayload(nameOrURL string, raw []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, utf8BOM))
	if len(trimmed) == 0 {
		return false
	}
	base, _, _ := strings.Cut(strings.TrimSpace(nameOrURL), "?")
	base, _, _ = strings.Cut(base, "#")
	if strings.HasSuffix(strings.ToLower(base), ".svg") {
		return true
	}
	head := bytes.ToLower(trimmed[:min(len(trimmed), 256)])
	if bytes.HasPrefix(head, []byte("<svg")) {
		return true
	}
	return bytes.HasPrefix(head, []byte("<?xml")) && bytes.Contains(head, []byte("<svg"))
}

func readSafeLocalIconFile(dir, name string) ([]byte, bool) {
	full := filepath.Join(dir, name)
	info, err := os.Lstat(full)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxLocalIconBytes {
		return nil, false
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxLocalIconBytes+1))
	if err != nil || len(raw) == 0 || int64(len(raw)) > maxLocalIconBytes {
		return nil, false
	}
	return raw, true
}

func commitDecodedIcons(s *state.App, attempted []string, decoded map[string]*ui.Bitmap, decodedSVG map[string]*ui.SVG, syncHub func()) {
	if s == nil || s.RT == nil || !s.RT.HasDispatch() || len(attempted) == 0 {
		return
	}
	postUI(s, func() {
		mkt := &s.AgentRuntime.ExtensionsHub.Market
		mkt.EnsureInit()
		for _, k := range attempted {
			delete(mkt.IconsLoading, k)
			if bmp, ok := decoded[k]; ok && bmp != nil {
				mkt.Icons[k] = bmp
				delete(mkt.IconSVGs, k)
				delete(mkt.IconsFailed, k)
			} else if svg, ok := decodedSVG[k]; ok && svg != nil {
				mkt.IconSVGs[k] = svg
				delete(mkt.Icons, k)
				delete(mkt.IconsFailed, k)
			} else {
				mkt.IconsFailed[k] = true
			}
		}
		if syncHub != nil {
			syncHub()
		}
		notifyAppSignals(s)
	})
}

type decodedIconItem struct {
	url string
	bmp *ui.Bitmap
	svg *ui.SVG
}

// EnsureMissingIconsAsync 按当前标签优先流式拉取并解码缺失的市场远程图标，完成后通过 syncHub 递增 HubSignals.Rev。
func EnsureMissingIconsAsync(s *state.App, entries []coremarket.Entry, syncHub func()) {
	if s == nil || s.RT == nil || !s.RT.HasDispatch() || s.RT.Ext.MarketClient == nil || len(entries) == 0 {
		return
	}
	mkt := &s.AgentRuntime.ExtensionsHub.Market
	mkt.EnsureInit()
	wantKind := coremarket.KindPlugin
	switch s.AgentRuntime.ExtensionsHub.ActiveTab {
	case stateext.TabSkills:
		wantKind = coremarket.KindSkill
	case stateext.TabConnectors:
		wantKind = coremarket.KindConnector
	}
	var primary, rest []coremarket.Entry
	for _, e := range entries {
		u := strings.TrimSpace(e.IconURL)
		if u == "" || mkt.Icons[u] != nil || mkt.IconSVGs[u] != nil || mkt.IconsLoading[u] || mkt.IconsFailed[u] {
			continue
		}
		mkt.IconsLoading[u] = true
		if e.Kind == wantKind {
			primary = append(primary, e)
		} else {
			rest = append(rest, e)
		}
	}
	missing := append(primary, rest...)
	if len(missing) == 0 {
		return
	}
	client, pctx := s.RT.Ext.MarketClient, lifeCtxOrBg(s)
	ch := make(chan decodedIconItem, 16)
	spawnBG(s, func() {
		defer close(ch)
		client.FetchIconsStream(pctx, missing, func(u string, raw []byte) {
			if isSVGIconPayload(u, raw) {
				if svg, err := ui.ParseSVG(raw); err == nil && svg != nil {
					ch <- decodedIconItem{url: u, svg: svg}
				}
				return
			}
			bmp, err := ui.DecodeBitmap(raw)
			if err != nil || bmp == nil {
				return
			}
			ch <- decodedIconItem{url: u, bmp: bmp}
		})
	})
	spawnBG(s, func() {
		batch := make(map[string]*ui.Bitmap, 8)
		batchSVG := make(map[string]*ui.SVG, 8)
		succeeded := make(map[string]bool, len(missing))
		flush := func() {
			total := len(batch) + len(batchSVG)
			if total == 0 {
				return
			}
			out, outSVG := batch, batchSVG
			batch = make(map[string]*ui.Bitmap, 8)
			batchSVG = make(map[string]*ui.SVG, 8)
			keys := make([]string, 0, total)
			for k := range out {
				keys = append(keys, k)
			}
			for k := range outSVG {
				keys = append(keys, k)
			}
			commitDecodedIcons(s, keys, out, outSVG, syncHub)
		}
		for item := range ch {
			if item.bmp != nil {
				batch[item.url] = item.bmp
				succeeded[item.url] = true
			} else if item.svg != nil {
				batchSVG[item.url] = item.svg
				succeeded[item.url] = true
			}
			if len(batch)+len(batchSVG) >= 6 {
				flush()
			}
		}
		flush()
		var failed []string
		for _, e := range missing {
			u := strings.TrimSpace(e.IconURL)
			if !succeeded[u] {
				failed = append(failed, u)
			}
		}
		commitDecodedIcons(s, failed, nil, nil, syncHub)
	})
}

// LoadLocalBundleIconsAsync 异步读取本地技能与原生插件目录下的 icon.png（缺省时回退 icon.svg），完成后通过 syncHub 刷新界面。
func LoadLocalBundleIconsAsync(s *state.App, skillRes skills.SkillLoadResult, pluginSources []coremarket.ResolvedPluginSource, syncHub func()) {
	if s == nil || s.RT == nil || !s.RT.HasDispatch() {
		return
	}
	mkt := &s.AgentRuntime.ExtensionsHub.Market
	mkt.EnsureInit()
	var missing []string
	seen := map[string]bool{}
	collect := func(root string) {
		if strings.TrimSpace(root) == "" {
			return
		}
		clean := filepath.Clean(root)
		key := "file:" + clean
		if seen[clean] || mkt.Icons[key] != nil || mkt.IconSVGs[key] != nil || mkt.IconsLoading[key] || mkt.IconsFailed[key] {
			return
		}
		seen[clean] = true
		mkt.IconsLoading[key] = true
		missing = append(missing, clean)
	}
	for _, sk := range skillRes.Skills {
		if sk.Plugin != nil {
			collect(sk.Plugin.Root)
		}
		if strings.TrimSpace(sk.Path) != "" {
			collect(filepath.Dir(sk.Path))
		}
	}
	for _, src := range pluginSources {
		collect(src.Dir)
	}
	if len(missing) == 0 {
		return
	}
	spawnBG(s, func() {
		decoded := make(map[string]*ui.Bitmap, len(missing))
		decodedSVG := make(map[string]*ui.SVG, len(missing))
		keys := make([]string, 0, len(missing))
		for _, root := range missing {
			key := "file:" + root
			keys = append(keys, key)
			if raw, ok := readSafeLocalIconFile(root, "icon.png"); ok {
				if bmp, err := ui.DecodeBitmap(raw); err == nil && bmp != nil {
					decoded[key] = bmp
					continue
				}
			}
			if raw, ok := readSafeLocalIconFile(root, "icon.svg"); ok {
				if svg, err := ui.ParseSVG(raw); err == nil && svg != nil {
					decodedSVG[key] = svg
				}
			}
		}
		commitDecodedIcons(s, keys, decoded, decodedSVG, syncHub)
	})
}
