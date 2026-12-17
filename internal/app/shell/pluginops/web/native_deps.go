// native_deps.go 提供内置浏览器与交互网页预览原生视图（V21–V24）及起始页的受控依赖工厂，
// 供主壳 wire_builtin_views.go 静态声明薄绑定，保证视图层零 IO、零全局域广播与零跨业务域导入。
package web

import (
	"bytes"
	"cmp"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	_ "golang.org/x/image/webp"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state"
	"plume/internal/app/state/extensions/browserdata"
	viewsbrowser "plume/internal/app/state/extensions/views/web/browser"
	viewspreview "plume/internal/app/state/extensions/views/web/preview"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

// BrowserPanelDepsOptions 汇聚装配内置浏览器原生面板视图所需的宿主服务与窄回调。
type BrowserPanelDepsOptions struct {
	App        *state.App
	PanelCtrl  PanelController
	Ctrl       *BrowserPanelController
	Service    *deskweb.Service
	PanelKind  string
	View       pluginsurface.View
	Focused    func() bool
	LifeCtx    func() context.Context
	Notify     func(text string, isErr bool)
	SyncMount  func(poolSID string)
	OnSettings func()
}

// BuildPreviewCard 同步对话流预览卡片挂载状态并渲染 V21 交互预览卡片（须在 UI 主线程调用）。
func (h *Host) BuildPreviewCard(v pluginsurface.View) {
	if h == nil {
		return
	}
	h.SyncSurfaceMount(v, false)
	viewspreview.BuildCard(h.WrapWebSurfaceView(v, "preview"), h.NewPreviewCardDeps(v))
}

// BuildPreviewPanel 同步右侧面板预览挂载状态并渲染 V22 交互预览面板（须在 UI 主线程调用）。
func (h *Host) BuildPreviewPanel(v pluginsurface.View) {
	if h == nil {
		return
	}
	h.SyncSurfaceMount(v, true)
	viewspreview.BuildPanel(h.WrapWebSurfaceView(v, "preview"), h.NewPreviewPanelDeps(v))
}

// BuildBrowserPanel 同步浏览器面板挂载状态并渲染 V23 内置浏览器面板（须在 UI 主线程调用）。
func (h *Host) BuildBrowserPanel(v pluginsurface.View) {
	if h == nil {
		return
	}
	h.SyncSurfaceMount(v, true)
	viewsbrowser.BuildPanel(h.WrapWebSurfaceView(v, "browser"), h.NewBrowserPanelDeps(v))
}

// NewPreviewCardDeps 为 V21 预览卡片视图构造受控宿主回调依赖。
func (h *Host) NewPreviewCardDeps(v pluginsurface.View) viewspreview.Deps {
	return h.previewViewDeps(v)
}

// NewPreviewPanelDeps 为 V22 预览面板视图构造受控宿主回调依赖。
func (h *Host) NewPreviewPanelDeps(v pluginsurface.View) viewspreview.Deps {
	return h.previewViewDeps(v)
}

func (h *Host) previewViewDeps(v pluginsurface.View) viewspreview.Deps {
	return viewspreview.Deps{
		BuildViewport:    func(resID string) { h.BuildWebViewport("preview", v, resID) },
		WebViewAvailable: mygo.WebViewAvailable,
		HasLiveHandle: func(snapID string) bool {
			svc := h.Service()
			if svc == nil {
				return false
			}
			live := svc.PreviewHost().LiveHandle(snapID)
			return live != nil && !live.IsDestroyed()
		},
		Focused: h.hasAnyWindowFocused,
		Poster:  h.WebPreviewPosterBitmap,
		MarkGesture: func(snapID string) {
			if svc := h.Service(); svc != nil {
				svc.PreviewHost().MarkUserGesture(snapID)
			}
		},
	}
}

// NewBrowserPanelDeps 为当前宿主的 V23 浏览器面板视图构造完整回调集合。
func (h *Host) NewBrowserPanelDeps(v pluginsurface.View) viewsbrowser.Deps {
	if h == nil {
		return viewsbrowser.Deps{}
	}
	return NewBrowserPanelDeps(BrowserPanelDepsOptions{
		App:       h.deps.App,
		PanelCtrl: h.deps.PanelCtrl,
		Ctrl:      h.browserCtrl,
		Service:   h.Service(),
		PanelKind: h.PanelSurfaceID(webbrowser.PluginID, webbrowser.PanelSlotID),
		View:      v,
		Focused:   h.hasAnyWindowFocused,
		LifeCtx:   h.lifeCtx,
		Notify: func(text string, isErr bool) {
			tp := ""
			if isErr {
				tp = "error"
			}
			h.pushToast(ui.Toast{Title: text, Type: tp})
		},
		OnSettings: func() {
			if h.deps.App != nil {
				h.deps.App.Signals.Notify(kit.DomainSettings)
			}
		},
	})
}

// NewBrowserPanelDeps 为内置浏览器主面板构建完整的纯视图回调集合（含单顶栏模式、持久 WebView 栈与起始页宿主）。
func NewBrowserPanelDeps(opts BrowserPanelDepsOptions) viewsbrowser.Deps {
	svc := opts.Service
	bctrl := opts.Ctrl
	v := opts.View
	resolvePoolSID := func() string {
		sid := ""
		if opts.PanelCtrl != nil && v.TabID > 0 {
			if ref, ok := opts.PanelCtrl.TabByID(v.TabID); ok {
				sid = strings.TrimSpace(ref.Owner.SessionID)
			}
		}
		if sid == "" {
			sid = cmp.Or(strings.TrimSpace(v.SessionID), strings.TrimSpace(v.OwnerSessionID))
		}
		if sid == "" && opts.App != nil {
			sid = strings.TrimSpace(opts.App.ActiveSessionID())
		}
		if svc != nil && svc.BrowserManager() != nil && sid != "" {
			poolSID, _ := svc.BrowserManager().ResolveActor(sid, "", "")
			return poolSID
		}
		return sid
	}
	initPoolSID := resolvePoolSID()
	if bctrl != nil && v.TabID > 0 {
		bctrl.BindPanelTabSession(v.TabID, initPoolSID)
	}
	if opts.SyncMount != nil {
		opts.SyncMount(initPoolSID)
	}

	return viewsbrowser.Deps{
		InlineHeaderTabs: true,
		WebViewAvailable: mygo.WebViewAvailable,
		Focused:          opts.Focused,
		BuildViewportStack: func(stageSize ui.Reader[ui.Size], activeTabID ui.Reader[string], suppressed ui.Reader[bool]) {
			BuildBrowserPersistentWebViewStack(theme.Reader(), svc, bctrl, resolvePoolSID, stageSize, activeTabID, suppressed)
		},
		Favicon: func(tabID string) *ui.Bitmap {
			if svc == nil {
				return nil
			}
			return browserTabFavicon(svc.BrowserManager(), resolvePoolSID(), tabID)
		},
		TabLockState: func(tabID string) pluginapi.BrowserAgentLockView {
			if svc == nil || svc.BrowserManager() == nil {
				return pluginapi.BrowserAgentLockView{}
			}
			if lock := ToAPIAgentLock(svc.BrowserManager().TabLockState(resolvePoolSID(), tabID)); lock != nil {
				return *lock
			}
			return pluginapi.BrowserAgentLockView{}
		},
		TabErrorState: func(tabID string) (string, string, bool) {
			if svc == nil || svc.BrowserManager() == nil {
				return "", "", false
			}
			return browserTabErrorState(svc.BrowserManager(), resolvePoolSID(), tabID)
		},
		OnVisibilityChange: func(shown bool) {
			if svc == nil || svc.BrowserManager() == nil {
				return
			}
			poolSID := resolvePoolSID()
			mgr := svc.BrowserManager()
			if shown {
				mgr.RestoreSessionMediaMute(poolSID)
				return
			}
			if bctrl != nil && opts.PanelCtrl != nil && !opts.PanelCtrl.IsPanelOpen() && len(mgr.ActiveAgentSessions(poolSID)) > 0 {
				bctrl.MarkUserDismissed(poolSID)
			}
			activeSID := ""
			if opts.App != nil {
				activeSID = opts.App.ActiveSessionID()
			}
			if !HasOtherVisibleBrowserSurface(activeSID, opts.PanelCtrl, bctrl, opts.PanelKind, poolSID, v.TabID) {
				mgr.SilenceSessionMedia(poolSID)
			}
		},
		WatchLocal: func(c *ui.Context, fn func()) func() {
			if bctrl == nil {
				return func() {}
			}
			return bctrl.notifier.Watch(c, fn)
		},
		LocalSnapshot: func() *viewsbrowser.PanelLocalSnapshot {
			if svc == nil || svc.BrowserManager() == nil {
				return nil
			}
			return sampleBrowserLocalSnapshot(svc.BrowserManager(), bctrl, resolvePoolSID())
		},
		UserPinnedTab: func() bool {
			return bctrl != nil && bctrl.IsUserPinnedTab(resolvePoolSID())
		},
		SetUserPinnedTab: func(pinned bool) {
			if bctrl != nil {
				bctrl.SetUserPinnedTab(resolvePoolSID(), pinned)
			}
		},
		StartPage: NewBrowserStartPageDeps(svc, opts.LifeCtx, opts.Notify, opts.OnSettings),
	}
}

// NewBrowserStartPageDeps 将宿主持久化存储、壁纸烘焙、Favicon 抓取与文件选择器适配为起始页视图回调。
func NewBrowserStartPageDeps(
	svc *deskweb.Service,
	lifeCtx func() context.Context,
	notify func(text string, isErr bool),
	onEngineChanged func(),
) *viewsbrowser.StartPageDeps {
	if svc == nil || svc.BrowserSettings() == nil {
		return nil
	}
	store := svc.BrowserSettings()
	return &viewsbrowser.StartPageDeps{
		Snapshot: func() viewsbrowser.StartPageSnapshot {
			cur := store.Get()
			bg := cur.StartPage.Background.Normalize()
			engines := make([]viewsbrowser.StartPageEngineItem, 0, len(cur.CustomSearchEngines))
			for _, ce := range cur.CustomSearchEngines {
				engines = append(engines, viewsbrowser.StartPageEngineItem{ID: ce.ID, Name: ce.Name, Custom: true})
			}
			apps := make([]viewsbrowser.StartPageAppItem, 0, len(cur.StartPage.Apps))
			for _, a := range cur.StartPage.Apps {
				apps = append(apps, viewsbrowser.StartPageAppItem{
					ID:        a.ID,
					Name:      a.Name,
					URL:       a.URL,
					IconMode:  a.IconMode,
					IconText:  a.IconText,
					IconColor: a.IconColor,
					IconFile:  a.IconFile,
				})
			}
			return viewsbrowser.StartPageSnapshot{
				SearchEngine:        cur.SearchEngine,
				CustomSearchEngines: engines,
				Background: viewsbrowser.StartPageBgSpec{
					Mode:       bg.Mode,
					Preset:     bg.Preset,
					CustomFile: bg.CustomFile,
					Blur:       bg.BlurEnabled(),
					BlurLevel:  bg.EffectiveBlurLevel(),
				},
				Apps: apps,
			}
		},
		SaveApp: func(item viewsbrowser.StartPageAppItem) error {
			_, _, err := store.SaveStartPageApp(browserdata.StartPageApp{
				ID:        item.ID,
				Name:      item.Name,
				URL:       item.URL,
				IconMode:  item.IconMode,
				IconText:  item.IconText,
				IconColor: item.IconColor,
				IconFile:  item.IconFile,
			})
			return err
		},
		DeleteApp: func(id string) error {
			_, err := store.DeleteStartPageApp(id)
			return err
		},
		ReorderApps: func(fromID, toID string) error {
			_, err := store.ReorderStartPageApps(fromID, toID)
			return err
		},
		UpdateBackground: func(mode, preset, customFile string, blur *bool, blurLevel int) error {
			_, err := store.UpdateStartPageBackground(func(b *browserdata.StartPageBackground) {
				if mode != "" {
					b.Mode = mode
				}
				if preset != "" {
					b.Preset = preset
				}
				if customFile != "" {
					b.CustomFile = customFile
				}
				if blur != nil {
					v := *blur
					b.Blur = &v
				}
				if blurLevel > 0 {
					b.BlurLevel = blurLevel
				}
			})
			return err
		},
		ResetBackground: func() error {
			_, err := store.UpdateStartPageBackground(func(b *browserdata.StartPageBackground) {
				*b = browserdata.DefaultStartPageBackground()
			})
			return err
		},
		SetSearchEngine: func(id string) error {
			_, err := store.SetSearchEngine(id)
			return err
		},
		AddSearchEngine: func(name, tmpl string) error {
			_, _, err := store.AddCustomSearchEngine(name, tmpl, true)
			return err
		},
		RemoveSearchEngine: func(id string) error {
			_, err := store.RemoveCustomSearchEngine(id)
			return err
		},
		PickAndSaveImage: func(kind, title string, onSaved func(string), onErr func(string)) {
			go func() {
				paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
					Title:   title,
					Filters: []mygo.FileFilter{{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "webp", "gif"}}},
				})
				if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
					return
				}
				chosen := paths[0]
				raw, rErr := os.ReadFile(chosen)
				if rErr != nil {
					if onErr != nil {
						onErr(locales.BrowserStartImagePickFailed(rErr.Error()))
					}
					return
				}
				if _, _, dErr := image.Decode(bytes.NewReader(raw)); dErr != nil {
					if onErr != nil {
						onErr(locales.BrowserStartImagePickFailed(dErr.Error()))
					}
					return
				}
				saved, sErr := store.SaveStartPageAsset(kind, filepath.Ext(chosen), raw)
				if sErr != nil {
					if onErr != nil {
						onErr(locales.BrowserStartImagePickFailed(sErr.Error()))
					}
					return
				}
				if onSaved != nil {
					onSaved(saved)
				}
			}()
		},
		FetchFavicon: func(rawURL string, onDone func(string), onErr func(string)) {
			baseCtx := context.Background()
			if lifeCtx != nil {
				if lc := lifeCtx(); lc != nil {
					baseCtx = lc
				}
			}
			go func() {
				pngBytes, err := browserdata.FetchSiteFaviconPNG(baseCtx, rawURL)
				if err != nil || len(pngBytes) == 0 {
					if onErr != nil {
						onErr("fetch failed")
					}
					return
				}
				saved, sErr := store.SaveStartPageAsset("icons", "png", pngBytes)
				if sErr != nil || saved == "" {
					if onErr != nil {
						onErr("save failed")
					}
					return
				}
				if onDone != nil {
					onDone(saved)
				}
			}()
		},
		ResolveBgBitmap: func(mode, preset, file string, blur bool, blurLevel int, dark bool) *ui.Bitmap {
			if mode == browserdata.StartPageBgModeNone {
				return nil
			}
			var img image.Image
			if mode == browserdata.StartPageBgModeCustom && file != "" {
				if raw, err := store.ReadStartPageAsset("bg", file); err == nil && len(raw) > 0 {
					if decoded, _, dErr := image.Decode(bytes.NewReader(raw)); dErr == nil && decoded != nil {
						img = browserdata.BakeStartPageCustomBackground(decoded, blur, blurLevel)
					}
				}
			}
			if img == nil {
				img = browserdata.BakeStartPageSilkWallpaper(preset, dark, blur, blurLevel, 760, 480)
			}
			return ui.NewBitmap(img)
		},
		PresetPreviewBitmap: func(preset string, dark bool) *ui.Bitmap {
			img := browserdata.BakeStartPageSilkWallpaper(preset, dark, false, browserdata.StartPageBlurLevelMedium, 180, 112)
			return ui.NewBitmap(img)
		},
		LoadIconBitmap: func(fileName string) *ui.Bitmap {
			raw, err := store.ReadStartPageAsset("icons", fileName)
			if err != nil || len(raw) == 0 {
				return nil
			}
			img, _, err := image.Decode(bytes.NewReader(raw))
			if err != nil || img == nil {
				return nil
			}
			return ui.NewBitmap(img)
		},
		NormalizeURL:    browserdata.NormalizeStartPageURL,
		DeriveAppName:   browserdata.DeriveAppNameFromURL,
		DeriveIconText:  browserdata.DeriveIconText,
		NotifyToast:     notify,
		OnEngineChanged: onEngineChanged,
		IconColors:      browserdata.StartPageIconColors,
	}
}
