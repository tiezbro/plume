// Package shell 是 Plume 桌面端应用主壳层（ADR-0005），负责应用装配、状态总线接线、窗口主视图与会话轮次编排。
// 本包仅被根目录 main.go 调用，内部组合 state/panel/settings/desktop/sidebar/chat 垂直原子域，生产文件严格 ≤ 12。
// run.go 负责桌面端主进程的启动编排、单实例锁、存储/插件/网关初始化、主窗口创建与后台监听拉起。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	deskweb "plume/internal/app/desktop/bridge/web"
	deskonboarding "plume/internal/app/desktop/onboarding"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands/market"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform"
	"plume/internal/infra/storage/applog"
	"plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"

	deskmedia "plume/internal/app/desktop/media"
	panelskinstudio "plume/internal/app/panel/skinstudio"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
)

// Run 启动 Plume 桌面端主进程：完成单实例检测、数据目录与偏好加载、SQLite 会话库打开、
// 插件与网关初始化、原生主窗口构建并阻塞运行 MyGo 事件循环直到应用退出。
func Run() {
	deepLinks := deskbridge.NewDeepLinkBuffer()
	defer deepLinks.Close()
	// 正常启动启用单实例锁，重复启动时唤醒已有窗口；设了 PLUME_MYGO_HOME（隔离验证/测试实例）时不互锁。
	if os.Getenv("PLUME_MYGO_HOME") == "" && !mygo.App.RequestSingleInstanceLock() {
		return
	}

	dataDir, err := resolveDataDir()
	if err != nil {
		log.Fatal(err)
	}
	if hostLog, logErr := applog.Open(dataDir, applog.DefaultMaxBytes); logErr == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, hostLog.StandardWriter()))
		defer func() { _ = hostLog.Close() }()
	}
	if crashLog, crashErr := applog.EnableCrashOutput(dataDir); crashErr == nil {
		defer func() { _ = crashLog.Close() }()
	}
	prefs, prefsErr := state.LoadPreferences(dataDir)
	// 必须在 mygo 初始化 CoreText 引擎之前写入应用域 AppleFontSmoothing，重启后的新偏好才能在首帧生效。
	platform.ApplyMacFontSmoothing(prefs.FontSmoothingEnabled())
	mygo.Theme.SetSource(mygo.ThemeSource(prefs.Theme))

	store, storeErr := openStore(dataDir)
	if storeErr != nil {
		// 会话库无法打开或 PRAGMA user_version 高于当前版本时，弹窗说明并安全退出，绝不改写磁盘库文件。
		mygo.App.WhenReady(func() {
			mygo.Dialog.Error(locales.SessionDBFatalTitle(), storeErr.Error())
			mygo.App.Quit()
		})
		_ = mygo.App.Run()
		os.Exit(1)
	}
	// 最先注册 defer store.Close()，按 LIFO 最后关闭 SQLite，确保内置/外部插件与写盘队列全部排空后再关库。
	defer store.Close()
	a := newApp(dataDir, store, prefs, nil)
	// 若本次启动需展示首次欢迎引导，先于内置插件初始化标记 OnboardingOpen，确保全局快捷键在欢迎页期间保持挂起。
	if deskonboarding.ShouldAutoShow(prefs.OnboardingCompleted) {
		deskonboarding.Open(&a.desktop.onboarding, &a.onboarding, time.Now())
	}
	// 生产启动先声明异步 UI 模式，防止内置插件在主窗绑定前把 UI 回调内联到后台协程执行。
	a.RT.ExpectAsyncDispatch()
	panelskinstudio.SyncNativeAppearance(&a.App)
	if runtime.GOOS == "darwin" {
		a.Host.SetFontSmoothing = platform.ApplyMacFontSmoothing
	}
	appCtx, cancelApp := context.WithCancel(context.Background())
	pluginRT := pluginruntime.NewWithOptions(dataDir, a.RT.Dispatch, func(id string) bool {
		return a.RT.Config().IsPluginEnabled(id, true)
	})
	a.pluginRT.Store(pluginRT)
	a.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(a.PluginSurfaces.SetSurfaces)
	builtinInitErr := a.bootstrapBuiltinPlugins(pluginRT, dataDir)
	a.bindPluginRuntimeToAgent(pluginRT)
	if builtinInitErr != nil {
		log.Printf("builtin plugins init error: %v", builtinInitErr)
		a.ErrorText = cmp.Or(a.ErrorText, builtinInitErr.Error())
	}
	a.RT.Ext.ExtBundle.LSP.SetTypeScriptNodeResolver(pluginRT.NodeRuntime().Resolver())
	unregPluginV2 := a.wirePluginRuntimeV2(pluginRT, store)
	defer unregPluginV2()
	pluginRT.SetStewardSummaryCallback(func(active bool, pluginID, displayName, relayNotice string) {
		a.RT.Dispatch(func() {
			a.AgentRuntime.Steward = state.StewardBannerState{
				Active:      active,
				PluginID:    pluginID,
				DisplayName: displayName,
				RelayNotice: relayNotice,
			}
			a.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainOverlays)
		})
	})
	a.RT.Ext.IsStewardActiveFn = func() bool {
		return pluginRT.StewardState().Active
	}
	a.RT.Ext.ShutdownPlugins = a.shutdownPluginsAndDevices
	a.claimStewardFn = func(pluginID string) error {
		_, err := pluginRT.ClaimSteward(pluginID)
		return err
	}
	a.stopStewardFn = func() {
		pluginRT.StopSteward()
	}
	linkBundledPluginCLI(dataDir)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if closeErr := a.shutdownPluginsAndDevices(ctx); closeErr != nil {
			log.Printf("plugin runtime close warning: %v", closeErr)
		}
	}()
	if projects, projErr := project.Load(dataDir); projErr != nil {
		a.ErrorText = projErr.Error()
	} else {
		a.Projects = projects
	}
	if err := magpie.Setup(dataDir); err != nil {
		a.ErrorText = locales.ErrorMagpieSetup(err.Error())
	}
	if provErr := setproviders.BootstrapProvidersAndGateway(&a.App, &a.settings.providers); provErr != nil && a.ErrorText == "" {
		a.ErrorText = provErr.Error()
	}
	a.wirePluginProviders(pluginRT)
	if prefsErr != nil {
		a.ErrorText = prefsErr.Error()
	}
	if err := store.SettleStaleCompactionRuns(context.Background()); err != nil {
		log.Printf("settle stale compaction runs warning: %v", err)
	}
	if err := store.UnsteerAll(context.Background()); err != nil {
		log.Printf("unsteer stale queue items warning: %v", err)
	}
	sessions, err := store.List(context.Background())
	if err != nil {
		a.ErrorText = err.Error()
	}
	a.Sessions = sessions
	if a.RT.Data.PromptPresets != nil {
		alive := make(map[string]bool, len(sessions))
		for _, s := range sessions {
			alive[s.ID] = true
		}
		presets := a.RT.Data.PromptPresets
		a.RT.Spawn(func() {
			presets.KeepOnly(alive)
		})
	}
	// LIFO 清理顺序：先取消全局监听与后台任务、刷完偏好/项目写盘，再关闭 SQLite 与插件运行时。
	var stopScrollMonitor func()
	defer func() {
		if stopScrollMonitor != nil {
			stopScrollMonitor()
		}
	}()
	defer a.close()
	defer cancelApp()

	mygo.App.WhenReady(func() {
		stopScrollMonitor = installScrollGestureBridge()
		options := mygo.WindowOptions{
			Title:          "Plume",
			Width:          1240,
			Height:         760,
			MinWidth:       760,
			MinHeight:      500,
			TitleBarStyle:  mygo.TitleBarHidden,
			TitleBarHeight: int(kit.NativeHeaderHeight),
			// 打开在上次关掉的位置。
			StateKey: "main",
			Hidden:   os.Getenv("PLUME_E2E_HIDDEN") == "1",
			Content:  ui.View(a.view),
		}
		if runtime.GOOS == "darwin" {
			options.TitleBarStyle = mygo.TitleBarHiddenInset
			options.TitleBarHeight = int(kit.MainToolbarHeight)
			options.TrafficLightPosition = &mygo.Point{X: 16, Y: 13}
			if prefs.VibrancyEnabled() {
				options.Vibrancy = mygo.VibrancyHUD
			}
		} else if runtime.GOOS == "windows" {
			// Windows 使用自绘三枚原生风控制钮，支持设置/弹窗遮罩打开时同步压暗按钮。
			options.HideWindowButtons = true
		}
		deskweb.RegisterProtocols()
		win := mygo.NewWindow(options)
		a.mainWin.Store(win)
		a.RT.BindDispatch(win.Update)
		if builtinInitErr != nil {
			a.PushToast(ui.Toast{
				Title: locales.BuiltinPluginsInitFailedToast(builtinInitErr.Error()),
				Type:  "error",
			})
		}
		// 窗口就绪后立即拉取一次 Steward 状态，防止窗口创建前发生的代管切换丢失。
		if st := pluginRT.StewardState(); st.Active {
			a.AgentRuntime.Steward = state.StewardBannerState{
				Active:      st.Active,
				PluginID:    st.PluginID,
				DisplayName: st.DisplayName,
				RelayNotice: st.RelayNotice(),
			}
		}
		if runtime.GOOS == "darwin" {
			a.Host.SetVibrancy = func(on bool) {
				if on {
					win.SetVibrancy(mygo.VibrancyHUD)
					return
				}
				win.SetVibrancy(mygo.VibrancyNone)
			}
		}
		a.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID})
		_ = deskbridge.SetupDesktopBridge(win, &a.App, &a.desktop.bridge, pluginRT, deepLinks)
		deskmedia.GarbageCollectMediaAsync(&a.App)
		deskmedia.PruneOrphanScratchAsync(&a.App)
		pluginRT.StartAsync(appCtx)
		pluginsDir := filepath.Join(dataDir, "plugins")
		localPluginsDir := filepath.Join(dataDir, "local-plugins")
		if mkErr := os.MkdirAll(pluginsDir, 0o700); mkErr != nil {
			log.Printf("create plugins dir warning: %v", mkErr)
		}
		if mkErr := os.MkdirAll(localPluginsDir, 0o700); mkErr != nil {
			log.Printf("create local-plugins dir warning: %v", mkErr)
		}
		watchDirs := append([]string{pluginsDir, localPluginsDir}, filepath.SplitList(os.Getenv("PLUME_PLUGIN_PATHS"))...)
		pluginRT.WatchPluginDirs(appCtx, watchDirs, func() {
			a.RT.Dispatch(func() {
				turnhost.InvalidateExtensionsHubCache(&a.App)
			})
		})
		if a.RT.Ext.MarketClient != nil && a.RT.Ext.MarketStore != nil {
			autoUpd := market.NewAutoUpdater(market.AutoUpdaterConfig{
				Client:        a.RT.Ext.MarketClient,
				Store:         a.RT.Ext.MarketStore,
				Interval:      market.DefaultAutoUpdateInterval,
				RetryInterval: market.DefaultAutoUpdateRetryInterval,
				Enabled:       a.Prefs.MarketAutoUpdateEnabled(),
				IsIdle: func() bool {
					idleCtx, idleCancel := context.WithTimeout(appCtx, 2*time.Second)
					defer idleCancel()
					idle := true
					if !a.RT.CallUI(idleCtx, func() {
						for _, v := range a.Views {
							if v != nil && v.Cancel != nil {
								idle = false
								break
							}
						}
					}) {
						return false
					}
					return idle
				},
				OnUpdated: func(sum market.UpdateAllSummary) {
					a.RT.Dispatch(func() {
						turnhost.SyncMarketAutoUpdateResult(&a.App, &a.turnHost, sum)
					})
				},
			})
			a.RT.Ext.MarketAutoUpdater = autoUpd
			autoUpd.Start(appCtx)
		}
		go watchGateway(appCtx, dataDir, a.RT, func(gateway magpie.Gateway, readErr error) {
			if readErr != nil {
				a.GatewayError = readErr.Error()
				a.Signals.Notify(kit.DomainSettings, kit.DomainComposer, kit.DomainOverlays)
				return
			}
			a.GatewayError = ""
			a.setGateway(gateway)
		})
		go sandbox.PrimeLoginEnv(false)
		setproviders.StartModelCatalogSync(&a.App, &a.settings.providers, appCtx)
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// linkBundledPluginCLI 在应用启动时将随安装包附带的 plume-plugin 二进制幂等链接至 <DataDir>/bin/plume-plugin。
func linkBundledPluginCLI(dataDir string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cliName := "plume-plugin"
	if runtime.GOOS == "windows" {
		cliName += ".exe"
	}
	candidate := filepath.Join(filepath.Dir(exe), cliName)
	if info, statErr := os.Stat(candidate); statErr != nil || info.IsDir() {
		return
	}
	if _, linkErr := platform.EnsureCLILink(dataDir, candidate); linkErr != nil {
		log.Printf("plume-plugin cli link warning: %v", linkErr)
	}
}

