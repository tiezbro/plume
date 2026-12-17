// sticky_stack.go 提供与业务解耦的两级透明吸顶纯几何推挤计算引擎与纯 GPU 硬件 ClipInset 区隔控制器。
package layout

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// StickyBand 描述滚动列表内单个参与两级透明吸顶的分组（L1 大分区或 L2 子分组）在当前帧的几何快照。
type StickyBand struct {
	ID         string  // 唯一标识（如 L1: "pinned"/"projects"/"recent"，L2: projectID）
	ParentID   string  // L2 所属的 L1 ID；L1 自身留空
	Open       bool    // 当前逻辑展开态；点击收起瞬间立即为 false，杜绝折叠动画期间吸顶槽残留或挖错下方分区
	HeadY      float32 // 列表流内原标题槽的窗口顶边 Y
	HeadH      float32 // 列表流内原标题槽高度（通常 L1=28, L2=32）
	WrapBottom float32 // 整个分组容器的窗口底边 Y（不含与下一组间隔外边距）
	Height     float32 // 在顶层吸顶槽中呈现的固定高度
	HasNextL2  bool    // 仅对 L2 有效：同 L1 下后续是否仍有其他兄弟 L2（决定在 L1 下沿单独推走还是随 L1 整体推走）
}

// StickyLayout 描述当前帧两级透明吸顶槽与底层 ScrollView Alpha 遮罩的精确布局结果。
type StickyLayout struct {
	L1ID         string  // 当前吸顶的一级大分区 ID（空表示无吸顶）
	L2ID         string  // 当前吸顶的二级子分组 ID（仅在 L1 激活时可能非空）
	L1Height     float32 // 当前一级吸顶高度
	L2Height     float32 // 当前二级吸顶高度
	GroupPushY   float32 // <= 0：整体（L1 或 L1+L2）向上推离滚动区顶边（y=0）的位移
	L2PushY      float32 // <= 0：L1 静止时，L2 向上推入 L1 下沿（y=L1Height）的位移
	TopClear     float32 // 底层 ScrollView 顶部完全透明挖空高度（严格覆盖当前可见吸顶总高，防透字叠印）
	TopFade      float32 // 底层 ScrollView 紧接挖空之下的柔和 Alpha 羽化高度
	BotFade      float32 // 底层 ScrollView 底缘柔和 Alpha 羽化高度
	OuterTopFade float32 // 顶层外槽顶部渐进羽化高度（GroupPushY < 0 时在实底模式下消除顶边硬切）
	L2TopFade    float32 // 二级槽顶部渐进羽化高度（L2PushY < 0 时在实底模式下于 L1 下沿柔和消融）
}

const (
	stickyBaseTopFade  float32 = 14
	stickySteadyFade   float32 = 16
	stickyPushingFade  float32 = 8
	stickyBottomFade   float32 = 22
	stickyOuterFadeMax float32 = 14
	stickyL2FadeMax    float32 = 12
)

func quantizeFadeUp2(v float32) float32 {
	if v <= 0.5 {
		return 0
	}
	q := (int(v+1.99) + 1) &^ 1
	return float32(q)
}

func quantizeClearUp2(v float32) float32 {
	if v <= 0.5 {
		return 0
	}
	return float32((int(v+1.99) + 1) &^ 1)
}

