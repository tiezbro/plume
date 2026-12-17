// startpage_state.go 管理内置浏览器默认起始页的主线程独占细粒度响应式状态：
// 每个浮层/弹窗各自持有独立布尔显隐 Signal，弹窗内表单切换与背景换肤均原地更新，
// 彻底杜绝递增版本号导致的整窗暗幕/弹窗重建闪烁，并严格零 IO、零全局域无差别广播。
package browser

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

const (
	spLongPressDuration  = 380 * time.Millisecond
	spDragStartThreshold = float32(6)
)

var spDefaultIconColors = []string{"blue", "indigo", "violet", "emerald", "cyan", "amber", "rose", "slate"}

type spCtxMenuState struct {
	point  ui.Point
	appID  string
	appURL string
}

type spAppModalState struct {
	editID      string
	urlSig      *ui.Signal[string]
	nameSig     *ui.Signal[string]
	modeSig     *ui.Signal[int] // 0=auto 1=text 2=image（原地响应，0 重建外层 ModalDialog）
	textSig     *ui.Signal[string]
	colorSig    *ui.Signal[string]
	iconFileSig *ui.Signal[string]
	fetchingSig *ui.Signal[bool]
	errSig      *ui.Signal[string]
	fetchGen    uint64
	nameTched   bool
}

type spEngineModalState struct {
	nameSig *ui.Signal[string]
	urlSig  *ui.Signal[string]
	errSig  *ui.Signal[string]
}

type spDeleteConfirmState struct {
	appID   string
	appName string
}

type spDragReorderState struct {
	active    bool
	appID     string
	startWin  ui.Point
	curWin    ui.Point
	offsetX   float32
	offsetY   float32
	moved     bool
	suppressC bool
}

type spColorPair struct {
	bg s.Color
	fg s.Color
}

type spBgRenderKey struct {
	mode       string
	preset     string
	file       string
	blur       bool
	blurLevel  int
	darkBucket int
}

type startPageController struct {
	deps      *StartPageDeps
	openInput func(raw string)
	mem       StartPageSnapshot
	memSeq    int

	// 起始页专属空白搜索查询信号（与顶部地址栏历史 URL 彻底隔离，绝不残留旧网址）
	querySig *ui.Signal[string]
	revSig   *ui.Signal[uint64]
	editSig  *ui.Signal[bool]

	// 独立浮层/弹窗显隐开关（打开期间恒为 true，绝不因内部交互重挂载暗幕与卡片）
	engineMenuOpenSig  *ui.Signal[bool]
	bgPanelOpenSig     *ui.Signal[bool]
	ctxMenuOpenSig     *ui.Signal[bool]
	ctxMenuRevSig      *ui.Signal[uint64]
	appModalOpenSig    *ui.Signal[bool]
	engineModalOpenSig *ui.Signal[bool]
	delConfirmOpenSig  *ui.Signal[bool]

	// 供防闪烁回归测试断言的挂载计数（弹窗打开期间连续交互必须恒为 1）
	appModalMountCount    int
	bgPanelMountCount     int
	engineModalMountCount int

	engineAnchor ui.Element
	bgBtnAnchor  ui.Element
	ctxMenu      spCtxMenuState
	appModal     spAppModalState
	engineModal  spEngineModalState
	delConfirm   spDeleteConfirmState

	bgPressCancel  func()
	bgPressStart   ui.Point
	bgPressGen     uint64
	appPressCancel func()
	appPressStart  ui.Point
	appPressGen    uint64
	appLongFired   bool
	drag           spDragReorderState
	appEls         map[string]*ui.Element

	bgCacheKey  string
	bgCacheBmp  *ui.Bitmap
	iconCache   map[string]*ui.Bitmap
	iconMissing map[string]bool
	presetCache map[string]*ui.Bitmap
}

func newStartPageController(deps *StartPageDeps, openInput func(raw string)) *startPageController {
	return &startPageController{
		deps:               deps,
		openInput:          openInput,
		mem:                spDefaultSnapshot(),
		querySig:           ui.NewSignal(""),
		revSig:             ui.NewSignal[uint64](0),
		editSig:            ui.NewSignal(false),
		engineMenuOpenSig:  ui.NewSignal(false),
		bgPanelOpenSig:     ui.NewSignal(false),
		ctxMenuOpenSig:     ui.NewSignal(false),
		ctxMenuRevSig:      ui.NewSignal[uint64](0),
		appModalOpenSig:    ui.NewSignal(false),
		engineModalOpenSig: ui.NewSignal(false),
		delConfirmOpenSig:  ui.NewSignal(false),
		appEls:             map[string]*ui.Element{},
		iconCache:          map[string]*ui.Bitmap{},
		iconMissing:        map[string]bool{},
		presetCache:        map[string]*ui.Bitmap{},
		appModal: spAppModalState{
			urlSig:      ui.NewSignal(""),
			nameSig:     ui.NewSignal(""),
			modeSig:     ui.NewSignal(0),
			textSig:     ui.NewSignal(""),
			colorSig:    ui.NewSignal("blue"),
			iconFileSig: ui.NewSignal(""),
			fetchingSig: ui.NewSignal(false),
			errSig:      ui.NewSignal(""),
		},
		engineModal: spEngineModalState{
			nameSig: ui.NewSignal(""),
			urlSig:  ui.NewSignal(""),
			errSig:  ui.NewSignal(""),
		},
	}
}

