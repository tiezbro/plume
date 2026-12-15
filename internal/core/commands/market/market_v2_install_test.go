package market

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/core/workspace/resources"
)

func TestPluginInstallLocalOverrideRestoreAndSDKCompat(t *testing.T) {
	pluginPkg := buildTarGz(t, map[string]string{
		"manifest.json":   `{"id":"com.plume.demo","manifestVersion":2,"version":"1.0.0"}`,
		"dist/build.json": `{"sdkVersion":"1.0.0"}`,
		"README.md":       "# Demo Plugin\n",
	}, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pkgs/demo.tgz":
			_, _ = w.Write(pluginPkg)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	st := NewStore(dataDir)
	client := NewClient(ClientOptions{CatalogURL: srv.URL + "/registry-v2.json"})

	// 1. 市场安装 v2 插件进入 <DataDir>/plugins/<id>。
	entry := Entry{
		ID:              "com.plume.demo",
		Kind:            KindPlugin,
		Name:            "Demo Plugin",
		Version:         "1.0.0",
		Runtime:         RuntimeNativeBin,
		ProtocolVersion: ProtocolVersionV2,
		BuildURL:        srv.URL + "/pkgs/demo.tgz",
		BuildSHA256:     sha256Of(pluginPkg),
		BuildSize:       int64(len(pluginPkg)),
	}
	res, err := st.Install(context.Background(), client, entry)
	if err != nil {
		t.Fatalf("市场安装原生插件失败：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "plugins", "com.plume.demo", "manifest.json")); err != nil {
		t.Fatalf("原生插件未解包到 plugins/<id>：%v", err)
	}
	if res.Item.Kind != KindPlugin {
		t.Fatalf("Kind 应为 plugin，got=%q", res.Item.Kind)
	}

	// 2. 验证 build.json SDK 版本旧/新提示且绝不拒绝加载（默认宿主 SDK 为 2.2.0）。
	compatOld := CheckSDKCompat(res.Item.Dir, DefaultHostSDKVersion)
	if compatOld.Status != SDKCompatOlder || compatOld.HostSDK != "2.2.0" || !strings.Contains(compatOld.Notice, "1.0.0") {
		t.Fatalf("旧版 SDK 提示不符：%+v", compatOld)
	}
	compatNew := CheckSDKCompat(res.Item.Dir, "0.9.0")
	if compatNew.Status != SDKCompatNewer {
		t.Fatalf("新版 SDK 提示不符：%+v", compatNew)
	}

	// 3. 上传本地插件覆盖市场版，卸载本地版后自动恢复市场版。
	localSrc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(localSrc, "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSrc, "manifest.json"), []byte(`{"id":"com.plume.demo","manifestVersion":2,"version":"2.0.0-local"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localSrc, "README.md"), []byte("# Local Override\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InstallLocalPlugin(localSrc); err != nil {
		t.Fatalf("安装本地插件失败：%v", err)
	}

	sources := ResolvePluginSources(dataDir, "", nil, DefaultHostSDKVersion)
	if len(sources) != 1 || sources[0].Origin != OriginLocal || len(sources[0].Shadows) != 1 {
		t.Fatalf("本地上传插件应优先于市场版并记录遮蔽关系：%+v", sources)
	}

	// 4. plugin:// 只读资源协议按优先级读取当前生效（本地）版本，且拒绝写入与路径穿越。
	router := resources.NewRouter()
	if err := router.Register(NewPluginResourceHandler(dataDir, func() string { return "" })); err != nil {
		t.Fatalf("注册 plugin:// 协议失败：%v", err)
	}
	gotList, err := router.Resolve(context.Background(), "plugin://", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotList.Content, "plugin://com.plume.demo") {
		t.Fatalf("plugin:// 列举失败：err=%v out=%s", err, gotList.Content)
	}
	gotDefaultReadme, err := router.Resolve(context.Background(), "plugin://com.plume.demo", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotDefaultReadme.Content, "Local Override") || gotDefaultReadme.ContentType != "text/markdown" {
		t.Fatalf("plugin://<id> 默认应返回说明正文：err=%v ct=%q out=%s", err, gotDefaultReadme.ContentType, gotDefaultReadme.Content)
	}
	gotDir, err := router.Resolve(context.Background(), "plugin://com.plume.demo/", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotDir.Content, "plugin://com.plume.demo/README.md") {
		t.Fatalf("plugin://<id>/ 应返回根目录文件列表：err=%v out=%s", err, gotDir.Content)
	}
	gotReadme, err := router.Resolve(context.Background(), "plugin://com.plume.demo/README.md", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotReadme.Content, "Local Override") {
		t.Fatalf("plugin:// 应优先读取本地版本：err=%v out=%s", err, gotReadme.Content)
	}
	if err := router.Write(context.Background(), "plugin://com.plume.demo/README.md", "pwn", resources.Scope{SessionID: "s1"}); err == nil {
		t.Fatal("plugin:// 必须强制只读")
	}
	if _, err := router.Resolve(context.Background(), "plugin://com.plume.demo/../../etc/passwd", resources.Scope{SessionID: "s1"}); err == nil {
		t.Fatal("plugin:// 必须拦截路径穿越")
	}

	// 5. 卸载本地插件后自动恢复市场版本。
	restored, err := st.UninstallLocalPlugin("com.plume.demo")
	if err != nil || !restored {
		t.Fatalf("卸载本地插件后应报告恢复了市场版本：restored=%v err=%v", restored, err)
	}
	gotRestored, err := router.Resolve(context.Background(), "plugin://com.plume.demo/README.md", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotRestored.Content, "Demo Plugin") {
		t.Fatalf("卸载本地版后 plugin:// 应立即恢复市场版本：err=%v out=%s", err, gotRestored.Content)
	}
}

func TestPluginInstallRejectsNonV2ProtocolAndManifest(t *testing.T) {
	v1Pkg := buildTarGz(t, map[string]string{
		"manifest.json": `{"id":"com.plume.v1pkg","manifestVersion":1,"version":"1.0.0"}`,
	}, nil)
	missingVerPkg := buildTarGz(t, map[string]string{
		"manifest.json": `{"id":"com.plume.nover","version":"1.0.0"}`,
	}, nil)
	validV2Pkg := buildTarGz(t, map[string]string{
		"manifest.json": `{"id":"com.plume.v2pkg","manifestVersion":2,"version":"2.0.0"}`,
	}, nil)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pkgs/v1.tgz":
			_, _ = w.Write(v1Pkg)
		case "/pkgs/nover.tgz":
			_, _ = w.Write(missingVerPkg)
		case "/pkgs/v2.tgz":
			_, _ = w.Write(validV2Pkg)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	st := NewStore(dataDir)
	client := NewClient(ClientOptions{CatalogURL: srv.URL + "/registry-v2.json"})

	// 1. InstallLocalPlugin 必须拒绝 manifestVersion: 1 以及缺失 manifestVersion。
	localV1 := t.TempDir()
	if err := os.WriteFile(filepath.Join(localV1, "manifest.json"), []byte(`{"id":"com.plume.localv1","manifestVersion":1,"version":"1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InstallLocalPlugin(localV1); err == nil || !strings.Contains(err.Error(), "manifestVersion") {
		t.Fatalf("InstallLocalPlugin 必须拒绝 manifestVersion=1，got=%v", err)
	}

	localMissing := t.TempDir()
	if err := os.WriteFile(filepath.Join(localMissing, "manifest.json"), []byte(`{"id":"com.plume.localmissing","version":"1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InstallLocalPlugin(localMissing); err == nil || !strings.Contains(err.Error(), "manifestVersion") {
		t.Fatalf("InstallLocalPlugin 必须拒绝缺失 manifestVersion，got=%v", err)
	}

	// 2. Install 必须拒绝 entry.ProtocolVersion == 0 与 == 1（禁止 0 值绕过）。
	for _, protoVer := range []int{0, 1} {
		_, err := st.Install(context.Background(), client, Entry{
			ID:              "com.plume.v2pkg",
			Kind:            KindPlugin,
			Version:         "2.0.0",
			Runtime:         RuntimeNode,
			ProtocolVersion: protoVer,
			BuildURL:        srv.URL + "/pkgs/v2.tgz",
			BuildSHA256:     sha256Of(validV2Pkg),
			BuildSize:       int64(len(validV2Pkg)),
		})
		if err == nil || !strings.Contains(err.Error(), "protocolVersion") {
			t.Fatalf("Install 必须拒绝 protocolVersion=%d，got=%v", protoVer, err)
		}
	}

	// 3. Install 必须拒绝包内 manifest.json 含 manifestVersion: 1 或缺失 manifestVersion。
	_, err := st.Install(context.Background(), client, Entry{
		ID:              "com.plume.v1pkg",
		Kind:            KindPlugin,
		Version:         "1.0.0",
		Runtime:         RuntimeNativeBin,
		ProtocolVersion: ProtocolVersionV2,
		BuildURL:        srv.URL + "/pkgs/v1.tgz",
		BuildSHA256:     sha256Of(v1Pkg),
		BuildSize:       int64(len(v1Pkg)),
	})
	if err == nil || !strings.Contains(err.Error(), "manifestVersion") {
		t.Fatalf("Install 必须拒绝包内 manifestVersion=1，got=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "plugins", "com.plume.v1pkg")); !os.IsNotExist(statErr) {
		t.Fatalf("被拒绝的 v1 插件包不应落盘到 plugins 目录：statErr=%v", statErr)
	}

	_, err = st.Install(context.Background(), client, Entry{
		ID:              "com.plume.nover",
		Kind:            KindPlugin,
		Version:         "1.0.0",
		Runtime:         RuntimeNativeBin,
		ProtocolVersion: ProtocolVersionV2,
		BuildURL:        srv.URL + "/pkgs/nover.tgz",
		BuildSHA256:     sha256Of(missingVerPkg),
		BuildSize:       int64(len(missingVerPkg)),
	})
	if err == nil || !strings.Contains(err.Error(), "manifestVersion") {
		t.Fatalf("Install 必须拒绝包内缺失 manifestVersion，got=%v", err)
	}
}

func TestResolveSafeReadmeImageAndAutoUpdater(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "shot.png"), []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "bad.exe"), []byte("mz"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, mime, err := ResolveSafeReadmeImage(dir, "assets/shot.png")
	if err != nil || mime != "image/png" || len(raw) == 0 {
		t.Fatalf("合法相对 PNG 图片读取失败：err=%v mime=%q", err, mime)
	}
	if _, _, err := ResolveSafeReadmeImage(dir, "../etc/passwd"); err == nil {
		t.Fatal("路径穿越图片必须拒绝")
	}
	if _, _, err := ResolveSafeReadmeImage(dir, "assets/bad.exe"); err == nil {
		t.Fatal("非图片后缀必须拒绝")
	}

	// 验证 AutoUpdater 批量升级过期条目。
	v2Pkg := buildTarGz(t, map[string]string{
		"skills/auto-skill/SKILL.md": "---\nname: auto-skill\ndescription: Auto updated skill\n---\n# v2\n",
	}, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry-v2.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"registryVersion": 2,
				"entries": []map[string]any{{
					"id":      "auto-pack",
					"name":    "自动更新合集",
					"kind":    "skill",
					"version": "2.0.0",
					"builds": map[string]any{
						"any": map[string]any{"path": "pkgs/v2.tgz", "sha256": sha256Of(v2Pkg), "size": len(v2Pkg)},
					},
				}},
			})
		case "/pkgs/v2.tgz":
			_, _ = w.Write(v2Pkg)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	st := NewStore(dataDir)
	if err := st.saveInstalledItem(InstalledItem{ID: "auto-pack", Kind: KindSkill, Name: "自动更新合集", Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	client := NewClient(ClientOptions{CatalogURL: srv.URL + "/registry-v2.json", Target: "darwin-arm64"})
	updater := NewAutoUpdater(AutoUpdaterConfig{
		Client:   client,
		Store:    st,
		Interval: 30 * time.Minute,
		Enabled:  true,
	})
	sum := updater.RunOnce(context.Background(), true)
	if len(sum.Updated) != 1 || sum.Updated[0].Version != "2.0.0" {
		t.Fatalf("AutoUpdater 应将 v1.0.0 升级至 v2.0.0：%+v", sum)
	}

	// 回归校验：公网 HTTPS 目录禁止解析回环/私有/保留地址（含 IPv4-mapped IPv6、*.localhost、127.0.0.2、169.254/10/192.168），
	// IsOutdated 禁止降级回滚、validEntryID 禁点开头、FetchIcon(nil) 并发安全、plugin:// 截断为 O(1) 且不误清空。
	for _, blocked := range []string{
		"http://127.0.0.1:8080/pwn",
		"https://localhost/pwn",
		"https://localhost./pwn",
		"https://sub.localhost/pwn",
		"https://127.0.0.2:8443/pwn",
		"https://[::ffff:127.0.0.1]:8443/pwn",
		"https://[0:0:0:0:0:0:0:1]:8443/pwn",
		"https://0.0.0.0/pwn",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.1/pwn",
		"https://192.168.1.1/pwn",
	} {
		if _, err := AllowedURLForBase(blocked, false); err == nil {
			t.Fatalf("公网目录必须拦截 SSRF 地址 %s", blocked)
		}
	}
	safePubClient := newSafeHTTPClient(false)
	if _, err := safePubClient.Get(srv.URL + "/registry-v2.json"); err == nil {
		t.Fatal("公网安全拨号器必须拒绝直连本机回环服务")
	}
	if raw, err := client.FetchIcon(nil, Entry{ID: "nil-ctx"}); err != nil || raw != nil {
		t.Fatalf("FetchIcon(nil) 空图标应安全返回 nil：raw=%v err=%v", raw, err)
	}
	// O(1) UTF-8 截断回归：含中段 0xFF 非法字节与末尾腰斩中文的 512KiB+ 载荷不得触发 O(N²) 卡死或清空合法前缀。
	bigDir := t.TempDir()
	buf := make([]byte, maxPluginResourceBytes+64)
	for i := range buf {
		buf[i] = 'A'
	}
	buf[maxPluginResourceBytes/2] = 0xff
	// 在 512KiB 边界放一个被截断的 3 字节中文 '中' (E4 B8 AD)，边界内保留 E4 B8。
	buf[maxPluginResourceBytes-2] = 0xE4
	buf[maxPluginResourceBytes-1] = 0xB8
	buf[maxPluginResourceBytes] = 0xAD
	if err := os.WriteFile(filepath.Join(bigDir, "blob.txt"), buf, 0o600); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	resBig, err := readPluginSubfileResource("demo", bigDir, "blob.txt")
	if err != nil {
		t.Fatalf("readPluginSubfileResource 失败：%v", err)
	}
	if elapsed := time.Since(t0); elapsed > 500*time.Millisecond {
		t.Fatalf("readPluginSubfileResource 截断耗时异常（疑退化为 O(N²)）：%v", elapsed)
	}
	if !strings.HasPrefix(resBig.Content, "AAAA") || int64(len(resBig.Content)) < maxPluginResourceBytes-16 {
		t.Fatalf("O(1) 截断不得误清空合法前缀：len=%d", len(resBig.Content))
	}
	snap := CatalogSnapshot{
		Installed: map[string]InstalledItem{"a": {ID: "a", Version: "2.0.0"}},
	}
	if snap.IsOutdated(Entry{ID: "a", Version: "1.9.0"}) {
		t.Fatal("IsOutdated 绝不可将旧版本 1.9.0 误判为可更新以触发降级")
	}
	if validEntryID(".hidden-evil") {
		t.Fatal("validEntryID 必须拒绝以 '.' 开头的隐藏目录名")
	}
}

func TestAutoUpdaterBusyRetryAndSetEnabled(t *testing.T) {
	v2Pkg := buildTarGz(t, map[string]string{
		"skills/retry-skill/SKILL.md": "---\nname: retry-skill\ndescription: Retry skill\n---\n# v2\n",
	}, nil)
	var catalogReq atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry-v2.json":
			catalogReq.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"registryVersion": 2,
				"entries": []map[string]any{{
					"id":      "retry-skill",
					"kind":    "skill",
					"name":    "Retry Skill",
					"version": "2.0.0",
					"builds": map[string]any{
						"any": map[string]any{"path": "pkgs/v2.tgz", "sha256": sha256Of(v2Pkg), "size": len(v2Pkg)},
					},
				}},
			})
		case "/pkgs/v2.tgz":
			_, _ = w.Write(v2Pkg)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	st := NewStore(dataDir)
	if err := st.saveInstalledItem(InstalledItem{ID: "retry-skill", Kind: KindSkill, Name: "Retry Skill", Version: "1.0.0"}); err != nil {
		t.Fatalf("预装 v1 失败：%v", err)
	}
	client := NewClient(ClientOptions{CatalogURL: srv.URL + "/registry-v2.json", Target: "darwin-arm64"})

	var idleFlag atomic.Bool
	var busyChecked atomic.Int32
	busyHitCh := make(chan time.Time, 1)
	idleCheckCh := make(chan time.Time, 8)
	updatedCh := make(chan UpdateAllSummary, 1)

	const (
		longInterval  = 220 * time.Millisecond
		retryInterval = 15 * time.Millisecond
	)
	upd := NewAutoUpdater(AutoUpdaterConfig{
		Client:        client,
		Store:         st,
		Interval:      longInterval,
		RetryInterval: retryInterval,
		Enabled:       true,
		IsIdle: func() bool {
			now := time.Now()
			if !idleFlag.Load() {
				if busyChecked.Add(1) == 1 {
					select {
					case busyHitCh <- now:
					default:
					}
				}
				return false
			}
			select {
			case idleCheckCh <- now:
			default:
			}
			return true
		},
		OnUpdated: func(sum UpdateAllSummary) {
			select {
			case updatedCh <- sum:
			default:
			}
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	upd.Start(ctx)

	var firstBusyAt time.Time
	select {
	case firstBusyAt = <-busyHitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待首次忙态检测超时")
	}
	if catalogReq.Load() != 0 {
		t.Fatalf("应用繁忙时不得发起市场目录更新请求，got=%d", catalogReq.Load())
	}

	// 切回空闲后，应在短重试周期内自动补更，而无需苦等长周期。
	idleFlag.Store(true)
	var firstIdleAt time.Time
	select {
	case firstIdleAt = <-idleCheckCh:
	case <-time.After(2 * time.Second):
		t.Fatal("应用转空闲后未在重试周期内触发空闲复查")
	}
	if retryElapsed := firstIdleAt.Sub(firstBusyAt); retryElapsed >= longInterval {
		t.Fatalf("忙态转空闲补查耗时 %v 超过长周期 %v，未按短重试间隔触发", retryElapsed, longInterval)
	}
	select {
	case sum := <-updatedCh:
		if len(sum.Updated) != 1 || sum.Updated[0].Version != "2.0.0" {
			t.Fatalf("忙后补更版本不符：%+v", sum)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("应用转空闲后未在重试周期内触发自动补更")
	}

	// 完成补更后，下一次轮询必须恢复为长周期 Interval（不得卡在短 RetryInterval 持续高频轮询）。
	var secondIdleAt time.Time
	select {
	case secondIdleAt = <-idleCheckCh:
	case <-time.After(2 * time.Second):
		t.Fatal("等待补更后的下一次常规周期检查超时")
	}
	if restoredDelay := secondIdleAt.Sub(firstIdleAt); restoredDelay < longInterval/2 {
		t.Fatalf("补更完成后未恢复长周期 Interval：actual=%v longInterval=%v retryInterval=%v", restoredDelay, longInterval, retryInterval)
	}

	// 关闭开关后不得继续发起轮询，取消 ctx 后后台协程应干净退出。
	upd.SetEnabled(false)
	if upd.Enabled() {
		t.Fatal("SetEnabled(false) 后 Enabled() 必须返回 false")
	}
	reqsBefore := catalogReq.Load()
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for upd.started.Load() {
		if time.Now().After(deadline) {
			t.Fatal("ctx 取消后 AutoUpdater 后台协程未退出")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if catalogReq.Load() != reqsBefore {
		t.Fatalf("关闭开关并取消后不应有额外请求：before=%d after=%d", reqsBefore, catalogReq.Load())
	}
}

func TestPluginResourceDefaultReadmeFallbackSubdirAndSymlinkGuard(t *testing.T) {
	dataDir := t.TempDir()
	noReadmeDir := filepath.Join(dataDir, "local-plugins", "com.plume.noreadme")
	if err := os.MkdirAll(filepath.Join(noReadmeDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noReadmeDir, "manifest.json"), []byte(`{"id":"com.plume.noreadme","manifestVersion":2,"version":"1.0.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noReadmeDir, "docs", "guide.md"), []byte("# Guide\nhello"), 0o600); err != nil {
		t.Fatal(err)
	}

	router := resources.NewRouter()
	if err := router.Register(NewPluginResourceHandler(dataDir, func() string { return "" })); err != nil {
		t.Fatalf("注册 plugin:// 协议失败：%v", err)
	}

	// 1. 缺 README.md 时，plugin://<id> 回退为根目录列表。
	gotRoot, err := router.Resolve(context.Background(), "plugin://com.plume.noreadme", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotRoot.Content, "plugin://com.plume.noreadme/docs/") || !strings.Contains(gotRoot.Content, "plugin://com.plume.noreadme/manifest.json") {
		t.Fatalf("缺 README 时 plugin://<id> 应回退根目录列表：err=%v out=%s", err, gotRoot.Content)
	}

	// 2. 子目录列表与子文件读取正常。
	gotSubdir, err := router.Resolve(context.Background(), "plugin://com.plume.noreadme/docs/", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotSubdir.Content, "plugin://com.plume.noreadme/docs/guide.md") {
		t.Fatalf("plugin://<id>/<dir>/ 应返回子目录列表：err=%v out=%s", err, gotSubdir.Content)
	}
	gotGuide, err := router.Resolve(context.Background(), "plugin://com.plume.noreadme/docs/guide.md", resources.Scope{SessionID: "s1"})
	if err != nil || !strings.Contains(gotGuide.Content, "# Guide") {
		t.Fatalf("plugin://<id>/<dir>/<file> 读取失败：err=%v out=%s", err, gotGuide.Content)
	}

	// 3. 软链 README.md 逃逸必须被拒绝。
	if runtime.GOOS != "windows" {
		outsideSecret := filepath.Join(t.TempDir(), "secret.txt")
		if err := os.WriteFile(outsideSecret, []byte("TOP-SECRET-DATA"), 0o600); err != nil {
			t.Fatal(err)
		}
		symPluginDir := filepath.Join(dataDir, "local-plugins", "com.plume.symreadme")
		if err := os.MkdirAll(symPluginDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(symPluginDir, "manifest.json"), []byte(`{"id":"com.plume.symreadme","manifestVersion":2,"version":"1.0.0"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideSecret, filepath.Join(symPluginDir, "README.md")); err != nil {
			t.Fatalf("创建测试软链失败：%v", err)
		}
		if res, err := router.Resolve(context.Background(), "plugin://com.plume.symreadme", resources.Scope{SessionID: "s1"}); err == nil || strings.Contains(res.Content, "TOP-SECRET-DATA") {
			t.Fatalf("软链 README.md 必须被拒绝读取：err=%v content=%q", err, res.Content)
		}
	}
}