// resolveDataDir 解析运行数据目录（优先 PLUME_MYGO_HOME，默认 ~/.plume-mygo）。
func resolveDataDir() (string, error) {
	dataDir := os.Getenv("PLUME_MYGO_HOME")
	if dataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dataDir = filepath.Join(home, ".plume-mygo")
	}
	return dataDir, os.MkdirAll(dataDir, 0o700)
}

func openStore(dataDir string) (*session.Store, error) {
	sessionsDir := filepath.Join(dataDir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o700); err != nil {
		return nil, err
	}
	return session.Open(context.Background(), filepath.Join(sessionsDir, "sessions.db"))
}

// watchGateway 每秒看一眼 credentials.json，变了就重读：Magpie 换模型或改网关时下一轮即生效。
// 读不了、读不懂时保留上一次读到的网关；后台协程仅经 rt.Dispatch 回调主线程。
func watchGateway(ctx context.Context, dataDir string, rt *state.Runtime, apply func(magpie.Gateway, error)) {
	path := magpie.CredentialsPath(dataDir)
	var seen os.FileInfo
	poll := func() {
		info, err := os.Stat(path)
		if changed := err == nil && (seen == nil || !info.ModTime().Equal(seen.ModTime()) || info.Size() != seen.Size()); changed || (err != nil && seen != nil) {
			seen = info
			gateway, readErr := magpie.Read(dataDir)
			rt.Dispatch(func() { apply(gateway, readErr) })
		}
	}
	poll()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}

