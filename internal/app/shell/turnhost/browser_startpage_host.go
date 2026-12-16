// browser_startpage_host.go 将宿主持久化设置、丝绸壁纸烘焙、站点 Favicon 抓取与原生图片选择对话框
// 适配为 viewsbrowser.StartPageDeps 纯回调接口，使起始页视图层保持严格零 IO 与零全局域广播。
package turnhost

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state/extensions/browserdata"
	viewsbrowser "plume/internal/app/state/extensions/views/web/browser"
	"plume/internal/infra/locales"
)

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
					ID: a.ID, Name: a.Name, URL: a.URL,
					IconMode: a.IconMode, IconText: a.IconText, IconColor: a.IconColor, IconFile: a.IconFile,
				})
			}
			return viewsbrowser.StartPageSnapshot{
				SearchEngine:        cur.SearchEngine,
				CustomSearchEngines: engines,
				Background: viewsbrowser.StartPageBgSpec{
					Mode: bg.Mode, Preset: bg.Preset, CustomFile: bg.CustomFile,
					Blur: bg.BlurEnabled(), BlurLevel: bg.EffectiveBlurLevel(),
				},
				Apps: apps,
			}
		},
		SaveApp: func(item viewsbrowser.StartPageAppItem) error {
			_, _, err := store.SaveStartPageApp(browserdata.StartPageApp{
				ID: item.ID, Name: item.Name, URL: item.URL,
				IconMode: item.IconMode, IconText: item.IconText, IconColor: item.IconColor, IconFile: item.IconFile,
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

// WebInspectPollerMeta 描述单会话浏览器元素检视轮询的身份代际、挂载序号与取消函数，供单调 CAS 替换校验。
type WebInspectPollerMeta struct {
	PluginID    string
	InstanceGen uint64
	SurfaceID   string
	MountSeq    uint64
	Cancel      func()
}

// CompareAndInstallWebInspectPoller 在 sync.Map 中以单调 CAS 安装新元素检视轮询：
// 若当前槽位已登记同插件更高实例代际或同代更高 MountSeq 的活跃轮询，则拒绝旧请求覆写，防止旧代际误取消新代际轮询。
func CompareAndInstallWebInspectPoller(m *sync.Map, sid string, entry any, meta func(any) (WebInspectPollerMeta, bool)) bool {
	cand, ok := meta(entry)
	if m == nil || !ok {
		return false
	}
	for {
		existing, loaded := m.LoadOrStore(sid, entry)
		if !loaded {
			return true
		}
		cur, okCur := meta(existing)
		if okCur && cur.PluginID == cand.PluginID &&
			(cur.InstanceGen > cand.InstanceGen || (cur.InstanceGen == cand.InstanceGen && cur.MountSeq > cand.MountSeq)) {
			return false
		}
		if m.CompareAndSwap(sid, existing, entry) {
			if okCur && cur.Cancel != nil {
				cur.Cancel()
			}
			return true
		}
	}
}

// CancelWebInspectPollerIfMatching 仅当当前登记的轮询归属同一插件且其代际/序号不晚于取消事件来源时才执行取消，
// 防止旧代际或旧挂载序号的 inspect_changed(false) 误杀新代际活跃检视轮询。
func CancelWebInspectPollerIfMatching(
	m *sync.Map, sid, pluginID string, instanceGen, mountSeq uint64, meta func(any) (WebInspectPollerMeta, bool),
) {
	pid := strings.TrimSpace(pluginID)
	if m == nil || sid == "" || pid == "" {
		return
	}
	existing, ok := m.Load(sid)
	if !ok {
		return
	}
	cur, okCur := meta(existing)
	if !okCur || cur.PluginID != pid {
		return
	}
	if instanceGen > 0 && cur.InstanceGen > instanceGen {
		return
	}
	if instanceGen > 0 && cur.InstanceGen == instanceGen && mountSeq > 0 && cur.MountSeq > mountSeq {
		return
	}
	if m.CompareAndDelete(sid, existing) && cur.Cancel != nil {
		cur.Cancel()
	}
}

// CancelWebInspectPollersMatching 原子摘除并取消 sync.Map 中满足 match 条件的所有元素检视轮询。
func CancelWebInspectPollersMatching(
	m *sync.Map, match func(WebInspectPollerMeta) bool, meta func(any) (WebInspectPollerMeta, bool),
) {
	if m == nil || match == nil {
		return
	}
	m.Range(func(k, v any) bool {
		if cur, ok := meta(v); ok && match(cur) {
			if m.CompareAndDelete(k, v) && cur.Cancel != nil {
				cur.Cancel()
			}
		}
		return true
	})
}

// WebPayloadMap 解析 web_surface 负载 JSON 对象，空串或非法 JSON 返回 nil。
func WebPayloadMap(raw json.RawMessage) map[string]any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

// IsInspectPollerIdentityValid 在 PopInspectCapture 前前置核对租约与表面挂载代际/序号，避免孤儿检视协程在无采集数据时无限空转。
func IsInspectPollerIdentityValid(
	svc *deskweb.Service,
	lease deskweb.Lease,
	targetSurf, initGen string,
	initSeq uint64,
	hadActiveAtStart bool,
	curGen string,
	curSeq uint64,
	active bool,
) bool {
	if svc == nil || svc.IsLeaseRevoked(lease) {
		return false
	}
	if hadActiveAtStart && !active {
		return false
	}
	if active {
		if (initGen != "" && curGen != "" && curGen != initGen) || (initSeq > 0 && curSeq != initSeq) {
			return false
		}
	}
	if hostSeq := svc.CurrentSurfaceMountSeq(lease, targetSurf); initSeq > 0 && hostSeq > 0 && hostSeq != initSeq {
		return false
	}
	return true
}