// ComputeTwoLevelSticky 基于滚动视口顶边、滚动偏移与已注册的一级/二级分组几何快照，
// 纯计算两级透明吸顶归属、推挤位移（GroupPushY/L2PushY）以及底/顶层柔和 Alpha 羽化遮罩参数。
func ComputeTwoLevelSticky(topY, scrollY, maxY float32, l1s, l2s []StickyBand) StickyLayout {
	var out StickyLayout
	if maxY-scrollY > 0.5 {
		out.BotFade = min(stickyBottomFade, max(float32(0), maxY-scrollY))
	}
	if scrollY <= 0.5 {
		return out
	}

	// 预先计算每个 L1 下属所有子项的最大有效底边（不含末项外边距），
	// 使末项推离顶边时 L1 同步干净退场，避免末项退出后 L1 因尾部 8px Margin 闪回。
	var activeL1 StickyBand
	hasL1 := false
	for _, b := range l1s {
		if !b.Open || b.HeadH <= 0 || b.Height <= 0 {
			continue
		}
		if b.WrapBottom-(b.HeadY+b.HeadH) <= 2 {
			continue
		}
		effBottom := b.WrapBottom
		hasAnyL2 := false
		var maxL2Bottom float32
		for _, sub := range l2s {
			if sub.ParentID == b.ID && sub.WrapBottom > 0 {
				hasAnyL2 = true
				if sub.WrapBottom > maxL2Bottom {
					maxL2Bottom = sub.WrapBottom
				}
			}
		}
		if hasAnyL2 && maxL2Bottom < effBottom {
			effBottom = maxL2Bottom
		}
		if b.HeadY <= topY+0.5 && effBottom > topY+0.5 {
			activeL1 = b
			activeL1.WrapBottom = effBottom
			hasL1 = true
		}
	}
	if !hasL1 {
		out.TopFade = min(stickyBaseTopFade, max(float32(0), scrollY))
		return out
	}

	out.L1ID = activeL1.ID
	out.L1Height = activeL1.Height

	// 在激活的 L1 下查找当前吸顶的展开态二级子分组（停靠于 y = L1Height）。
	l2Top := topY + activeL1.Height
	var activeL2 StickyBand
	hasL2 := false
	for _, sub := range l2s {
		if sub.ParentID != activeL1.ID || !sub.Open || sub.HeadH <= 0 || sub.Height <= 0 {
			continue
		}
		if sub.WrapBottom-(sub.HeadY+sub.HeadH) <= 2 {
			continue
		}
		// 若同 L1 下后面还有兄弟项目，该 L2 在 L1 下沿（l2Top）推走退场；
		// 若已是末项目，则与 L1 绑定为整体一起推离滚动区顶边（topY）。
		exitLine := topY + 0.5
		if sub.HasNextL2 {
			exitLine = l2Top + 0.5
		}
		if sub.HeadY <= l2Top+0.5 && sub.WrapBottom > exitLine {
			activeL2 = sub
			hasL2 = true
		}
	}

	if hasL2 {
		out.L2ID = activeL2.ID
		out.L2Height = activeL2.Height
		stackH := activeL1.Height + activeL2.Height
		if activeL2.HasNextL2 {
			// 多项目间切换：顶部 L1 稳稳不动，旧项目在 L1 下沿被新项目向上柔和推走。
			if rem := activeL2.WrapBottom - (topY + stackH); rem < 0 {
				out.L2PushY = max(-activeL2.Height, rem)
			}
		} else {
			// 末项目到达分区尾：L1 与末项目作为整体（stackH）一起向上柔和推走，迎接下一大分区。
			if rem := activeL2.WrapBottom - (topY + stackH); rem < 0 {
				out.GroupPushY = max(-stackH, rem)
			}
		}
	} else {
		// 单层 L1 吸顶（置顶 / 聊天 / 或无展开吸顶项目的项目分区）：到区尾柔和上推。
		if rem := activeL1.WrapBottom - (topY + activeL1.Height); rem < 0 {
			out.GroupPushY = max(-activeL1.Height, rem)
		}
	}

	// 计算吸顶区当前真实可见总高度，严格作为底层 ScrollView 的顶部 Alpha=0 挖空高度（绝不提前撤除防叠字）。
	stackH := out.L1Height + out.L2Height
	visH := max(float32(0), stackH+out.GroupPushY+out.L2PushY)
	pushing := out.GroupPushY < -0.5 || out.L2PushY < -0.5
	if pushing {
		out.TopClear = quantizeClearUp2(visH + 1)
		out.TopFade = min(stickyPushingFade, max(float32(0), scrollY))
	} else {
		out.TopClear = stackH
		out.TopFade = min(stickySteadyFade, max(float32(0), scrollY))
	}
	if out.GroupPushY < -0.5 {
		out.OuterTopFade = quantizeFadeUp2(min(stickyOuterFadeMax, -out.GroupPushY))
	}
	if out.L2PushY < -0.5 {
		out.L2TopFade = quantizeFadeUp2(min(stickyL2FadeMax, -out.L2PushY))
	}
	return out
}

// RevealStickyCollapseTarget 计算点击吸顶分组头折叠该分组时应锚回的滚动偏移：
// 当原标题已滚出视口上方（headY < topY+anchorOff）时返回目标滚动 Y（紧贴顶部时归零保留顶距），
// 确保折叠后的标题原地留在视野与指针下方，用户可直接原位再次展开。
func RevealStickyCollapseTarget(topY, scrollY, anchorOff, headY float32) (float32, bool) {
	if headY >= topY+anchorOff-0.5 {
		return scrollY, false
	}
	target := max(float32(0), scrollY+(headY-(topY+anchorOff)))
	if anchorOff == 0 && target <= 10 {
		target = 0
	}
	return target, true
}

type stickyRegEntry struct {
	id, parentID   string
	headEl, wrapEl ui.Element
	height         float32
	isOpen         func() bool
	hasNext        bool
}

// StickyPair 描述当前激活的一级与二级吸顶 ID 及其高度。
type StickyPair struct {
	L1ID, L2ID string
	L1H, L2H   float32
}

