// backdrop_layer.go 负责主窗口外圈磨砂层与对话/欢迎页背景图的异步解码、离屏滤镜烘焙缓存与绘制入口。
package skinstudio

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio/background"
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

func (a *view) notifyPopout() {
	if a.host != nil && a.host.NotifyPopoutWindows != nil {
		a.host.NotifyPopoutWindows()
	}
}

// ClearBackdropCache 释放指定 Host 持有的背景离屏烘焙缓存并递增世代号（防止后台加载竞态回写旧图）。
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

func (a *view) resolveGlobalBackgroundConfig() *background.GlobalConfig {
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

func (a *view) activeSkinBackground() (skinKey string, skinBG *background.SkinBackground) {
	skin, ok := a.activeStudioSkin()
	if !ok || skin.Background == nil {
		return "", nil
	}
	return skin.ID, skin.Background
}

// buildBackdropLayer 根据 scope（"outer" | "new_chat" | "in_chat"）挂载底层背景图与无偏色磨砂层。
// 磨砂层（Grain）与背景图完全解耦；仅在图片/滤镜/磨砂配置变化时切换结构，主题 190ms 渐变期通过 RepaintOn 零重建重绘。
func (a *view) buildBackdropLayer(scope string) {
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
		skinKey, skinBG := a.activeSkinBackground()
		eff, hasBG := background.ResolveEffective(a.DataDir, skinKey, skinBG, a.resolveGlobalBackgroundConfig(), bgScope)
		if !hasBG {
			return backdropKey{grain: grain}
		}
		rt := a.host.ensureBackdropRuntime()
		engineEff := backdrop.Effect(eff.Effect)
		src, bmp, _, _, ok := rt.cache.Lookup(eff.CacheKey, engineEff)
		if !ok {
			src, bmp = a.loadBackdropResource(rt, eff, engineEff)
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
			rt := a.host.ensureBackdropRuntime()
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

// readSafeGlobalBackdropFile 在读盘前校验位于 <dataDir>/backgrounds 根目录内、
// 使用 os.Lstat 禁软链并通过 io.LimitReader 严格限制最大读取字节数，防目录穿越、软链泄露与 OOM。
func readSafeGlobalBackdropFile(dataDir, filePath string) ([]byte, error) {
	bgDir := background.Dir(dataDir)
	if strings.TrimSpace(bgDir) == "" || strings.TrimSpace(filePath) == "" {
		return nil, background.ErrInvalidFileName
	}
	cleanDir := filepath.Clean(bgDir)
	cleanPath := filepath.Clean(filePath)
	if filepath.Dir(cleanPath) != cleanDir || !background.IsValidFileName(filepath.Base(cleanPath)) {
		return nil, background.ErrInvalidFileName
	}
	rel, err := filepath.Rel(cleanDir, cleanPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsRune(rel, filepath.Separator) {
		return nil, background.ErrInvalidFileName
	}
	if realDir, err1 := filepath.EvalSymlinks(cleanDir); err1 == nil {
		realParent, err2 := filepath.EvalSymlinks(filepath.Dir(cleanPath))
		if err2 != nil || filepath.Clean(realDir) != filepath.Clean(realParent) {
			return nil, errors.New("backdrop: invalid parent directory")
		}
	}
	linfo, err := os.Lstat(cleanPath)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, errors.New("backdrop: symlink or non-regular file rejected")
	}
	if linfo.Size() > background.MaxGlobalFileBytes {
		return nil, background.ErrFileTooLarge
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // 只读关闭错误无害
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.Mode().IsRegular() {
		return nil, errors.New("backdrop: non-regular file rejected")
	}
	raw, err := io.ReadAll(io.LimitReader(f, background.MaxGlobalFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > background.MaxGlobalFileBytes {
		return nil, background.ErrFileTooLarge
	}
	return raw, nil
}

// globalBackdropThumbnail 复用离屏缓存返回全局背景缩略位图，未命中时安全触发解码。
func (a *view) globalBackdropThumbnail(fileName string) *ui.Bitmap {
	if a == nil || a.host == nil || !background.IsValidFileName(fileName) {
		return nil
	}
	cacheKey := "global:" + fileName
	rt := a.host.ensureBackdropRuntime()
	if _, bmp, _, _, ok := rt.cache.Lookup(cacheKey, backdrop.EffectNone); ok {
		return bmp
	}
	eff := background.EffectiveLayer{
		CacheKey: cacheKey,
		FilePath: filepath.Join(background.Dir(a.DataDir), fileName),
		Effect:   background.EffectNone,
	}
	_, bmp := a.loadBackdropResource(rt, eff, backdrop.EffectNone)
	return bmp
}

func (a *view) loadBackdropResource(rt *backdropRuntime, eff background.EffectiveLayer, engineEff backdrop.Effect) (ui.ImageSource, *ui.Bitmap) {
	entryKey := backdrop.EntryKey(eff.CacheKey, engineEff)
	if rt.failed[entryKey] || rt.loading[entryKey] {
		return nil, nil
	}
	rt.loading[entryKey] = true
	gen := rt.gen.Load()
	cache := rt.cache

	dataDir := a.DataDir
	readRaw := func() ([]byte, error) {
		if eff.FromSkin {
			raw, _, err := background.DecodeSkinDataURL(eff.DataURL)
			return raw, err
		}
		return readSafeGlobalBackdropFile(dataDir, eff.FilePath)
	}

	// 无头测试或未接入异步更新器时同步加载，保证单测首帧确定性。
	var update func(func())
	if a.RT != nil {
		update = a.RT.DispatchFn()
	}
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
			a.Signals.Notify(kit.DomainTheme)
		})
	}()
	return nil, nil
}

// applyGlobalBackgroundFile 写入或更新全局背景文件名，保留独立配置并在后台清理孤儿旧图。
func (a *view) applyGlobalBackgroundFile(fileName string) {
	if a.Prefs.ChatBackground == nil {
		a.Prefs.ChatBackground = &state.ChatBackgroundPrefs{
			Fit:      string(background.FitCover),
			Strength: background.DefaultStrength,
			Effect:   string(background.EffectNone),
		}
	}
	a.Prefs.ChatBackground.File = fileName
	ClearBackdropCache(a.host)
	a.SavePreferences()
	a.notifyPopout()
	a.Signals.Notify(kit.DomainTheme, kit.DomainOverlays)
	if dataDir := strings.TrimSpace(a.DataDir); dataDir != "" {
		keep := fileName
		go func() { _, _ = background.PruneOrphans(dataDir, keep) }()
	}
}

func (a *view) clearGlobalBackground() {
	a.Prefs.ChatBackground = nil
	ClearBackdropCache(a.host)
	a.SavePreferences()
	a.notifyPopout()
	a.Signals.Notify(kit.DomainTheme, kit.DomainOverlays)
	if dataDir := strings.TrimSpace(a.DataDir); dataDir != "" {
		go func() { _, _ = background.PruneOrphans(dataDir) }()
	}
}

func (a *view) ensureGlobalBackgroundPrefs() *state.ChatBackgroundPrefs {
	if a.Prefs.ChatBackground == nil {
		a.Prefs.ChatBackground = &state.ChatBackgroundPrefs{
			Fit:      string(background.FitCover),
			Strength: background.DefaultStrength,
			Effect:   string(background.EffectNone),
		}
	}
	return a.Prefs.ChatBackground
}
