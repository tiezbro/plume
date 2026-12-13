// scroll_lock.go 实现内嵌滚动区与代码编辑器的滚动防穿透状态锁，避免滚轮误触外层容器。
package kit

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	// nestedScrollIdleGap 区分“同一波连续滚动推到边界”与“停顿后再次主动滚动”。
	nestedScrollIdleGap = 220 * time.Millisecond
	// nestedScrollMomentumGap 容忍连续惯性帧间隔（macOS 触控板惯性约 8–16ms 一帧）。
	nestedScrollMomentumGap = 500 * time.Millisecond
	// nestedScrollWheelGlideWindow 覆盖 MyGo 鼠标滚轮平滑动画时长（150ms），避免连滚提前穿透外层。
	nestedScrollWheelGlideWindow = 160 * time.Millisecond
)

// NestedScrollLock 阻止内嵌滚动区在单次滑动或惯性滑到底/到顶时顺带滚走外层容器；
// 仅在停顿后或惯性结束后再次主动滚动时才放行给外层容器。
type NestedScrollLock struct {
	lockDir         int
	lastEventAt     time.Time
	lastWasMomentum bool
	glideDir        int
	glideTarget     float64
	glideUntil      time.Time
	lastPos         float64
	posInit         bool
	pendingDir      int
	pendingStart    float64
	pendingDelta    float64
	boundaryDir     int
	boundaryPos     float64
}

// GuardNestedScroll 为标准 ui.ScrollView 容器附加防穿透滚动锁（可选传入外部已绑定的 *ui.ScrollState）。
func GuardNestedScroll(sc ui.Element, state ...*ui.ScrollState) {
	var st *ui.ScrollState
	if len(state) > 0 && state[0] != nil {
		st = state[0]
	} else {
		st = ui.NewScrollState()
		sc.TrackScroll(st)
	}
	c := ui.Current()
	lock := &NestedScrollLock{}
	sc.OnScroll(func(ev ui.ScrollEvent) bool {
		return lock.HandleScroll(ev, c.Now(), float64(st.Y()), float64(st.MaxY()))
	})
}

// GuardNestedEditorScroll 为带独立滚动偏移的编辑器或 Diff 视图附加防穿透滚动锁。
// 注意 MyGo 1.0 中 editor.View/DiffView 通过 Placer 挂在 Pass 2 滚动分发，而外层普通容器的 OnScroll 位于 Pass 1；
// 因此这里通过追踪前一次放行后的实际位移增量精准探测编辑器的上下边界，未触界时放行给内层编辑器，触界后锁定同波连滚直至停顿。
func GuardNestedEditorScroll(box ui.Element, scrollY func() float64) {
	c := ui.Current()
	lock := &NestedScrollLock{}
	if scrollY != nil {
		lock.ObservePosition(c.Now(), scrollY())
		box.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			lock.ObservePosition(c.Now(), scrollY())
		})
	}
	box.OnScroll(func(ev ui.ScrollEvent) bool {
		if scrollY == nil {
			return lock.HandleBubbledScroll(ev, c.Now(), 0)
		}
		return lock.HandleEditorPreScroll(ev, c.Now(), scrollY())
	})
}

func isVerticalScrollEvent(ev ui.ScrollEvent) bool {
	if ev.DY == 0 {
		return false
	}
	// Shift + 滚轮在 MyGo 内会被转成横向滚动，不纳入竖向边界锁。
	if ev.Mods&ui.Shift != 0 && ev.DX == 0 {
		return false
	}
	return true
}