// TwoLevelStickyController 封装通用的两级透明吸顶与硬件 ClipInset 区隔控制器，零业务依赖且零 Element.Mask，可供侧栏等长列表复用。
type TwoLevelStickyController struct {
	scroll                  *ui.ScrollState
	revFn                   func() uint64
	livePosFn               func() (float32, float32)
	scrollEl                ui.Element
	scrollSize              ui.Reader[ui.Size]
	Pair                    *ui.Signal[StickyPair]
	GroupPushY, L2PushY     *ui.Signal[float32]
	OuterTopFade, L2TopFade *ui.Signal[float32]
	TopClear                *ui.Signal[float32]
	TopFade, BotFade        *ui.Signal[float32]
	l1Entries, l2Entries    []stickyRegEntry
}

func (st *TwoLevelStickyController) bindLivePos(fn func() (float32, float32)) {
	st.livePosFn = fn
}

func (st *TwoLevelStickyController) readLiveScroll() (float32, float32) {
	if st.livePosFn != nil {
		return st.livePosFn()
	}
	if st.scroll != nil {
		return ui.Untrack(st.scroll.Y), ui.Untrack(st.scroll.MaxY)
	}
	return 0, 0
}

// NewTwoLevelStickyController 创建两级透明吸顶控制器，绑定滚动状态与外部结构/折叠变更版本号读取器。
func NewTwoLevelStickyController(scroll *ui.ScrollState, revFn func() uint64) *TwoLevelStickyController {
	return &TwoLevelStickyController{
		scroll:       scroll,
		revFn:        revFn,
		Pair:         ui.NewSignal(StickyPair{}),
		GroupPushY:   ui.NewSignal[float32](0),
		L2PushY:      ui.NewSignal[float32](0),
		OuterTopFade: ui.NewSignal[float32](0),
		L2TopFade:    ui.NewSignal[float32](0),
		TopClear:     ui.NewSignal[float32](0),
		TopFade:      ui.NewSignal[float32](0),
		BotFade:      ui.NewSignal[float32](0),
	}
}

// AttachScroll 绑定目标 ScrollView 并挂载纯 GPU 硬件整数 ClipInset（顶部让出吸顶槽占高，零 Element.Mask、零 CPU ClipMask）。
func (st *TwoLevelStickyController) AttachScroll(sc ui.Element) {
	st.scrollEl = sc
	st.scrollSize = sc.Size()
	sc.Style(s.ClipInset(func() s.Inset {
		if tc := st.TopClear.Get(); tc > 0.5 {
			return s.Inset{Top: float32(math.Ceil(float64(tc)))}
		}
		return s.Inset{}
	}))
	c := ui.Current()
	ui.Watch(func() [4]float32 {
		sy, maxY, rev := float32(0), float32(0), float32(0)
		if st.scroll != nil {
			sy, maxY = st.scroll.Y(), st.scroll.MaxY()
		}
		if st.revFn != nil {
			rev = float32(st.revFn())
		}
		return [4]float32{sy, maxY, st.scrollSize.Get().Height, rev}
	}, func(_, _ [4]float32) {
		st.Sync()
		c.Post(st.Sync)
	})
	c.Post(st.Sync)
}

// ResetEntries 在列表树重建前清空旧分组注册项。
func (st *TwoLevelStickyController) ResetEntries() {
	st.l1Entries = st.l1Entries[:0]
	st.l2Entries = st.l2Entries[:0]
}

// RegisterL1 登记一级大分区标题与容器；同 ID 重复登记时原地更新句柄，兼容 ui.For 保活复用。
func (st *TwoLevelStickyController) RegisterL1(id string, headEl, wrapEl ui.Element, height float32, isOpen func() bool) {
	entry := stickyRegEntry{id: id, headEl: headEl, wrapEl: wrapEl, height: height, isOpen: isOpen}
	for i := range st.l1Entries {
		if st.l1Entries[i].id == id {
			st.l1Entries[i] = entry
			return
		}
	}
	st.l1Entries = append(st.l1Entries, entry)
}

// UnregisterL1 移除已卸载的一级大分区登记项；仅在当前句柄匹配 wrapEl 时移除，避免旧清理误删新挂载项。
func (st *TwoLevelStickyController) UnregisterL1(id string, wrapEl ui.Element) {
	for i := range st.l1Entries {
		if st.l1Entries[i].id == id {
			if st.l1Entries[i].wrapEl != wrapEl {
				return
			}
			st.l1Entries = append(st.l1Entries[:i], st.l1Entries[i+1:]...)
			return
		}
	}
}

// RegisterL2 登记二级子分组标题与容器。
func (st *TwoLevelStickyController) RegisterL2(parentID, id string, headEl, wrapEl ui.Element, height float32, isOpen func() bool, hasNext bool) {
	st.l2Entries = append(st.l2Entries, stickyRegEntry{id: id, parentID: parentID, headEl: headEl, wrapEl: wrapEl, height: height, isOpen: isOpen, hasNext: hasNext})
}