func (c *startPageController) bumpLocal() {
	if c != nil {
		c.revSig.Set(c.revSig.Peek() + 1)
	}
}

func (c *startPageController) bumpEngineChanged() {
	c.bumpLocal()
	if c != nil && c.deps != nil && c.deps.OnEngineChanged != nil {
		c.deps.OnEngineChanged()
	}
}

func (c *startPageController) setEditMode(on bool) {
	if c == nil {
		return
	}
	if !on {
		c.cancelDrag()
	}
	if c.editSig.Peek() != on {
		c.editSig.Set(on)
	}
}

func (c *startPageController) editMode() bool { return c != nil && c.editSig.Peek() }

func (c *startPageController) consumeEscape() bool {
	if c == nil {
		return false
	}
	switch {
	case c.delConfirmOpenSig.Peek():
		c.delConfirmOpenSig.Set(false)
	case c.engineModalOpenSig.Peek():
		c.closeAddEngineModal()
	case c.appModalOpenSig.Peek():
		c.closeAppModal()
	case c.bgPanelOpenSig.Peek():
		c.bgPanelOpenSig.Set(false)
	case c.ctxMenuOpenSig.Peek():
		c.ctxMenuOpenSig.Set(false)
	case c.engineMenuOpenSig.Peek():
		c.engineMenuOpenSig.Set(false)
	case c.editSig.Peek():
		c.setEditMode(false)
	default:
		return false
	}
	return true
}

func (c *startPageController) resetTransient() {
	if c == nil {
		return
	}
	c.cancelBgLongPress()
	c.cancelAppLongPress()
	c.cancelDrag()
	c.engineMenuOpenSig.Set(false)
	c.bgPanelOpenSig.Set(false)
	c.ctxMenuOpenSig.Set(false)
	c.closeAppModal()
	c.closeAddEngineModal()
	c.delConfirmOpenSig.Set(false)
	if c.editSig.Peek() {
		c.editSig.Set(false)
	}
}

func (c *startPageController) closeLightPopovers() {
	c.ctxMenuOpenSig.Set(false)
	c.engineMenuOpenSig.Set(false)
	c.bgPanelOpenSig.Set(false)
}

func (c *startPageController) openContextMenu(st spCtxMenuState) {
	c.engineMenuOpenSig.Set(false)
	c.bgPanelOpenSig.Set(false)
	c.ctxMenu = st
	c.ctxMenuOpenSig.Set(true)
	c.ctxMenuRevSig.Set(c.ctxMenuRevSig.Peek() + 1)
}

func (c *startPageController) openAddAppModal() {
	c.closeLightPopovers()
	c.appModal.editID = ""
	c.appModal.urlSig.Set("")
	c.appModal.nameSig.Set("")
	c.appModal.modeSig.Set(0)
	c.appModal.textSig.Set("")
	c.appModal.colorSig.Set("blue")
	c.appModal.iconFileSig.Set("")
	c.appModal.fetchingSig.Set(false)
	c.appModal.fetchGen++
	c.appModal.errSig.Set("")
	c.appModal.nameTched = false
	c.appModalOpenSig.Set(true)
}

func (c *startPageController) openEditAppModal(app StartPageAppItem) {
	c.closeLightPopovers()
	c.appModal.editID = app.ID
	c.appModal.urlSig.Set(app.URL)
	c.appModal.nameSig.Set(app.Name)
	modeIdx := 0
	switch app.IconMode {
	case spIconModeText:
		modeIdx = 1
	case spIconModeImage:
		modeIdx = 2
	}
	c.appModal.modeSig.Set(modeIdx)
	c.appModal.textSig.Set(app.IconText)
	col := app.IconColor
	if col == "" {
		col = "blue"
	}
	c.appModal.colorSig.Set(col)
	c.appModal.iconFileSig.Set(app.IconFile)
	c.appModal.fetchingSig.Set(false)
	c.appModal.fetchGen++
	c.appModal.errSig.Set("")
	c.appModal.nameTched = true
	c.appModalOpenSig.Set(true)
}