// HandleScroll 处理标准滚动容器的滚轮事件，返回 true 表示由内层吞掉、不向外层冒泡。
func (l *NestedScrollLock) HandleScroll(ev ui.ScrollEvent, now time.Time, pos, maxY float64) bool {
	if !isVerticalScrollEvent(ev) {
		return false
	}
	if maxY <= 0.5 {
		l.lockDir = 0
		l.glideDir = 0
		return false
	}
	dir := 1
	if ev.DY < 0 {
		dir = -1
	}

	effectivePos := pos
	if !ev.Precise && l.glideDir == dir && now.Before(l.glideUntil) {
		if dir > 0 && l.glideTarget > effectivePos {
			effectivePos = l.glideTarget
		} else if dir < 0 && l.glideTarget < effectivePos {
			effectivePos = l.glideTarget
		}
	}

	canMove := (dir > 0 && effectivePos < maxY-0.5) || (dir < 0 && effectivePos > 0.5)
	if canMove {
		l.lockDir = dir
		l.lastEventAt = now
		l.lastWasMomentum = ev.Momentum
		if !ev.Precise {
			l.glideDir = dir
			l.glideTarget = max(0, min(effectivePos+float64(ev.DY), maxY))
			l.glideUntil = now.Add(nestedScrollWheelGlideWindow)
		} else {
			l.glideDir = 0
		}
		return false
	}

	return l.handleBoundaryHit(ev, now, dir)
}

// ObservePosition 追踪子编辑器外部滚动位置变化以推断最近一次主动滑动方向。
func (l *NestedScrollLock) ObservePosition(now time.Time, pos float64) {
	if !l.posInit {
		l.lastPos = pos
		l.posInit = true
		return
	}
	delta := pos - l.lastPos
	if delta > 0.5 {
		l.lockDir = 1
		l.lastEventAt = now
		l.lastWasMomentum = false
		l.lastPos = pos
	} else if delta < -0.5 {
		l.lockDir = -1
		l.lastEventAt = now
		l.lastWasMomentum = false
		l.lastPos = pos
	}
}

// HandleBubbledScroll 在子编辑器滚动冒泡到外层前决定是否拦截惯性或紧邻边界帧。
func (l *NestedScrollLock) HandleBubbledScroll(ev ui.ScrollEvent, now time.Time, pos float64) bool {
	if !isVerticalScrollEvent(ev) {
		return false
	}
	l.ObservePosition(now, pos)
	dir := 1
	if ev.DY < 0 {
		dir = -1
	}
	return l.handleBoundaryHit(ev, now, dir)
}

// HandleEditorPreScroll 在 Pass 1 截获编辑器容器滚轮：结合上一次放行后的位移增量判定编辑器是否已顶到边界，
// 未触界时放行给 Pass 2 的 editor.View/DiffView 正常滚动，触界后拦截同波连滚与惯性帧，停顿后放行给外层滚动容器。
func (l *NestedScrollLock) HandleEditorPreScroll(ev ui.ScrollEvent, now time.Time, pos float64) bool {
	if !isVerticalScrollEvent(ev) {
		return false
	}
	dir := 1
	absDY := float64(ev.DY)
	if ev.DY < 0 {
		dir = -1
		absDY = -absDY
	}
	if l.pendingDir != 0 {
		moved := (pos - l.pendingStart) * float64(l.pendingDir)
		if moved < l.pendingDelta-0.5 || (l.pendingDir < 0 && pos <= 0.5) {
			l.boundaryDir = l.pendingDir
			l.boundaryPos = pos
		} else {
			l.boundaryDir = 0
		}
		l.pendingDir = 0
	}
	l.ObservePosition(now, pos)

	atBoundary := (dir < 0 && pos <= 0.5) ||
		(l.boundaryDir == dir && ((dir > 0 && pos >= l.boundaryPos-0.5) || (dir < 0 && pos <= l.boundaryPos+0.5)))
	if atBoundary {
		return l.handleBoundaryHit(ev, now, dir)
	}
	if l.boundaryDir != 0 && l.boundaryDir != dir {
		l.boundaryDir = 0
	}
	l.lockDir = dir
	l.lastEventAt = now
	l.lastWasMomentum = ev.Momentum
	l.pendingDir = dir
	l.pendingStart = pos
	l.pendingDelta = absDY
	return false
}

