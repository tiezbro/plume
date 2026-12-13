// market_resource.go 实现只读 plugin://<name>[/<relPath>] 资源协议处理器，
// 按优先级安全列出已安装插件并读取插件目录内的只读文件，严格防路径穿越与软链逃逸。
package market

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"plume/internal/core/workspace/resources"
)

const maxPluginResourceBytes int64 = 512 * 1024

// NewPluginResourceHandler 返回只读的 plugin:// 资源处理器，支持列出已安装插件与读取其目录内文本文件。
func NewPluginResourceHandler(dataDir string, envPathsFn func() string) resources.Handler {
	getEnv := func() string {
		if envPathsFn != nil {
			return envPathsFn()
		}
		return os.Getenv("PLUME_PLUGIN_PATHS")
	}
	return resources.ReadOnly(&resources.FuncHandler{
		SchemeName: resources.SchemePlugin,
		Desc:       "只读访问已安装插件说明正文（plugin://<name>）、目录列表（plugin://<name>/）与子文件（plugin://<name>/<path>）",
		ListFn: func(_ context.Context, _ resources.Scope) ([]resources.Entry, error) {
			sources := ResolvePluginSources(dataDir, getEnv(), nil, DefaultHostSDKVersion)
			out := make([]resources.Entry, 0, len(sources))
			for _, src := range sources {
				if src.Dir == "" {
					continue
				}
				desc := fmt.Sprintf("来源：%s", src.Origin)
				if src.SDKCompat.Notice != "" {
					desc += " · " + src.SDKCompat.Notice
				}
				out = append(out, resources.Entry{
					Value:       "plugin://" + src.ID,
					Description: desc,
				})
			}
			return out, nil
		},
		ResolveFn: func(_ context.Context, parsed resources.ParsedURL, _ resources.Scope) (resources.Resource, error) {
			if len(parsed.Segments) == 0 {
				return resources.Resource{}, resources.ErrInvalidURL
			}
			pluginID := parsed.Segments[0]
			sources := ResolvePluginSources(dataDir, getEnv(), nil, DefaultHostSDKVersion)
			var matched *ResolvedPluginSource
			for i := range sources {
				if sources[i].ID == pluginID {
					matched = &sources[i]
					break
				}
			}
			if matched == nil || matched.Dir == "" {
				return resources.Resource{}, resources.ErrNotFound
			}
			isDirQuery := strings.HasSuffix(parsed.Path, "/")
			if len(parsed.Segments) == 1 {
				if isDirQuery {
					return listPluginDirResource(matched.ID, matched.Dir, "")
				}
				return readPluginDefaultReadmeResource(matched.ID, matched.Dir)
			}
			relPath := strings.Join(parsed.Segments[1:], "/")
			if isDirQuery {
				return listPluginDirResource(matched.ID, matched.Dir, relPath)
			}
			return readPluginSubfileResource(matched.ID, matched.Dir, relPath)
		},
	})
}

func readPluginDefaultReadmeResource(pluginID, root string) (resources.Resource, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return resources.Resource{}, resources.ErrNotFound
	}
	readmeName := ""
	for _, de := range entries {
		if de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		if de.Name() == "README.md" {
			readmeName = de.Name()
			break
		}
		if readmeName == "" && strings.EqualFold(de.Name(), "README.md") {
			readmeName = de.Name()
		}
	}
	if readmeName == "" {
		return listPluginDirResource(pluginID, root, "")
	}
	res, err := readPluginSubfileResource(pluginID, root, readmeName)
	if err != nil {
		return resources.Resource{}, err
	}
	res.URL = "plugin://" + pluginID
	res.ContentType = "text/markdown"
	res.Label = "插件 " + pluginID + " 说明"
	return res, nil
}

