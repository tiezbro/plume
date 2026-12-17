// backdrop_runtime.go 维护主副窗共享的背景图异步解码、离屏滤镜烘焙缓存与磨砂层渲染入口（零互斥锁）。
package appearancehost

import (
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/appearance/background"
	"plume/internal/ui/engines/backdrop"
	"plume/internal/ui/tokens/theme"
)

type backdropRuntime struct {
	gen     atomic.Uint64
	cache   *backdrop.Cache
	loading map[string]bool
	failed  map[string]bool
}

func (h *Host) ensureBackdropRuntime() *backdropRuntime {
	if h.backdrop == nil {
		h.backdrop = &backdropRuntime{
			cache:   backdrop.NewCache(12),
			loading: map[string]bool{},
			failed:  map[string]bool{},
		}
	}
	return h.backdrop
}

// ClearBackdropCache 释放背景离屏烘焙缓存并递增世代号，防止后台解码竞态回写旧图。
func ClearBackdropCache(h *Host) {
	if h == nil {
		return
	}
	rt := h.ensureBackdropRuntime()
	rt.gen.Add(1)
	oldCache := rt.cache
	rt.cache = backdrop.NewCache(12)
	clear(rt.loading)
	clear(rt.failed)
	if oldCache != nil {
		oldCache.Clear()
	}
}

func resolveGlobalBackgroundConfig(a *state.App) *background.GlobalConfig {
	if a == nil {
		return nil
	}
	bg := a.Prefs.ChatBackground
	if bg == nil || !background.IsValidFileName(bg.File) {
		return nil
	}
	return &background.GlobalConfig{
		File:      bg.File,
		Fit:       background.NormalizeFit(background.FitMode(bg.Fit)),
		Strength:  background.NormalizeStrength(bg.Strength),
		Effect:    background.NormalizeEffect(background.EffectMode(bg.Effect)),
		OnNewChat: a.Prefs.ChatBackgroundShowOnNewChat(),
		InChat:    a.Prefs.ChatBackgroundShowInChat(),
	}
}

func activeSkinBackground(a *state.App) (skinKey string, skinBG *background.SkinBackground) {
	if a == nil {
		return "", nil
	}
	skin, ok := a.Appearance.View.ActiveSkin()
	if !ok || skin.Background == nil {
		return "", nil
	}
	return skin.ID, skin.Background
}

// BuildBackdropLayer 按作用域（"outer" | "new_chat" | "in_chat"）挂载底层背景图与无偏色磨砂层。
// 主题 190ms 渐变期通过 RepaintOn 零重建重绘，避免销毁离屏纹理。
func BuildBackdropLayer(a *state.App, h *Host, scope string) {
	if a == nil {
		return
	}
	host := h.orEmpty()
	pal := theme.Reader()
	peekDarkMix := func() float32 { return pal.Peek().DarkMix }
	type backdropKey struct {
		grain    bool
		hasBG    bool
		cacheKey string
		fit      backdrop.Fit
		strength float32
		effect   backdrop.Effect
		ready    bool
	}
	snapMemo := ui.NewMemo(func() backdropKey {
		_ = a.Signals.Watch(kit.DomainTheme)
		grain := a.Prefs.GrainEnabled()
		if scope == "outer" {
			return backdropKey{grain: grain}
		}
		bgScope := background.ScopeInChat
		if scope == string(background.ScopeNewChat) {
			bgScope = background.ScopeNewChat
		}
		skinKey, skinBG := activeSkinBackground(a)
		eff, hasBG := background.ResolveEffective(a.DataDir, skinKey, skinBG, resolveGlobalBackgroundConfig(a), bgScope)
		if !hasBG {
			return backdropKey{grain: grain}
		}
		rt := host.ensureBackdropRuntime()
		engineEff := backdrop.Effect(eff.Effect)
		src, bmp, _, _, ok := rt.cache.Lookup(eff.CacheKey, engineEff)
		if !ok {
			src, bmp = loadBackdropResource(a, rt, eff, engineEff)
		}
		return backdropKey{
			grain:    grain,
			hasBG:    true,
			cacheKey: eff.CacheKey,
			fit:      backdrop.Fit(eff.Fit),
			strength: float32(eff.Strength),
			effect:   engineEff,
			ready:    src != nil || bmp != nil,
		}
	})

	ui.DynamicOn(snapMemo.Get, func(k backdropKey) {
		if scope == "outer" {
			if !k.grain {
				return
			}
			layer := backdrop.BuildBackdropOverlay("plume-backdrop-outer", nil, nil, backdrop.LayerSpec{Grain: true}, peekDarkMix)
			theme.RepaintOn(layer, pal)
			return
		}
		if !k.hasBG {
			if k.grain {
				layer := backdrop.BuildBackdropOverlay("plume-backdrop-"+scope, nil, nil, backdrop.LayerSpec{Grain: true}, peekDarkMix)
				theme.RepaintOn(layer, pal)
			}
			return
		}
		var (
			src ui.ImageSource
			bmp *ui.Bitmap
		)
		if k.ready {
			rt := host.ensureBackdropRuntime()
			src, bmp, _, _, _ = rt.cache.Lookup(k.cacheKey, k.effect)
		}
		layer := backdrop.BuildBackdropOverlay("plume-backdrop-"+scope, src, bmp, backdrop.LayerSpec{
			Key:      k.cacheKey,
			Fit:      k.fit,
			Strength: k.strength,
			Effect:   k.effect,
			Grain:    k.grain,
		}, peekDarkMix)
		theme.RepaintOn(layer, pal)
	})
}