func (l *NestedScrollLock) handleBoundaryHit(ev ui.ScrollEvent, now time.Time, dir int) bool {
	reset := func() bool {
		l.lockDir, l.lastWasMomentum, l.glideDir = 0, false, 0
		return false
	}
	if l.lockDir != dir {
		return reset()
	}
	gap := now.Sub(l.lastEventAt)
	if ev.Momentum {
		if gap < nestedScrollMomentumGap {
			l.lastEventAt, l.lastWasMomentum = now, true
			return true
		}
		return reset()
	}
	if l.lastWasMomentum || gap >= nestedScrollIdleGap {
		return reset()
	}
	l.lastEventAt, l.lastWasMomentum = now, false
	return true
}

// EnsureScroll 惰性初始化 *ui.ScrollState，避免 MyGo 1.0 零值 ScrollState 在首帧前访问触发 nil 信号解引用。
func EnsureScroll(dst **ui.ScrollState) *ui.ScrollState {
	if dst == nil {
		return nil
	}
	if *dst == nil {
		*dst = ui.NewScrollState()
	}
	return *dst
}

// ScrollY 安全读取滚动纵坐标（nil 时返回 0）。
func ScrollY(st *ui.ScrollState) float32 {
	if st == nil {
		return 0
	}
	return st.Y()
}

// ScrollMaxY 安全读取滚动纵向最大可滚距离（nil 时返回 0）。
func ScrollMaxY(st *ui.ScrollState) float32 {
	if st == nil {
		return 0
	}
	return st.MaxY()
}

type mountClone[S any] struct {
	state S
	token uint64
}

type mountGroup[S any] struct {
	owner  string
	token  uint64
	clones map[string]*mountClone[S]
}

type mountRegistry[S comparable] struct {
	groups sync.Map // S -> *mountGroup[S]（单个 State 归属单一 UI 线程，sync.Map 隔离跨测试并发）
}

type diffLayoutSlot struct {
	layout editor.DiffLayout
	rev    *ui.Signal[uint64]
	token  uint64
}

var (
	editorMounts   = &mountRegistry[*editor.State]{}
	diffMounts     = &mountRegistry[*editor.DiffState]{}
	diffLayoutSigs sync.Map // *editor.DiffState -> *diffLayoutSlot（单实例归属单一 UI 线程，sync.Map 隔离跨测试并发）
)

func bindDiffLayoutSlot(st *editor.DiffState) *diffLayoutSlot {
	if st == nil {
		return nil
	}
	tok := uint64(1)
	if prev, ok := diffLayoutSigs.Load(st); ok {
		tok = prev.(*diffLayoutSlot).token + 1
	}
	slot := &diffLayoutSlot{
		layout: st.Layout,
		rev:    ui.NewSignal(uint64(0)),
		token:  tok,
	}
	diffLayoutSigs.Store(st, slot)
	ui.OnCleanup(func() {
		if cur, ok := diffLayoutSigs.Load(st); ok && cur.(*diffLayoutSlot).token == tok {
			diffLayoutSigs.Delete(st)
		}
	})
	return slot
}

// RefreshDiffState 刷新已挂载的 *editor.DiffState：
// 因为 MyGo 的 editor.DiffView 仅在挂载期按 Layout 创建或卸载旧侧编辑器与中缝，
// 当 Layout 在 DiffSplit 与 DiffUnified 之间切换时，必须递增布局信号以触发 kit.DiffView 原地重建；
// 若 Layout 未变化则仅调用 st.Refresh() 保持零重建刷新。
func RefreshDiffState(st *editor.DiffState) {
	if st == nil {
		return
	}
	if cur, ok := diffLayoutSigs.Load(st); ok {
		slot := cur.(*diffLayoutSlot)
		if slot.layout != st.Layout {
			slot.layout = st.Layout
			slot.rev.Set(slot.rev.Peek() + 1)
			return
		}
	}
	st.Refresh()
}

func (r *mountRegistry[S]) groupFor(src S, create bool) *mountGroup[S] {
	if v, ok := r.groups.Load(src); ok {
		return v.(*mountGroup[S])
	}
	if !create {
		return nil
	}
	actual, _ := r.groups.LoadOrStore(src, &mountGroup[S]{})
	return actual.(*mountGroup[S])
}