func (c *startPageController) closeAppModal() {
	c.appModal.fetchingSig.Set(false)
	c.appModal.fetchGen++
	c.appModal.errSig.Set("")
	c.appModalOpenSig.Set(false)
}

func (c *startPageController) openAddEngineModal() {
	c.closeLightPopovers()
	c.engineModal.nameSig.Set("")
	c.engineModal.urlSig.Set("")
	c.engineModal.errSig.Set("")
	c.engineModalOpenSig.Set(true)
}

func (c *startPageController) closeAddEngineModal() {
	c.engineModal.errSig.Set("")
	c.engineModalOpenSig.Set(false)
}

func (c *startPageController) openBackgroundPanel() {
	c.ctxMenuOpenSig.Set(false)
	c.engineMenuOpenSig.Set(false)
	c.bgPanelOpenSig.Set(true)
}

func (c *startPageController) requestDeleteApp(app StartPageAppItem) {
	c.closeLightPopovers()
	c.delConfirm = spDeleteConfirmState{appID: app.ID, appName: app.Name}
	c.delConfirmOpenSig.Set(true)
}

func (c *startPageController) cancelBgLongPress() {
	c.bgPressGen++
	if c.bgPressCancel != nil {
		c.bgPressCancel()
		c.bgPressCancel = nil
	}
}

func (c *startPageController) cancelAppLongPress() {
	c.appPressGen++
	if c.appPressCancel != nil {
		c.appPressCancel()
		c.appPressCancel = nil
	}
}

func (c *startPageController) cancelDrag() {
	c.drag = spDragReorderState{}
}

func (c *startPageController) hasAnyOverlay() bool {
	return c.engineMenuOpenSig.Peek() ||
		c.bgPanelOpenSig.Peek() ||
		c.ctxMenuOpenSig.Peek() ||
		c.appModalOpenSig.Peek() ||
		c.engineModalOpenSig.Peek() ||
		c.delConfirmOpenSig.Peek()
}

func spRectContains(b ui.Rect, pt ui.Point) bool {
	return b.W > 0 && b.H > 0 && pt.X >= b.X && pt.X <= b.X+b.W && pt.Y >= b.Y && pt.Y <= b.Y+b.H
}

func (c *startPageController) pointHitsApp(pt ui.Point) bool {
	for _, ref := range c.appEls {
		if ref != nil && ref.Valid() && spRectContains(ref.Bounds(), pt) {
			return true
		}
	}
	return false
}

func (c *startPageController) pointHitsForeground(pt ui.Point) bool {
	if c.engineAnchor.Valid() && spRectContains(c.engineAnchor.Bounds(), pt) {
		return true
	}
	if c.bgBtnAnchor.Valid() && spRectContains(c.bgBtnAnchor.Bounds(), pt) {
		return true
	}
	return c.pointHitsApp(pt)
}

func (c *startPageController) loadIconBitmap(fileName string) *ui.Bitmap {
	if c == nil || fileName == "" || c.deps == nil || c.deps.LoadIconBitmap == nil {
		return nil
	}
	if bmp, ok := c.iconCache[fileName]; ok {
		return bmp
	}
	if c.iconMissing[fileName] {
		return nil
	}
	bmp := c.deps.LoadIconBitmap(fileName)
	if bmp == nil {
		c.iconMissing[fileName] = true
		return nil
	}
	c.iconCache[fileName] = bmp
	return bmp
}

func (c *startPageController) resolveBackgroundBitmap(k spBgRenderKey) *ui.Bitmap {
	if k.mode == spBgModeNone || c == nil || c.deps == nil || c.deps.ResolveBgBitmap == nil {
		return nil
	}
	cacheKey := fmt.Sprintf("%s|%s|%s|%v|%d|%d", k.mode, k.preset, k.file, k.blur, k.blurLevel, k.darkBucket)
	if c.bgCacheKey == cacheKey && c.bgCacheBmp != nil {
		return c.bgCacheBmp
	}
	bmp := c.deps.ResolveBgBitmap(k.mode, k.preset, k.file, k.blur, k.blurLevel, k.darkBucket == 1)
	c.bgCacheKey = cacheKey
	c.bgCacheBmp = bmp
	return bmp
}

