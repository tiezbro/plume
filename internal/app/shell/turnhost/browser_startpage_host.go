// browser_startpage_host.go 将宿主持久化设置、丝绸壁纸烘焙、站点 Favicon 抓取与原生图片选择对话框
// 适配为 viewsbrowser.StartPageDeps 纯回调接口，使起始页视图层保持严格零 IO 与零全局域广播。
package turnhost

import (
	"bytes"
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
			bms := make([]pluginapi.BrowserBookmarkView, 0, len(cur.Bookmarks))
			for _, bm := range cur.Bookmarks {
				bms = append(bms, pluginapi.BrowserBookmarkView{ID: bm.ID, Title: bm.Title, URL: bm.URL})
			}
			return viewsbrowser.StartPageSnapshot{
				SearchEngine:        cur.SearchEngine,
				CustomSearchEngines: engines,
				Background: viewsbrowser.StartPageBgSpec{
					Mode: bg.Mode, Preset: bg.Preset, CustomFile: bg.CustomFile,
					Blur: bg.BlurEnabled(), BlurLevel: bg.EffectiveBlurLevel(),
				},
				Apps:      apps,
				Bookmarks: bms,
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