func (r *mountRegistry[S]) acquire(paneID string, src S, cloneFn func(S) S, onCloneRelease func(src, clone S)) S {
	if paneID == "" {
		paneID = "default"
	}
	g := r.groupFor(src, true)
	if g.owner == "" || g.owner == paneID {
		g.owner, g.token = paneID, g.token+1
		tok := g.token
		ui.OnCleanup(func() {
			if g.owner == paneID && g.token == tok {
				g.owner = ""
				if len(g.clones) == 0 {
					r.groups.Delete(src)
				}
			}
		})
		return src
	}
	clone := cloneFn(src)
	if g.clones == nil {
		g.clones = map[string]*mountClone[S]{}
	}
	tok := uint64(1)
	if prev := g.clones[paneID]; prev != nil {
		tok = prev.token + 1
	}
	g.clones[paneID] = &mountClone[S]{state: clone, token: tok}
	ui.OnCleanup(func() {
		if onCloneRelease != nil {
			onCloneRelease(src, clone)
		}
		if slot := g.clones[paneID]; slot != nil && slot.token == tok {
			delete(g.clones, paneID)
		}
		if g.owner == "" && len(g.clones) == 0 {
			r.groups.Delete(src)
		}
	})
	return clone
}

func (r *mountRegistry[S]) clonesOf(src S) []S {
	g := r.groupFor(src, false)
	if g == nil || len(g.clones) == 0 {
		return nil
	}
	out := make([]S, 0, len(g.clones))
	for _, slot := range g.clones {
		out = append(out, slot.state)
	}
	return out
}

// AcquireEditorState 按窗格标识获取可安全挂载的 *editor.State：单窗格或同窗格重挂零克隆复用 src，多窗格并发自动隔离。
func AcquireEditorState(paneID string, src *editor.State) *editor.State {
	if src == nil {
		return nil
	}
	initY, initX := src.ScrollY(), src.ScrollX()
	return editorMounts.acquire(paneID, src, cloneEditorState, func(s, clone *editor.State) {
		if y := clone.ScrollY(); y != initY {
			s.SetScrollY(y)
		}
		if x := clone.ScrollX(); x != initX {
			s.SetScrollX(x)
		}
	})
}

// SyncEditorClones 将 src 上的视觉与高亮字段同步到所有并发挂载的副窗格副本并触发重绘。
func SyncEditorClones(src *editor.State) {
	if src == nil {
		return
	}
	for _, dst := range editorMounts.clonesOf(src) {
		dst.Theme, dst.Font, dst.LineHeight = src.Theme, src.Font, src.LineHeight
		dst.SoftWrap, dst.LineNumbers, dst.ReadOnly = src.SoftWrap, src.LineNumbers, src.ReadOnly
		dst.LineBackgrounds, dst.TextBackgrounds, dst.GutterMarks = src.LineBackgrounds, src.TextBackgrounds, src.GutterMarks
		dst.Refresh()
	}
}

// AcquireDiffState 按窗格标识获取可安全挂载的 *editor.DiffState：单窗格或同窗格重挂零克隆复用 src，多窗格并发自动隔离。
func AcquireDiffState(paneID string, src *editor.DiffState) *editor.DiffState {
	if src == nil {
		return nil
	}
	initY := src.ScrollY()
	return diffMounts.acquire(paneID, src, cloneDiffState, func(s, clone *editor.DiffState) {
		if y := clone.ScrollY(); y != initY {
			s.SetScrollY(y)
		}
	})
}

// SyncDiffClones 将 src 上的布局、主题与标注字段同步到所有并发挂载的副窗格副本并触发重绘。
func SyncDiffClones(src *editor.DiffState) {
	if src == nil {
		return
	}
	for _, dst := range diffMounts.clonesOf(src) {
		dst.Layout = src.Layout
		dst.Theme = src.Theme
		dst.Font = src.Font
		dst.LineHeight = src.LineHeight
		dst.Wrap = src.Wrap
		dst.Annotations = src.Annotations
		dst.OnLineSelection = src.OnLineSelection
		dst.OnGutterButton = src.OnGutterButton
		RefreshDiffState(dst)
	}
}