// IsL1Captured 报告指定一级分区是否正由顶层吸顶槽接管。
func (st *TwoLevelStickyController) IsL1Captured(id string) bool { return st.Pair.Get().L1ID == id }

// IsL2Captured 报告指定二级子分组是否正由二级吸顶槽接管。
func (st *TwoLevelStickyController) IsL2Captured(id string) bool { return st.Pair.Get().L2ID == id }

func snapshotStickyEntries(entries []stickyRegEntry) []StickyBand {
	out := make([]StickyBand, 0, len(entries))
	for _, e := range entries {
		if !e.headEl.Valid() || !e.wrapEl.Valid() {
			continue
		}
		// 使用 LayoutBounds 同步读取当前帧 xe.scrollY 后的真实排版坐标，且不被橡皮筋 LivePose 干扰。
		hr, wr := e.headEl.LayoutBounds(), e.wrapEl.LayoutBounds()
		if hr.H <= 0 || wr.H <= 0 {
			continue
		}
		open := e.isOpen == nil || e.isOpen()
		out = append(out, StickyBand{
			ID: e.id, ParentID: e.parentID, Open: open,
			HeadY: hr.Y, HeadH: hr.H, WrapBottom: wr.Y + wr.H,
			Height: e.height, HasNextL2: e.hasNext,
		})
	}
	return out
}

// Sync 基于最新布局与滚动位置复算两级吸顶槽状态并刷新底层 ScrollView Alpha 挖空与羽化遮罩。
func (st *TwoLevelStickyController) Sync() {
	sy, maxY := st.readLiveScroll()
	st.SyncAt(sy, maxY)
}

// SyncAt 在帧绘制前按指定实时滚动位置（scrollY, maxY）同步复算两级吸顶与裁剪遮罩，
// 消除 ScrollState.afterPresent 晚 1 帧回写引发的高速滚动跳位与虚影。
func (st *TwoLevelStickyController) SyncAt(sy, maxY float32) {
	if !st.scrollEl.Valid() || st.scroll == nil {
		return
	}
	scb := st.scrollEl.LayoutBounds()
	if scb.H <= 1 {
		return
	}
	l1Bands := snapshotStickyEntries(st.l1Entries)
	if len(st.l1Entries) > 0 && len(l1Bands) == 0 {
		// 因为树结构刚重建时新注册分组头尚未经历首次排版（Bounds.H == 0），若此刻用空切片写回
		// Pair 与 TopClear 会造成吸顶条与顶部裁剪 1 帧闪空，所以保留上一帧状态等待 c.Post(st.Sync) 接管。
		return
	}
	lay := ComputeTwoLevelSticky(scb.Y, sy, maxY, l1Bands, snapshotStickyEntries(st.l2Entries))

	nextPair := StickyPair{L1ID: lay.L1ID, L2ID: lay.L2ID, L1H: lay.L1Height, L2H: lay.L2Height}
	if st.Pair.Peek() != nextPair {
		st.Pair.Set(nextPair)
	}
	if st.GroupPushY.Peek() != lay.GroupPushY {
		st.GroupPushY.Set(lay.GroupPushY)
	}
	if st.L2PushY.Peek() != lay.L2PushY {
		st.L2PushY.Set(lay.L2PushY)
	}
	if st.OuterTopFade.Peek() != lay.OuterTopFade {
		st.OuterTopFade.Set(lay.OuterTopFade)
	}
	if st.L2TopFade.Peek() != lay.L2TopFade {
		st.L2TopFade.Set(lay.L2TopFade)
	}
	if st.TopClear.Peek() != lay.TopClear {
		st.TopClear.Set(lay.TopClear)
	}
	if st.TopFade.Peek() != lay.TopFade {
		st.TopFade.Set(lay.TopFade)
	}
	if st.BotFade.Peek() != lay.BotFade {
		st.BotFade.Set(lay.BotFade)
	}
}

// RevealCollapsed 在用户直接点击顶层吸顶分组头折叠该分组时，把滚动视口锚回原标题原位，
// 确保折叠后的标题停留在视野与指针下方，可直接原位再次点击展开。
func (st *TwoLevelStickyController) RevealCollapsed(isL2 bool, id string) {
	if st.scroll == nil || !st.scrollEl.Valid() {
		return
	}
	entries, anchorOff := st.l1Entries, float32(0)
	if isL2 {
		entries, anchorOff = st.l2Entries, 28
	}
	sy, maxY := st.readLiveScroll()
	for _, e := range entries {
		if e.id == id && e.headEl.Valid() {
			if hr := e.headEl.LayoutBounds(); hr.H > 0 {
				if target, ok := RevealStickyCollapseTarget(st.scrollEl.LayoutBounds().Y, sy, anchorOff, hr.Y); ok {
					st.scrollEl.ScrollTo(0, target)
					st.SyncAt(target, maxY)
				}
			}
			return
		}
	}
}