// ThumbnailBitmap 返回指定宿主受控壁纸文件名的已就绪缩略图位图与加载状态；
// 渲染帧绝不阻塞等待磁盘 IO，未命中缓存时在后台解码并触发 DomainTheme 重绘。
func ThumbnailBitmap(a *state.App, h *Host, fileName string) (bmp *ui.Bitmap, loading bool) {
	if a == nil || h == nil || !background.IsValidFileName(fileName) {
		return nil, false
	}
	cacheKey := "global:" + fileName
	rt := h.ensureBackdropRuntime()
	if _, cached, _, _, ok := rt.cache.Lookup(cacheKey, backdrop.EffectNone); ok {
		return cached, false
	}
	entryKey := backdrop.EntryKey(cacheKey, backdrop.EffectNone)
	if rt.failed[entryKey] {
		return nil, false
	}
	if rt.loading[entryKey] {
		return nil, true
	}
	eff := background.EffectiveLayer{
		CacheKey: cacheKey,
		FilePath: filepath.Join(background.Dir(a.DataDir), fileName),
		Effect:   background.EffectNone,
	}
	_, readyBmp := loadBackdropResource(a, rt, eff, backdrop.EffectNone)
	return readyBmp, readyBmp == nil && rt.loading[entryKey]
}

// ApplyGlobalBackgroundFile 写入全局背景文件名、刷新缓存、持久化偏好并在后台按联合引用集清理孤儿旧图。
func ApplyGlobalBackgroundFile(a *state.App, h *Host, fileName string) {
	if a == nil || !background.IsValidFileName(fileName) {
		return
	}
	if a.Prefs.ChatBackground == nil {
		a.Prefs.ChatBackground = &state.ChatBackgroundPrefs{
			Fit:      string(background.FitCover),
			Strength: background.DefaultStrength,
			Effect:   string(background.EffectNone),
		}
	}
	a.Prefs.ChatBackground.File = fileName
	ClearBackdropCache(h)
	a.SavePreferences()
	notifyPopout(h)
	a.Signals.Notify(kit.DomainTheme, kit.DomainOverlays, kit.DomainSettings)
	PruneOrphanBackdrops(a)
}

// ClearGlobalBackground 清除全局背景图偏好并按联合引用集清理孤儿文件。
func ClearGlobalBackground(a *state.App, h *Host) {
	if a == nil {
		return
	}
	a.Prefs.ChatBackground = nil
	ClearBackdropCache(h)
	a.SavePreferences()
	notifyPopout(h)
	a.Signals.Notify(kit.DomainTheme, kit.DomainOverlays, kit.DomainSettings)
	PruneOrphanBackdrops(a)
}

// SetGrain 开关全窗无偏色磨砂层并同步主副窗。
func SetGrain(a *state.App, h *Host, enabled bool) {
	if a == nil {
		return
	}
	if enabled {
		a.Prefs.Grain = "grain"
	} else {
		a.Prefs.Grain = ""
	}
	a.SavePreferences()
	notifyPopout(h)
	a.Signals.Notify(kit.DomainTheme, kit.DomainOverlays, kit.DomainSettings)
}

func loadBackdropResource(a *state.App, rt *backdropRuntime, eff background.EffectiveLayer, engineEff backdrop.Effect) (ui.ImageSource, *ui.Bitmap) {
	entryKey := backdrop.EntryKey(eff.CacheKey, engineEff)
	if rt.failed[entryKey] || rt.loading[entryKey] {
		return nil, nil
	}
	rt.loading[entryKey] = true
	gen := rt.gen.Load()
	cache := rt.cache

	dataDir := a.DataDir
	readRaw := func() ([]byte, error) {
		if strings.TrimSpace(eff.DataURL) != "" {
			raw, _, err := background.DecodeSkinDataURL(eff.DataURL)
			return raw, err
		}
		return background.ReadGlobalImageFile(dataDir, eff.FilePath)
	}

	var update func(func())
	if a.RT != nil {
		update = a.RT.DispatchFn()
	}
	// 无头测试或未接入异步更新器时同步加载，保证单测首帧确定性。
	if update == nil {
		raw, err := readRaw()
		var (
			src ui.ImageSource
			bmp *ui.Bitmap
		)
		if err == nil {
			src, bmp, err = cache.Prepare(eff.CacheKey, engineEff, raw)
		}
		delete(rt.loading, entryKey)
		if err != nil {
			rt.failed[entryKey] = true
		}
		return src, bmp
	}

	go func() {
		raw, err := readRaw()
		if rt.gen.Load() != gen {
			return
		}
		if err == nil {
			_, _, err = cache.Prepare(eff.CacheKey, engineEff, raw)
		}
		if rt.gen.Load() != gen {
			cache.Clear()
			return
		}
		update(func() {
			if rt.gen.Load() != gen {
				cache.Clear()
				return
			}
			delete(rt.loading, entryKey)
			if err != nil {
				rt.failed[entryKey] = true
			}
			if a.PluginSurfaces != nil {
				a.PluginSurfaces.NotifyImageReady()
			}
			a.Signals.Notify(kit.DomainTheme)
		})
	}()
	return nil, nil
}
