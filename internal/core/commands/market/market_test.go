package market

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func buildTarGz(t *testing.T, files map[string]string, symlinks map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		raw := []byte(content)
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeReg,
			Mode:     0o600,
			Size:     int64(len(raw)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(raw); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range symlinks {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeSymlink,
			Linkname: target,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Of(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestAllowedURLPolicy(t *testing.T) {
	if DefaultCatalogURL != "https://wjiaaa.github.io/plume-plugins/registry-v2.json" {
		t.Fatalf("DefaultCatalogURL 应指向全新 v2 索引，got=%q", DefaultCatalogURL)
	}
	if DefaultHostSDKVersion != "2.2.0" {
		t.Fatalf("DefaultHostSDKVersion 应与当前宿主 v2.2 契约对齐为 2.2.0，got=%q", DefaultHostSDKVersion)
	}
	sdkDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sdkDir, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdkDir, "dist", "build.json"), []byte(`{"sdkVersion":"2.2.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if compat := CheckSDKCompat(sdkDir, DefaultHostSDKVersion); compat.Status != SDKCompatMatch || compat.Notice != "" {
		t.Fatalf("2.2.0 插件应与默认宿主 SDK 完全匹配且无误报提示，got=%+v", compat)
	}
	for _, okURL := range []string{
		DefaultCatalogURL,
		"http://127.0.0.1:8080/registry-v2.json",
		"http://localhost:9000/a.tgz",
		"http://[::1]:9000/a.tgz",
	} {
		if _, err := AllowedURL(okURL); err != nil {
			t.Fatalf("应放行合法地址 %q: %v", okURL, err)
		}
	}
	for _, badURL := range []string{
		"http://example.com/registry-v2.json",
		"file:///etc/passwd",
		"ftp://127.0.0.1/a.tgz",
		"",
	} {
		if _, err := AllowedURL(badURL); err == nil {
			t.Fatalf("应拒绝非法地址 %q", badURL)
		}
	}
}

func TestTargetPlatformUsesGoStandardKey(t *testing.T) {
	got := TargetPlatform()
	want := runtime.GOOS + "-" + runtime.GOARCH
	if got != want {
		t.Fatalf("TargetPlatform 应直接返回标准 Go 平台键 %q，got=%q", want, got)
	}
	for _, legacy := range []string{"win32", "x64", "ia32"} {
		if strings.Contains(got, legacy) {
			t.Fatalf("TargetPlatform 不应包含旧 Electron 平台标识 %q，got=%q", legacy, got)
		}
	}
}

func TestFetchCatalogCacheStaleFallbackAndInstallSkillConnector(t *testing.T) {
	skillPkg := buildTarGz(t, map[string]string{
		"skills/design-audit/SKILL.md": "---\nname: design-audit\ndescription: Audit UI layouts and compare against design specifications thoroughly.\n---\n# Body\n",
	}, nil)
	connPkg := buildTarGz(t, map[string]string{
		".mcp.json": `{"mcpServers":{"github":{"command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{"GITHUB_TOKEN":"${GITHUB_TOKEN}"}}}}`,
	}, nil)
	nativePluginPkg := buildTarGz(t, map[string]string{
		"manifest.json": `{"id":"native-demo","manifestVersion":2,"version":"0.1.0"}`,
	}, nil)
	nodePluginPkg := buildTarGz(t, map[string]string{
		"manifest.json": `{"id":"node-demo","manifestVersion":2,"version":"0.2.0"}`,
	}, nil)

	var failIndex atomic.Bool
	var indexHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry-v2.json":
			indexHits.Add(1)
			if failIndex.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			doc := map[string]any{
				"registryVersion": 2,
				"entries": []map[string]any{
					{
						"id":          "design-pack",
						"name":        "设计合集",
						"description": "高质量设计评审与检查技能",
						"kind":        "skill",
						"version":     "1.2.0",
						"author":      "Plume",
						"category":    "效率",
						"skillsCount": 1,
						"readme":      "assets/design-pack/README.md",
						"builds": map[string]any{
							"any": map[string]any{"path": "pkgs/design-pack.tgz", "sha256": sha256Of(skillPkg), "size": len(skillPkg)},
						},
					},
					{
						"id":          "github-mcp",
						"name":        "GitHub 连接器",
						"description": "连接 GitHub 仓库与议题",
						"kind":        "connector",
						"version":     "2.0.0",
						"author":      "Plume",
						"category":    "开发",
						"builds": map[string]any{
							"any": map[string]any{"path": "pkgs/github-mcp.tgz", "sha256": sha256Of(connPkg), "size": len(connPkg)},
						},
					},
					{
						"id":              "native-demo",
						"name":            "原生演示插件",
						"description":     "v2 原生二进制插件示例",
						"kind":            "plugin",
						"version":         "0.1.0",
						"author":          "Plume",
						"runtime":         "native-bin",
						"protocolVersion": 2,
						"permissions":     []string{"fs.read", "net.http"},
						"builds": map[string]any{
							"darwin-arm64": map[string]any{"path": "pkgs/native-demo.tgz", "sha256": sha256Of(nativePluginPkg), "size": len(nativePluginPkg)},
						},
					},
					{
						"id":              "node-demo",
						"name":            "Node 跨平台插件",
						"description":     "v2 Node 运行时插件示例",
						"kind":            "plugin",
						"version":         "0.2.0",
						"author":          "Plume",
						"runtime":         "node",
						"protocolVersion": 2,
						"permissions":     []string{"workspace.read"},
						"builds": map[string]any{
							"any": map[string]any{"path": "pkgs/node-demo.tgz", "sha256": sha256Of(nodePluginPkg), "size": len(nodePluginPkg)},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(doc)
		case "/assets/design-pack/README.md":
			_, _ = w.Write([]byte("# 设计合集\n\n内含设计审阅技能。"))
		case "/pkgs/design-pack.tgz":
			_, _ = w.Write(skillPkg)
		case "/pkgs/github-mcp.tgz":
			_, _ = w.Write(connPkg)
		case "/pkgs/native-demo.tgz":
			_, _ = w.Write(nativePluginPkg)
		case "/pkgs/node-demo.tgz":
			_, _ = w.Write(nodePluginPkg)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	client := NewClient(ClientOptions{
		CatalogURL: srv.URL + "/registry-v2.json",
		Target:     "darwin-arm64",
		Clock:      func() time.Time { return now },
	})

	snap, err := client.FetchCatalog(context.Background(), false)
	if err != nil {
		t.Fatalf("首次拉取目录失败：%v", err)
	}
	if len(snap.Entries) != 4 {
		t.Fatalf("期望 4 条 v2 目录记录（含 any 跨平台构建），got=%d", len(snap.Entries))
	}

	// 5 分钟缓存命中不应重复请求。
	if _, err := client.FetchCatalog(context.Background(), false); err != nil {
		t.Fatalf("缓存读取失败：%v", err)
	}
	if indexHits.Load() != 1 {
		t.Fatalf("5 分钟内不应重复请求远端索引，hits=%d", indexHits.Load())
	}

	// 断网强刷时必须保留上次已加载条目。
	failIndex.Store(true)
	stale, err := client.FetchCatalog(context.Background(), true)
	if err == nil {
		t.Fatal("502 时应返回错误")
	}
	if len(stale.Entries) != 4 || stale.CatalogError == "" {
		t.Fatalf("失败时应保旧并记录 CatalogError：entries=%d err=%q", len(stale.Entries), stale.CatalogError)
	}

	// README 拉取与缓存。
	skillEntry, _ := snap.FindEntry("design-pack")
	readme, err := client.FetchReadme(context.Background(), skillEntry)
	if err != nil || !strings.Contains(readme, "设计审阅技能") {
		t.Fatalf("README 读取失败：err=%v text=%q", err, readme)
	}

	// 1. 安装技能合集并导出 SkillPluginBundles。
	st := NewStore(t.TempDir())
	resSkill, err := st.Install(context.Background(), client, skillEntry)
	if err != nil {
		t.Fatalf("安装技能合集失败：%v", err)
	}
	if _, err := os.Stat(filepath.Join(resSkill.Item.Dir, "skills", "design-audit", "SKILL.md")); err != nil {
		t.Fatalf("技能合集 SKILL.md 未解包落盘：%v", err)
	}
	if bundles := st.SkillPluginBundles(); len(bundles) != 1 || bundles[0].ID != "market:design-pack" {
		t.Fatalf("SkillPluginBundles 导出异常：%+v", bundles)
	}

	// 2. 安装连接器并解析出 MCP ServerConfig。
	connEntry, _ := snap.FindEntry("github-mcp")
	resConn, err := st.Install(context.Background(), client, connEntry)
	if err != nil {
		t.Fatalf("安装连接器失败：%v", err)
	}
	if len(resConn.MCPServers) != 1 || resConn.MCPServers[0].Name != "github" {
		t.Fatalf("连接器解析异常：%+v", resConn.MCPServers)
	}

	// 3. 原生二进制与 Node v2 插件均可直装解包至 <DataDir>/plugins/<id>，并完整保留元数据字段。
	pluginEntry, ok := snap.FindEntry("native-demo")
	if !ok || pluginEntry.Runtime != RuntimeNativeBin || pluginEntry.ProtocolVersion != ProtocolVersionV2 || len(pluginEntry.Permissions) != 2 {
		t.Fatalf("native-demo v2 元数据解析异常：ok=%v entry=%+v", ok, pluginEntry)
	}
	if resPlug, err := st.Install(context.Background(), client, pluginEntry); err != nil || resPlug.Item.Kind != KindPlugin {
		t.Fatalf("原生插件应正常安装至 plugins/<id>，err=%v res=%+v", err, resPlug)
	}
	nodeEntry, ok := snap.FindEntry("node-demo")
	if !ok || nodeEntry.Runtime != RuntimeNode || nodeEntry.ProtocolVersion != ProtocolVersionV2 || len(nodeEntry.Permissions) != 1 || nodeEntry.Permissions[0] != "workspace.read" {
		t.Fatalf("node-demo v2 元数据解析异常：ok=%v entry=%+v", ok, nodeEntry)
	}
	if resNode, err := st.Install(context.Background(), client, nodeEntry); err != nil || resNode.Item.Kind != KindPlugin {
		t.Fatalf("Node v2 插件应正常安装至 plugins/<id>，err=%v res=%+v", err, resNode)
	}

	// 4. 卸载技能合集清理磁盘与登记。
	if _, err := st.Uninstall("design-pack"); err != nil {
		t.Fatalf("卸载技能合集失败：%v", err)
	}
	if len(st.SkillPluginBundles()) != 0 {
		t.Fatal("卸载后 SkillPluginBundles 应清空")
	}
}

func TestParseCatalogV2StrictRejectsLegacyAndSelectsBuild(t *testing.T) {
	base, err := url.Parse(DefaultCatalogURL)
	if err != nil {
		t.Fatal(err)
	}
	validSHA := strings.Repeat("a", 64)

	// 1. 旧版无 registryVersion 的 Electron marketplace.json 必须明确报错拒绝。
	legacyRaw, _ := json.Marshal(map[string]any{
		"plugins": []map[string]any{{
			"name":    "legacy-demo",
			"kind":    "plugin",
			"version": "1.0.0",
			"builds": map[string]any{
				"darwin-arm64": map[string]any{"path": "pkgs/old.tgz", "sha256": validSHA, "size": 128},
			},
		}},
	})
	if _, err := parseCatalogJSON(legacyRaw, base, "darwin-arm64"); err == nil || !strings.Contains(err.Error(), "registryVersion") {
		t.Fatalf("无 registryVersion 的旧 Electron 索引必须明确拒绝，got=%v", err)
	}

	// 2. 非 v2 版本号或缺失 entries 字段的索引必须明确报错拒绝。
	for _, raw := range []string{
		`{"registryVersion":1,"entries":[]}`,
		`{"registryVersion":3,"entries":[]}`,
		`{"registryVersion":2,"plugins":[]}`,
	} {
		if _, err := parseCatalogJSON([]byte(raw), base, "darwin-arm64"); err == nil {
			t.Fatalf("非法 v2 索引头必须拒绝：%s", raw)
		}
	}

	// 3. v2 索引内严格校验 builds[target] > builds["any"] 优先级、runtime、protocolVersion、路径安全与 SSRF。
	doc, _ := json.Marshal(map[string]any{
		"registryVersion": 2,
		"entries": []map[string]any{
			{
				"id": "prefer-target", "name": "Prefer Target", "kind": "plugin", "version": "1.0.0",
				"runtime": "node", "protocolVersion": 2, "permissions": []string{"fs.read"},
				"builds": map[string]any{
					"windows-amd64": map[string]any{"path": "pkgs/win.tgz", "sha256": validSHA, "size": 100},
					"any":           map[string]any{"path": "pkgs/any.tgz", "sha256": validSHA, "size": 100},
				},
			},
			{
				"id": "fallback-any", "name": "Fallback Any", "kind": "plugin", "version": "1.0.0",
				"runtime": "node", "protocolVersion": 2,
				"builds": map[string]any{
					"any": map[string]any{"path": "pkgs/any.tgz", "sha256": validSHA, "size": 100},
				},
			},
			{
				"id": "legacy-win32", "name": "Legacy Win32", "kind": "plugin", "version": "1.0.0",
				"runtime": "native-bin", "protocolVersion": 2,
				"builds": map[string]any{
					"win32-x64": map[string]any{"path": "pkgs/win32.tgz", "sha256": validSHA, "size": 100},
				},
			},
			{
				"id": "bad-proto", "name": "Bad Proto", "kind": "plugin", "version": "1.0.0",
				"runtime": "node", "protocolVersion": 1,
				"builds": map[string]any{"any": map[string]any{"path": "pkgs/p.tgz", "sha256": validSHA, "size": 100}},
			},
			{
				"id": "bad-runtime", "name": "Bad Runtime", "kind": "plugin", "version": "1.0.0",
				"runtime": "electron", "protocolVersion": 2,
				"builds": map[string]any{"any": map[string]any{"path": "pkgs/r.tgz", "sha256": validSHA, "size": 100}},
			},
			{
				"id": "bad-kind", "name": "Bad Kind", "kind": "theme", "version": "1.0.0",
				"builds": map[string]any{"any": map[string]any{"path": "pkgs/k.tgz", "sha256": validSHA, "size": 100}},
			},
			{
				"id": "bad-trav", "name": "Bad Traversal", "kind": "skill", "version": "1.0.0",
				"builds": map[string]any{"any": map[string]any{"path": "../secret.tgz", "sha256": validSHA, "size": 100}},
			},
			{
				"id": "bad-ssrf-loop", "name": "Bad SSRF Loopback", "kind": "skill", "version": "1.0.0",
				"builds": map[string]any{"any": map[string]any{"path": "http://127.0.0.1:8080/pwn.tgz", "sha256": validSHA, "size": 100}},
			},
			{
				"id": "bad-ssrf-meta", "name": "Bad SSRF Metadata", "kind": "skill", "version": "1.0.0",
				"builds": map[string]any{"any": map[string]any{"path": "https://169.254.169.254/latest/meta-data/", "sha256": validSHA, "size": 100}},
			},
			{
				"id": "bad-sha", "name": "Bad SHA", "kind": "skill", "version": "1.0.0",
				"builds": map[string]any{"any": map[string]any{"path": "pkgs/s.tgz", "sha256": "deadbeef", "size": 100}},
			},
			{
				"id": "bad-size", "name": "Bad Size", "kind": "skill", "version": "1.0.0",
				"builds": map[string]any{"any": map[string]any{"path": "pkgs/z.tgz", "sha256": validSHA, "size": 0}},
			},
			{
				"id": "../unsafe-id", "name": "Unsafe ID", "kind": "skill", "version": "1.0.0",
				"builds": map[string]any{"any": map[string]any{"path": "pkgs/u.tgz", "sha256": validSHA, "size": 100}},
			},
		},
	})
	entries, err := parseCatalogJSON(doc, base, "windows-amd64")
	if err != nil {
		t.Fatalf("合法 v2 索引解析失败：%v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("仅应保留 2 条合法条目，got=%d (%+v)", len(entries), entries)
	}
	if entries[0].ID != "prefer-target" || entries[0].BuildURL != "https://wjiaaa.github.io/plume-plugins/pkgs/win.tgz" {
		t.Fatalf("builds[target] 必须优先于 builds[\"any\"]，got=%+v", entries[0])
	}
	if entries[1].ID != "fallback-any" || entries[1].BuildURL != "https://wjiaaa.github.io/plume-plugins/pkgs/any.tgz" {
		t.Fatalf("缺省平台键时应回退 builds[\"any\"]，got=%+v", entries[1])
	}
}

func TestRejectsLegacyElectronPackageJSONAndUnknownKind(t *testing.T) {
	legacyPkg := buildTarGz(t, map[string]string{
		"package.json": `{"name":"legacy-electron","version":"1.0.0"}`,
	}, nil)
	mismatchPkg := buildTarGz(t, map[string]string{
		"manifest.json": `{"id":"other.plugin","manifestVersion":2,"version":"1.0.0"}`,
	}, nil)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pkgs/legacy.tgz":
			_, _ = w.Write(legacyPkg)
		case "/pkgs/mismatch.tgz":
			_, _ = w.Write(mismatchPkg)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	st := NewStore(dataDir)
	client := NewClient(ClientOptions{CatalogURL: srv.URL + "/registry-v2.json"})

	// 1. 仅含旧 Electron package.json 的插件包必须拒绝。
	_, err := st.Install(context.Background(), client, Entry{
		ID: "legacy-electron", Kind: KindPlugin, Version: "1.0.0",
		Runtime: RuntimeNode, ProtocolVersion: ProtocolVersionV2,
		BuildURL: srv.URL + "/pkgs/legacy.tgz", BuildSHA256: sha256Of(legacyPkg), BuildSize: int64(len(legacyPkg)),
	})
	if err == nil || !strings.Contains(err.Error(), "manifest.json") {
		t.Fatalf("旧 Electron package.json 插件包必须明确拒绝，got=%v", err)
	}

	// 2. manifest.json 内 id 与市场条目不匹配必须拒绝。
	_, err = st.Install(context.Background(), client, Entry{
		ID: "expected.plugin", Kind: KindPlugin, Version: "1.0.0",
		Runtime: RuntimeNativeBin, ProtocolVersion: ProtocolVersionV2,
		BuildURL: srv.URL + "/pkgs/mismatch.tgz", BuildSHA256: sha256Of(mismatchPkg), BuildSize: int64(len(mismatchPkg)),
	})
	if err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("manifest.id 不匹配必须拒绝，got=%v", err)
	}

	// 3. 未知 kind / 非法 protocolVersion / 非法 runtime 必须返回明确格式错误。
	if _, err := st.Install(context.Background(), client, Entry{ID: "x", Kind: Kind("unknown")}); err == nil || !strings.Contains(err.Error(), "unsupported entry kind") {
		t.Fatalf("未知 kind 必须返回明确错误，got=%v", err)
	}
	if _, err := st.Install(context.Background(), client, Entry{ID: "x", Kind: KindPlugin, ProtocolVersion: 1}); err == nil || !strings.Contains(err.Error(), "protocolVersion") {
		t.Fatalf("非 v2 protocolVersion 必须拒绝，got=%v", err)
	}
	if _, err := st.Install(context.Background(), client, Entry{ID: "x", Kind: KindPlugin, Runtime: "electron", ProtocolVersion: 2}); err == nil || !strings.Contains(err.Error(), "runtime") {
		t.Fatalf("非法 runtime 必须拒绝，got=%v", err)
	}

	// 4. 本地安装与来源发现均只认 manifest.json，拒绝仅含 package.json 的旧 Electron 目录。
	legacyLocal := filepath.Join(t.TempDir(), "legacy-electron")
	if err := os.MkdirAll(legacyLocal, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyLocal, "package.json"), []byte(`{"name":"legacy-electron","version":"1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if hasPluginDescriptor(legacyLocal) {
		t.Fatal("hasPluginDescriptor 不应把仅含 package.json 的目录识别为插件")
	}
	if id := detectPluginDirID(legacyLocal); id != "" {
		t.Fatalf("detectPluginDirID 不应读取 package.json 或目录名作为 ID，got=%q", id)
	}
	if _, err := st.InstallLocalPlugin(legacyLocal); err == nil || !strings.Contains(err.Error(), "manifest.json") {
		t.Fatalf("InstallLocalPlugin 必须拒绝仅含 package.json 的旧目录，got=%v", err)
	}

	legacyMarketDir := filepath.Join(dataDir, "plugins", "legacy-electron")
	if err := os.MkdirAll(legacyMarketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyMarketDir, "package.json"), []byte(`{"name":"legacy-electron"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if sources := ResolvePluginSources(dataDir, legacyLocal, nil, DefaultHostSDKVersion); len(sources) != 0 {
		t.Fatalf("ResolvePluginSources 必须忽略仅含 package.json 的旧目录，got=%+v", sources)
	}
}

func TestInstallRejectsChecksumMismatchAndTarTraversalOrSymlink(t *testing.T) {
	traversalPkg := buildTarGz(t, map[string]string{
		"../evil.txt": "pwn",
	}, nil)
	symlinkPkg := buildTarGz(t, nil, map[string]string{
		"skills/link": "/etc/passwd",
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/traversal.tgz":
			_, _ = w.Write(traversalPkg)
		case "/symlink.tgz":
			_, _ = w.Write(symlinkPkg)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(ClientOptions{CatalogURL: srv.URL + "/registry-v2.json"})
	st := NewStore(t.TempDir())

	// SHA-256 篡改必拒。
	_, err := st.Install(context.Background(), client, Entry{
		ID: "bad-hash", Kind: KindSkill, Version: "1.0.0",
		BuildURL: srv.URL + "/traversal.tgz", BuildSHA256: strings.Repeat("0", 64), BuildSize: int64(len(traversalPkg)),
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("SHA-256 不匹配必须拦截，got=%v", err)
	}

	// 路径穿越必拒。
	_, err = st.Install(context.Background(), client, Entry{
		ID: "trav", Kind: KindSkill, Version: "1.0.0",
		BuildURL: srv.URL + "/traversal.tgz", BuildSHA256: sha256Of(traversalPkg), BuildSize: int64(len(traversalPkg)),
	})
	if err == nil || !strings.Contains(err.Error(), "traversal") {
		t.Fatalf("tar 路径穿越必须拦截，got=%v", err)
	}

	// 符号链接逃逸必拒。
	_, err = st.Install(context.Background(), client, Entry{
		ID: "sym", Kind: KindSkill, Version: "1.0.0",
		BuildURL: srv.URL + "/symlink.tgz", BuildSHA256: sha256Of(symlinkPkg), BuildSize: int64(len(symlinkPkg)),
	})
	if err == nil || !strings.Contains(err.Error(), "links are not allowed") {
		t.Fatalf("tar 符号链接必须拦截，got=%v", err)
	}
}

func TestFetchIconsValidatesPNGAndCaches(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.NRGBA{R: 59, G: 130, B: 246, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	validPNG := pngBuf.Bytes()

	var pngHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.png":
			pngHits.Add(1)
			_, _ = w.Write(validPNG)
		case "/bad.png":
			_, _ = w.Write([]byte("not-a-png-header"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(ClientOptions{CatalogURL: srv.URL + "/registry-v2.json"})
	entries := []Entry{
		{ID: "a", IconURL: srv.URL + "/ok.png"},
		{ID: "b", IconURL: srv.URL + "/bad.png"},
		{ID: "c", IconURL: srv.URL + "/missing.png"},
	}
	got := client.FetchIcons(context.Background(), entries)
	if len(got) != 1 || !bytes.Equal(got[srv.URL+"/ok.png"], validPNG) {
		t.Fatalf("应仅返回合法 PNG 图标并丢弃非 PNG/404，got=%d", len(got))
	}
	// 第二次调用应命中内存图标缓存，不再发起网络请求。
	got2 := client.FetchIcons(context.Background(), entries)
	if len(got2) != 1 || pngHits.Load() != 1 {
		t.Fatalf("图标二次读取应命中缓存，hits=%d len=%d", pngHits.Load(), len(got2))
	}
}

func TestSafeHTTPClientAllowsTUNFakeIPForPublicDomainsAndBlocksLiteralFakeIP(t *testing.T) {
	opts := safeHTTPClientOptions(false)
	if !opts.AllowTunnelFakeIP || opts.AllowHTTP || opts.AllowLoopback {
		t.Fatalf("公网市场客户端应启用 AllowTunnelFakeIP 且保持禁用 HTTP/Loopback，got=%+v", opts)
	}
	client := newSafeHTTPClient(false)
	for _, blocked := range []string{
		"https://198.18.0.153/plume-plugins/registry-v2.json",
		"https://127.0.0.1/plume-plugins/registry-v2.json",
	} {
		if _, err := client.Get(blocked); err == nil || !strings.Contains(err.Error(), "SSRF") {
			t.Fatalf("字面非公网地址 %q 必须继续被 SSRF 拦下，got=%v", blocked, err)
		}
	}
}

func TestRevalidateCatalogIncremental304AndDeltaUpdate(t *testing.T) {
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	var (
		mu      sync.Mutex
		etag    = `"v1"`
		entries = []map[string]any{
			{
				"id": "p-alpha", "name": "Alpha", "kind": "plugin", "version": "1.0.0",
				"runtime": "native-bin", "protocolVersion": 2,
				"builds": map[string]any{"any": map[string]any{"path": "pkgs/a.tgz", "sha256": sha, "size": 100}},
			},
		}
		hits int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		hits++
		if r.Header.Get("If-None-Match") == etag {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		raw, _ := json.Marshal(map[string]any{"registryVersion": 2, "entries": entries})
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	client := NewClient(ClientOptions{
		CatalogURL: srv.URL + "/registry-v2.json",
		Clock:      func() time.Time { return now },
	})

	// 1. 首次冷拉：返回条目并记录 ETag。
	snap1, changed1, err := client.RevalidateCatalog(context.Background(), false)
	if err != nil || !changed1 || len(snap1.Entries) != 1 {
		t.Fatalf("首次增量拉取应返回 1 条目且 changed=true，got len=%d changed=%v err=%v", len(snap1.Entries), changed1, err)
	}

	// 2. 防抖窗口内（10s < 30s）：零网络直接短路返回 changed=false。
	now = now.Add(10 * time.Second)
	_, changedDebounce, err := client.RevalidateCatalog(context.Background(), false)
	if err != nil || changedDebounce || hits != 1 {
		t.Fatalf("30s 防抖内不应发请求，hits=%d changed=%v err=%v", hits, changedDebounce, err)
	}

	// 3. 超过防抖窗口且服务端返回 304 Not Modified：changed=false，保留已有快照。
	now = now.Add(RevalidateMinInterval + time.Second)
	snap304, changed304, err := client.RevalidateCatalog(context.Background(), false)
	if err != nil || changed304 || hits != 2 || len(snap304.Entries) != 1 {
		t.Fatalf("命中 304 应返回 changed=false 且保留快照，hits=%d changed=%v len=%d err=%v", hits, changed304, len(snap304.Entries), err)
	}

	// 4. 远端新增条目并推进 ETag：再次增量校验返回 changed=true 并包含新条目。
	mu.Lock()
	etag = `"v2"`
	entries = append(entries, map[string]any{
		"id": "p-beta", "name": "Beta", "kind": "plugin", "version": "1.1.0",
		"runtime": "native-bin", "protocolVersion": 2,
		"builds": map[string]any{"any": map[string]any{"path": "pkgs/b.tgz", "sha256": sha, "size": 100}},
	})
	mu.Unlock()
	now = now.Add(RevalidateMinInterval + time.Second)
	snap2, changed2, err := client.RevalidateCatalog(context.Background(), false)
	if err != nil || !changed2 || len(snap2.Entries) != 2 {
		t.Fatalf("远端发布新条目后增量校验应返回 2 条目且 changed=true，got len=%d changed=%v err=%v", len(snap2.Entries), changed2, err)
	}
}
