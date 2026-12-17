// Package shell 是 Plume 桌面端应用主壳层（ADR-0005），作为唯一组合根负责应用启动退出、主窗装配与跨模块依赖注入。
// 本包仅被根目录 main.go 调用，内部组合 state/panel/settings/desktop/sidebar/chat 垂直原子域与 pluginops/* 宿主，生产文件严格 ≤ 12。
// run.go 负责桌面端主进程的启动编排、单实例锁、存储/插件/网关初始化、协议注册、主窗口创建与停机收尾。
package shell

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	deskweb "plume/internal/app/desktop/bridge/web"
	deskmedia "plume/internal/app/desktop/media"
	deskonboarding "plume/internal/app/desktop/onboarding"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/commands/market"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform"
	"plume/internal/infra/storage/applog"
	"plume/internal/infra/storage/vault"
	pluginruntime "plume/internal/plugin/runtime"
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
	configureVaultSecretStore()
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
	appearancehost.SyncNativeAppearance(&a.App)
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
	if builtinInitErr == nil {
		_, builtinInitErr = a.wirePluginRuntimeV2(pluginRT, store)
		if builtinInitErr == nil {
			a.RT.Ext.ExtBundle.LSP.SetTypeScriptNodeResolver(pluginRT.NodeRuntime().Resolver())
		}
	}
	if builtinInitErr != nil {
		// 插件装配失败时撤销该实例，桌面主窗仍可显示错误并处理普通会话。
		log.Printf("builtin plugins init error: %v", builtinInitErr)
		a.ErrorText = cmp.Or(a.ErrorText, builtinInitErr.Error())
		a.pluginRT.Store(nil)
		a.PluginSurfaces.SetActionCallback(nil)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := pluginRT.Close(ctx); err != nil {
			log.Printf("plugin runtime close warning: %v", err)
		}
		cancel()
		a.rollbackPluginUIManager(pluginRT)
		a.collab.Scheduled().Close()
		a.ssh.Close()
		a.web.Close()
		pluginRT = nil
	}
	linkBundledPluginCLI(dataDir)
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
	} else {
		a.ReplaceSessionList(sessions)
		turnhost.PruneStartupPresetsAsync(a.RT, sessions)
	}
	// 先由 Runtime 关闭插件并排空写队列，最后关闭 SQLite。
	defer a.close()
	defer cancelApp()

	mygo.App.WhenReady(func() {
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
		a.steward.SyncBannerFromRuntime()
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
		if pluginRT != nil {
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
		}
		if a.RT.Ext.MarketClient != nil && a.RT.Ext.MarketStore != nil {
			autoUpd := market.NewAutoUpdater(market.AutoUpdaterConfig{
				Client:        a.RT.Ext.MarketClient,
				Store:         a.RT.Ext.MarketStore,
				Interval:      market.DefaultAutoUpdateInterval,
				RetryInterval: market.DefaultAutoUpdateRetryInterval,
				Enabled:       a.Prefs.MarketAutoUpdateEnabled(),
				IsIdle:        func() bool { return turnhost.IsAppIdleOnUI(appCtx, &a.App) },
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
			setproviders.SetGateway(&a.App, &a.settings.providers, gateway)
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

// mygoSecretStore 将 mygo.Secrets 系统凭据库适配为 L0 vault.SecretStore（无锁纯桥接）。
type mygoSecretStore struct{}

func (mygoSecretStore) Get(key string) ([]byte, error) {
	val, err := mygo.Secrets.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, vault.ErrSecretNotFound
	}
	return val, err
}

func (mygoSecretStore) Set(key string, value []byte) error {
	return mygo.Secrets.Set(key, value)
}

// configureVaultSecretStore 在正式桌面启动时将 Vault 主密钥托管至系统钥匙串（mygo.Secrets）；
// 仅隐藏后台自动化 E2E（PLUME_E2E_HIDDEN=1）跳过系统钥匙串，避免隔离临时目录污染宿主登录钥匙串或触发未签名弹窗阻塞。
func configureVaultSecretStore() {
	if os.Getenv("PLUME_E2E_HIDDEN") == "1" {
		return
	}
	vault.SetDefaultSecretStore(mygoSecretStore{})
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
	if unreg := a.unregPluginV2.Swap(nil); unreg != nil {
		(*unreg)()
	}
	if a.pluginUIMgr != nil {
		a.pluginUIMgr.Close()
	}
	a.closeDeviceServices()
	return closeErr
}