func (c *startPageController) presetPreviewBitmap(preset string, dark bool) *ui.Bitmap {
	if c == nil || c.deps == nil || c.deps.PresetPreviewBitmap == nil {
		return nil
	}
	darkTag := "l"
	if dark {
		darkTag = "d"
	}
	key := preset + "|" + darkTag
	if bmp, ok := c.presetCache[key]; ok {
		return bmp
	}
	bmp := c.deps.PresetPreviewBitmap(preset, dark)
	if bmp != nil {
		c.presetCache[key] = bmp
	}
	return bmp
}

func (c *startPageController) pickImageAndStore(uiCtx *ui.Context, kind, title string, onSaved func(fileName string)) {
	if c == nil || c.deps == nil || c.deps.PickAndSaveImage == nil {
		return
	}
	notify := c.deps.NotifyToast
	c.deps.PickAndSaveImage(kind, title, func(fileName string) {
		spPostUI(uiCtx, func() {
			if onSaved != nil {
				onSaved(fileName)
			}
		})
	}, func(msg string) {
		if notify != nil && msg != "" {
			spPostUI(uiCtx, func() { notify(msg, true) })
		}
	})
}

func (c *startPageController) triggerFetchFavicon(uiCtx *ui.Context) {
	if c == nil || c.deps == nil || c.deps.FetchFavicon == nil {
		return
	}
	rawURL := strings.TrimSpace(c.appModal.urlSig.Peek())
	if rawURL == "" {
		c.appModal.errSig.Set(locales.BrowserStartAppInvalid())
		return
	}
	c.appModal.fetchGen++
	gen := c.appModal.fetchGen
	c.appModal.fetchingSig.Set(true)
	c.appModal.errSig.Set("")
	notify := c.deps.NotifyToast
	c.deps.FetchFavicon(rawURL, func(savedFile string) {
		spPostUI(uiCtx, func() {
			if c.appModal.fetchGen != gen {
				return
			}
			c.appModal.fetchingSig.Set(false)
			if savedFile == "" {
				if notify != nil {
					notify(locales.BrowserStartAppFetchFailed(), false)
				}
				return
			}
			delete(c.iconMissing, savedFile)
			delete(c.iconCache, savedFile)
			c.appModal.iconFileSig.Set(savedFile)
			c.appModal.modeSig.Set(2)
			if notify != nil {
				notify(locales.BrowserStartAppFetchDone(), false)
			}
		})
	}, func(_ string) {
		spPostUI(uiCtx, func() {
			if c.appModal.fetchGen != gen {
				return
			}
			c.appModal.fetchingSig.Set(false)
			if notify != nil {
				notify(locales.BrowserStartAppFetchFailed(), false)
			}
		})
	})
}

func spPostUI(uiCtx *ui.Context, fn func()) {
	if fn == nil {
		return
	}
	if uiCtx != nil {
		uiCtx.Post(fn)
		return
	}
	fn()
}

func spModeFromIndex(idx int) string {
	switch idx {
	case 1:
		return spIconModeText
	case 2:
		return spIconModeImage
	default:
		return spIconModeAuto
	}
}

// resolveStartPageIconSwatch 将 8 枚语义色盘键名映射为高区分度深沉质底 + 纯白高对比前景（零硬编码 #hex）。
func resolveStartPageIconSwatch(cur theme.Palette, key string) spColorPair {
	fg := s.RGB(255, 255, 255)
	darken := theme.Lerp(0.20, 0.06, cur.DarkMix)
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "indigo":
		return spColorPair{bg: cur.Accent.MixOklab(cur.Violet, 0.45).MixOklab(cur.Ink, darken), fg: fg}
	case "violet":
		return spColorPair{bg: cur.Violet.MixOklab(cur.Ink, theme.Lerp(0.30, 0.10, cur.DarkMix)), fg: fg}
	case "emerald":
		return spColorPair{bg: cur.Ok.MixOklab(cur.Ink, darken), fg: fg}
	case "cyan":
		return spColorPair{bg: cur.Accent.MixOklab(cur.Ok, 0.48).MixOklab(cur.Ink, darken), fg: fg}
	case "amber":
		return spColorPair{bg: cur.Warning.MixOklab(cur.Danger, 0.25).MixOklab(cur.Ink, darken), fg: fg}
	case "rose":
		return spColorPair{bg: cur.Chart5.MixOklab(cur.Danger, 0.35).MixOklab(cur.Ink, darken), fg: fg}
	case "slate":
		return spColorPair{bg: cur.Ink.MixOklab(cur.Shell, theme.Lerp(0.26, 0.62, cur.DarkMix)), fg: fg}
	default:
		return spColorPair{bg: cur.Accent.MixOklab(cur.Ink, theme.Lerp(0.08, 0.0, cur.DarkMix)), fg: fg}
	}
}