func listPluginDirResource(pluginID, root, relDir string) (resources.Resource, error) {
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return resources.Resource{}, resources.ErrNotFound
	}
	targetDir := rootReal
	cleanRel := ""
	if relDir != "" {
		if strings.ContainsRune(relDir, '\x00') {
			return resources.Resource{}, resources.ErrInvalidURL
		}
		targetDir = filepath.Clean(filepath.Join(rootReal, filepath.FromSlash(relDir)))
		rel, rErr := filepath.Rel(rootReal, targetDir)
		if rErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return resources.Resource{}, resources.ErrInvalidURL
		}
		linfo, sErr := os.Lstat(targetDir)
		if sErr != nil || !linfo.IsDir() || linfo.Mode()&os.ModeSymlink != 0 {
			return resources.Resource{}, resources.ErrNotFound
		}
		cleanRel = filepath.ToSlash(rel)
	}
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		return resources.Resource{}, resources.ErrNotFound
	}
	prefix := "plugin://" + pluginID + "/"
	if cleanRel != "" && cleanRel != "." {
		prefix += cleanRel + "/"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", prefix)
	for _, de := range entries {
		name := de.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if de.IsDir() {
			fmt.Fprintf(&b, "- %s%s/\n", prefix, name)
		} else {
			fmt.Fprintf(&b, "- %s%s\n", prefix, name)
		}
	}
	return resources.Resource{
		URL:         prefix,
		Content:     b.String(),
		ContentType: "text/markdown",
		Label:       "插件 " + pluginID,
		Origin:      resources.OriginPlugin(pluginID),
	}, nil
}

func readPluginSubfileResource(pluginID, root, relPath string) (resources.Resource, error) {
	if strings.ContainsRune(relPath, '\x00') {
		return resources.Resource{}, resources.ErrInvalidURL
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return resources.Resource{}, resources.ErrNotFound
	}
	clean := filepath.Clean(filepath.Join(rootReal, filepath.FromSlash(relPath)))
	rel, err := filepath.Rel(rootReal, clean)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return resources.Resource{}, resources.ErrInvalidURL
	}
	linfo, err := os.Lstat(clean)
	if err != nil || !linfo.Mode().IsRegular() || linfo.Mode()&os.ModeSymlink != 0 {
		return resources.Resource{}, resources.ErrNotFound
	}
	targetReal, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return resources.Resource{}, resources.ErrNotFound
	}
	if r2, err := filepath.Rel(rootReal, targetReal); err != nil || r2 == ".." || strings.HasPrefix(r2, ".."+string(filepath.Separator)) {
		return resources.Resource{}, resources.ErrInvalidURL
	}
	f, err := os.Open(targetReal)
	if err != nil {
		return resources.Resource{}, resources.ErrNotFound
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxPluginResourceBytes+1))
	if err != nil {
		return resources.Resource{}, err
	}
	content := string(raw)
	if int64(len(raw)) > maxPluginResourceBytes {
		cut := trimIncompleteUTF8Tail(raw[:maxPluginResourceBytes])
		content = string(cut) + "\n[… 资源超过 512 KiB 已截断 …]"
	}
	return resources.Resource{
		URL:         "plugin://" + pluginID + "/" + filepath.ToSlash(rel),
		Content:     content,
		ContentType: "text/plain",
		Label:       pluginID + "/" + filepath.ToSlash(rel),
		Origin:      resources.OriginPlugin(pluginID),
	}, nil
}

// trimIncompleteUTF8Tail 仅检查截断边界末尾至多 3 字节，O(1) 剥离被腰斩的多字节 UTF-8 残片，
// 绝不对大块数据循环扫描 utf8.Valid（避免 O(N²) CPU DoS 与误删中间内容）。
func trimIncompleteUTF8Tail(b []byte) []byte {
	n := len(b)
	if n == 0 {
		return b
	}
	start := n - 1
	for i := 0; i < utf8.UTFMax-1 && start > 0 && (b[start]&0xC0) == 0x80; i++ {
		start--
	}
	r, size := utf8.DecodeRune(b[start:])
	if r == utf8.RuneError && size == 1 && !utf8.FullRune(b[start:]) {
		return b[:start]
	}
	return b
}