func uiDispatchErr(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("ui dispatch unavailable")
}

func marshalHostActionJSON(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return json.RawMessage(b), err
}

type capextGitOps struct{}

func (capextGitOps) Status(ctx context.Context, cwd string) (any, error) {
	return gitutil.Inspect(ctx, cwd)
}
func (capextGitOps) Log(ctx context.Context, cwd string, limit int) (any, error) {
	return gitutil.Log(ctx, cwd, limit)
}
func (capextGitOps) Diff(ctx context.Context, cwd string, staged bool, path string) (string, error) {
	args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv"}
	if staged {
		args = append(args, "--cached")
	}
	if strings.TrimSpace(path) != "" {
		args = append(args, "--", path)
	}
	return gitutil.RunSafeReadLimited(ctx, cwd, 1<<20, args...)
}

func (a *app) resolveHostFilePreviewPath(sessionID, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || !utf8.ValidString(trimmed) {
		return "", errors.New("file_preview requires a valid path")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("file_preview path contains control characters")
		}
	}
	if hasParentDirSegment(trimmed) {
		return "", errors.New("file_preview path must not traverse parent directories")
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), a.ActiveSessionID(), a.CurrentID)
	if strings.HasPrefix(trimmed, "media://") {
		if _, _, err := capext.ValidateAuthorizedMediaRef(sid, trimmed); err != nil {
			return "", err
		}
		absPath, _, err := (sessionops.PluginMediaStore{DataDir: resolveAppDataDir(&a.App)}).ResolveMediaFile(trimmed)
		return absPath, err
	}
	scratchBase := a.hostScratchBaseDir()
	scratchDir := ""
	if scratchBase != "" && sid != "" && !strings.ContainsAny(sid, `/\`) && sid != "." && sid != ".." {
		scratchDir = filepath.Clean(filepath.Join(scratchBase, sid))
	}
	cwd := strings.TrimSpace(a.SessionCWD(sid))
	if cwd == "" {
		cwd = strings.TrimSpace(a.CurrentSessionCWD())
	}
	native := filepath.FromSlash(trimmed)
	if filepath.IsAbs(native) {
		cleanAbs := filepath.Clean(native)
		// 因为 file_preview 可由任意具备 ui.host_action 的插件触发，绝对路径仅放行当前会话 scratchDir 或工作区 cwd，严禁放行跨会话 scratchBase。
		if isSafePathWithinAny(cleanAbs, scratchDir, cwd) {
			return cleanAbs, nil
		}
		return "", errors.New("file_preview absolute path is outside allowed session roots")
	}
	slashRel := strings.ReplaceAll(trimmed, `\`, "/")
	if strings.HasPrefix(slashRel, "/") || strings.Contains(slashRel, ":") {
		return "", errors.New("file_preview relative path is invalid")
	}
	scratchCand := joinSafeRelativePreviewPath(scratchDir, slashRel)
	cwdCand := joinSafeRelativePreviewPath(cwd, slashRel)
	// 先对所有候选强制做软链/祖先软链/悬空软链逃逸检查，任一候选逃逸直接拒绝，防止不存在文件或悬空软链经兜底分支绕过。
	if scratchCand != "" && !isSafePathWithinAny(scratchCand, scratchDir) {
		return "", errors.New("file_preview target escapes scratch root")
	}
	if cwdCand != "" && !isSafePathWithinAny(cwdCand, cwd) {
		return "", errors.New("file_preview target escapes workspace root")
	}
	if scratchCand != "" {
		if _, err := os.Stat(scratchCand); err == nil {
			return scratchCand, nil
		}
	}
	if cwdCand != "" {
		if _, err := os.Stat(cwdCand); err == nil {
			return cwdCand, nil
		}
	}
	if strings.HasPrefix(slashRel, "review/") && scratchCand != "" {
		return scratchCand, nil
	}
	if cwdCand != "" {
		return cwdCand, nil
	}
	if scratchCand != "" {
		return scratchCand, nil
	}
	return "", errors.New("file_preview cannot resolve relative path without session workspace")
}

func (a *app) hostScratchBaseDir() string {
	if a != nil && a.RT != nil && a.RT.Data != nil && a.RT.Data.ScratchMgr != nil {
		if root := strings.TrimSpace(a.RT.Data.ScratchMgr.Root()); root != "" {
			return filepath.Clean(root)
		}
	}
	if a == nil {
		return ""
	}
	dataDir := strings.TrimSpace(a.DataDir)
	if dataDir == "" && a.RT != nil && a.RT.Data != nil {
		dataDir = strings.TrimSpace(a.RT.Data.DataDir)
	}
	if dataDir == "" {
		return ""
	}
	return filepath.Clean(filepath.Join(dataDir, "scratch"))
}

func hasParentDirSegment(raw string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(raw, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func joinSafeRelativePreviewPath(base, slashRel string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	for _, seg := range strings.Split(slashRel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
	}
	cleanBase := filepath.Clean(base)
	joined := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(slashRel)))
	if !relPathWithin(cleanBase, joined) {
		return ""
	}
	return joined
}

func isSafePathWithinAny(target string, bases ...string) bool {
	realTarget, err := resolveSymlinkTargetStrict(target)
	if err != nil {
		return false
	}
	for _, base := range bases {
		base = strings.TrimSpace(base)
		if base == "" {
			continue
		}
		realBase, err := resolveSymlinkTargetStrict(base)
		if err != nil {
			continue
		}
		if relPathWithin(realBase, realTarget) {
			return true
		}
	}
	return false
}

func relPathWithin(base, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func resolveExistingSymlinkPath(p string) string {
	if resolved, err := resolveSymlinkTargetStrict(p); err == nil {
		return resolved
	}
	return filepath.Clean(p)
}

// resolveSymlinkTargetStrict 沿路径逐段展开已存在的软链（含祖先软链与悬空软链）以暴露真实落点；
// 遇软链循环或 Lstat 失败返回错误以便调用方默认拒绝。
func resolveSymlinkTargetStrict(p string) (string, error) {
	cur := filepath.Clean(p)
	if !filepath.IsAbs(cur) {
		abs, err := filepath.Abs(cur)
		if err != nil {
			return "", err
		}
		cur = filepath.Clean(abs)
	}
	const maxSymlinkHops = 40
	for hops := 0; hops <= maxSymlinkHops; hops++ {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Clean(resolved), nil
		}
		expanded, didExpand, err := expandFirstExistingSymlink(cur)
		if err != nil {
			return "", err
		}
		if !didExpand {
			return cur, nil
		}
		cur = expanded
	}
	return "", errors.New("symlink loop detected")
}

func expandFirstExistingSymlink(absClean string) (string, bool, error) {
	vol := filepath.VolumeName(absClean)
	sep := string(filepath.Separator)
	trimmed := strings.TrimPrefix(strings.TrimPrefix(absClean, vol), sep)
	if trimmed == "" {
		return absClean, false, nil
	}
	parts := strings.Split(trimmed, sep)
	cur := vol + sep
	for i, part := range parts {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return absClean, false, nil
			}
			return "", false, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		linkTarget, err := os.Readlink(cur)
		if err != nil {
			return "", false, err
		}
		resolved := filepath.Clean(linkTarget)
		if !filepath.IsAbs(linkTarget) {
			resolved = filepath.Clean(filepath.Join(filepath.Dir(cur), linkTarget))
		}
		if i+1 < len(parts) {
			resolved = filepath.Clean(filepath.Join(append([]string{resolved}, parts[i+1:]...)...))
		}
		return resolved, true, nil
	}
	return absClean, false, nil
}

// shutdownPluginsAndDevices 按「插件运行时 → UI 挂载管理器 → 设备宿主服务」唯一顺序幂等收尾，
// 保证 PluginLease 撤销时设备服务尚存活，随后再统一销毁残留视图与设备句柄。
func (a *app) shutdownPluginsAndDevices(ctx context.Context) error {
	if a == nil {
		return nil
	}
	var closeErr error
	if rt := a.pluginRT.Load(); rt != nil {
		closeErr = rt.Close(ctx)
	}
	if a.pluginUIMgr != nil {
		a.pluginUIMgr.Close()
	}
	a.closeDeviceServices()
	return closeErr
}
