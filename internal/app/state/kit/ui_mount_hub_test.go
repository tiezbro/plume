package kit

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/infra/locales"
)

func TestReadLocalesForUIReactiveSwitchAndFallback(t *testing.T) {
	// 1. nil 上下文安全退回 fallback。
	zh := locales.In("zh-Hans")
	en := locales.In("en")
	if got := ReadLocalesForUI(nil, en)().SettingsTitle(); got != en.SettingsTitle() {
		t.Fatalf("nil context 应退回 fallback，got=%q want=%q", got, en.SettingsTitle())
	}

	// 2. 活动窗口内响应中→英→中语言往返，且不触发根视图重建。
	rootBuilds := 0
	var tt *ui.Tester
	tt = ui.NewTester(func() {
		rootBuilds++
		c := ui.Current()
		readM := ReadLocalesForUI(c, zh)
		ui.Text(func() string {
			return readM().SettingsTitle()
		})
	}, 400, 200)
	defer tt.Close()
	defer tt.SetLocale("")

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if !tt.HasText(zh.SettingsTitle()) {
		t.Fatalf("初始中文词条未渲染：got=%v want=%q", tt.Texts(), zh.SettingsTitle())
	}

	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText(en.SettingsTitle()) {
		t.Fatalf("切换英文后词条未原位更新：got=%v want=%q", tt.Texts(), en.SettingsTitle())
	}

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if !tt.HasText(zh.SettingsTitle()) {
		t.Fatalf("切回中文后词条未原位恢复：got=%v want=%q", tt.Texts(), zh.SettingsTitle())
	}
	if rootBuilds != 1 {
		t.Fatalf("语言往返不应重建根视图：rootBuilds=%d", rootBuilds)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("不应存在未追踪信号读取：%v", got)
	}
}

func TestUIMountHubNilAndOutsideContextSafety(t *testing.T) {
	var nilHub *UIMountHub
	if sig := nilHub.Mount(); sig == nil || sig.Peek() != 0 {
		t.Fatalf("nil hub Mount 应返回独立零值信号")
	}
	if ctx := nilHub.Notify(); ctx != nil {
		t.Fatalf("nil hub Notify 应返回 nil，got=%v", ctx)
	}

	var hub UIMountHub
	if sig := hub.Mount(); sig == nil || sig.Peek() != 0 {
		t.Fatalf("窗口外 Mount 应返回独立零值信号而不 panic")
	}
	if ctx := hub.Notify(); ctx != nil {
		t.Fatalf("无挂载时 Notify 应返回 nil，got=%v", ctx)
	}
}

func TestUIMountHubMultiWindowNotifyAndCleanup(t *testing.T) {
	var hub UIMountHub
	showSub := ui.NewSignal(true)

	var revA, revB *ui.Signal[uint64]
	ttA := ui.NewTester(func() {
		ui.Show(showSub.Get, func() {
			revA = hub.Mount()
			ui.Textf("A:%d", revA)
		})
	}, 300, 120)
	defer ttA.Close()

	ttB := ui.NewTester(func() {
		revB = hub.Mount()
		ui.Textf("B:%d", revB)
	}, 300, 120)
	defer ttB.Close()

	ttA.Frame()
	ttB.Frame()
	if !ttA.HasText("A:0") || !ttB.HasText("B:0") {
		t.Fatalf("初始挂载信号应为 0：A=%v B=%v", ttA.Texts(), ttB.Texts())
	}

	// 双窗同时接收一次广播。
	if first := hub.Notify(); first == nil {
		t.Fatalf("有活跃挂载时 Notify 应返回首个有效上下文")
	}
	ttA.Frame()
	ttB.Frame()
	if !ttA.HasText("A:1") || !ttB.HasText("B:1") {
		t.Fatalf("双窗均应递增到 1：A=%v B=%v", ttA.Texts(), ttB.Texts())
	}

	// 卸载窗口 A 的子树后，Notify 仅唤醒窗口 B，已卸载信号不再递增。
	showSub.Set(false)
	ttA.Frame()
	if first := hub.Notify(); first == nil {
		t.Fatalf("窗口 B 仍挂载时 Notify 应返回非 nil 上下文")
	}
	ttA.Frame()
	ttB.Frame()
	if revA.Peek() != 1 {
		t.Fatalf("窗口 A 子树已卸载，修订号不应继续递增：got=%d want=1", revA.Peek())
	}
	if !ttB.HasText("B:2") {
		t.Fatalf("窗口 B 应继续递增到 2：got=%v", ttB.Texts())
	}

	// 并发多协程 Notify 下 -race 零数据竞争。
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				_ = hub.Notify()
			}
		}()
	}
	wg.Wait()
	ttB.Advance(16 * time.Millisecond)
	if revB.Peek() != 82 {
		t.Fatalf("80 次并发广播后窗口 B 修订号应为 82：got=%d", revB.Peek())
	}
	if revA.Peek() != 1 {
		t.Fatalf("并发广播后已卸载的窗口 A 信号仍应保持 1：got=%d", revA.Peek())
	}
}

func TestEditorAndDiffViewPreserveRootAcrossLocaleSwitch(t *testing.T) {
	ed := &editor.State{Buffer: editor.NewBuffer("package demo\nfunc Hi() {}\n"), ReadOnly: true}
	ds := &editor.DiffState{
		Old: editor.NewBuffer("old\n"), New: editor.NewBuffer("new\n"),
		Layout: editor.DiffUnified, FitContent: true,
	}
	rootBuilds := 0
	tt := ui.NewTester(func() {
		rootBuilds++
		ui.Text(locales.SettingsTitle)
		EditorView(ed).Key("kit-ed-locale")
		DiffView(ds).Key("kit-diff-locale")
	}, 480, 320)
	defer tt.Close()
	defer tt.SetLocale("")

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if rootBuilds != 1 || !tt.HasText(locales.In("zh-Hans").SettingsTitle()) {
		t.Fatalf("初始中文挂载异常：rootBuilds=%d texts=%q", rootBuilds, tt.Texts())
	}
	tt.SetLocale("en")
	tt.Frame()
	if rootBuilds != 1 || !tt.HasText(locales.In("en").SettingsTitle()) || !tt.HasText("New text") {
		t.Fatalf("挂载 EditorView/DiffView 后切英文不得触发根重建且 DiffView 应更新语言：rootBuilds=%d texts=%q", rootBuilds, tt.Texts())
	}
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if rootBuilds != 1 || !tt.HasText(locales.In("zh-Hans").SettingsTitle()) || !tt.HasText("新文本") {
		t.Fatalf("挂载 EditorView/DiffView 后切回中文不得触发根重建且 DiffView 应切回中文：rootBuilds=%d texts=%q", rootBuilds, tt.Texts())
	}
	if len(tt.Untracked()) > 0 || len(tt.OwnedWrites()) > 0 || len(tt.StaticEffects()) > 0 {
		t.Fatalf("EditorView/DiffView 语言往返不应产生响应式诊断异常：untracked=%v ownedWrites=%v staticEffects=%v",
			tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func TestEditorMenuAndCollapsedDiffFollowLocale(t *testing.T) {
	for _, layout := range []editor.DiffLayout{editor.DiffUnified, editor.DiffSplit} {
		common := strings.Repeat("line\n", 20)
		diff := &editor.DiffState{
			Old: editor.NewBuffer(common + "old\n"), New: editor.NewBuffer(common + "new\n"),
			Layout: layout, FitContent: true, LineSelection: true,
		}
		ed := &editor.State{Buffer: editor.NewBuffer("package sample\n"), ReadOnly: true}
		var ref ui.Element
		builds := 0
		tt := ui.NewTester(func() {
			builds++
			EditorViewWithRef(ed, &ref).Style(s.Width(s.Fill), s.Height(120))
			DiffView(diff).Style(s.Width(s.Fill))
		}, 900, 640)
		defer tt.Close()
		tt.SetSystemMenus(true)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		ref.Focus()
		ed.Select(0, 7)
		tt.SetLocale("en")
		tt.Frame()
		if builds != 1 || !tt.HasText("New text") || !strings.Contains(strings.Join(tt.Texts(), " "), "unmodified lines") {
			t.Fatalf("长差异视图切换语言后根挂载=%d，文案=%v", builds, tt.Texts())
		}
		if !ref.Valid() || !ref.Focused() || ed.SelectedText() != "package" {
			t.Fatalf("编辑器状态丢失，焦点=%t，选区=%q", ed.Focused(), ed.SelectedText())
		}
		if err := tt.RightClick("Code editor"); err != nil || !slices.Contains(tt.Menu(), "Copy") {
			t.Fatalf("切换后英文菜单异常：%v %v", tt.Menu(), err)
		}
		tt.SetLocale("zh-Hans")
		tt.Frame()
		if err := tt.RightClick("代码编辑器"); err != nil || !slices.Contains(tt.Menu(), "复制") || builds != 1 {
			t.Fatalf("中文菜单未恢复或整窗重建：%v %v，根挂载=%d", tt.Menu(), err, builds)
		}
	}
}

func TestDiffViewRemountsCleanlyAcrossLayoutSwitch(t *testing.T) {
	var oldB, newB strings.Builder
	for i := 1; i <= 12; i++ {
		oldB.WriteString("  same_key: same_val\n")
		newB.WriteString("  same_key: same_val\n")
	}
	oldB.WriteString("  - name: long-deleted-entry-192.0.2.100-extra-suffix\n")
	oldB.WriteString("    uuid: 00000000-1111-2222-3333-444444444444\n")
	oldB.WriteString("    extra: deleted_line_tail\n")
	for i := 1; i <= 4; i++ {
		oldB.WriteString("  - IP-CIDR,198.51.100.10/32,DIRECT,no-resolve\n")
		newB.WriteString("  - IP-CIDR,198.51.100.10/32,DIRECT,no-resolve\n")
	}
	th := &editor.Theme{
		Background: s.RGB(30, 30, 30),
		Text:       s.RGB(212, 212, 212),
		LineNumber: s.RGB(112, 112, 112),
		Added:      s.RGB(63, 185, 80),
		Deleted:    s.RGB(248, 81, 73),
		Modified:   s.RGB(88, 166, 255),
	}
	makeDS := func(layout editor.DiffLayout) *editor.DiffState {
		return &editor.DiffState{
			Old:          editor.NewBuffer(oldB.String()),
			New:          editor.NewBuffer(newB.String()),
			Layout:       layout,
			Wrap:         true,
			ContextLines: 3,
			FitContent:   true,
			Theme:        th,
			Font:         editor.Font{Family: "monospace", Size: 12},
			LineHeight:   1.5,
		}
	}

	// 基线：直接以 DiffUnified 挂载在 480px 下的真渲染像素。
	refDS := makeDS(editor.DiffUnified)
	refTT := ui.NewTester(func() {
		DiffView(refDS).Style(s.Width(s.Fill))
	}, 480, 640)
	defer refTT.Close()
	refTT.SetLocale("en")
	refTT.SetDark(true)
	refTT.Frame()
	refTT.Frame()
	wantUnifiedPix := append([]byte(nil), refTT.Image().Pix...)

	// 待测：先以 DiffSplit 挂载（含主窗格 + 并发副窗格克隆），再经 RefreshDiffState + SyncDiffClones 切 DiffUnified 与切回 DiffSplit。
	srcDS := makeDS(editor.DiffSplit)
	var cloneDS *editor.DiffState
	tt := ui.NewTester(func() {
		primary := AcquireDiffState("kit-layout-primary", srcDS)
		DiffView(primary).Key("kit-layout-primary").Style(s.Width(s.Fill))
	}, 480, 640)
	defer tt.Close()
	tt.SetLocale("en")
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()

	ttClone := ui.NewTester(func() {
		cloneDS = AcquireDiffState("kit-layout-clone", srcDS)
		DiffView(cloneDS).Key("kit-layout-clone").Style(s.Width(s.Fill))
	}, 480, 640)
	defer ttClone.Close()
	ttClone.SetLocale("en")
	ttClone.SetDark(true)
	ttClone.Frame()
	ttClone.Frame()

	if !tt.HasText("Old text") || !tt.HasText("New text") {
		t.Fatalf("初始 DiffSplit 应同时挂载旧/新双侧编辑器，texts=%q", tt.Texts())
	}
	if cloneDS == nil || cloneDS == srcDS || !ttClone.HasText("Old text") {
		t.Fatalf("并发副窗格应隔离克隆并以 DiffSplit 挂载，clone=%p src=%p texts=%q", cloneDS, srcDS, ttClone.Texts())
	}

	// 1. DiffSplit -> DiffUnified：必须卸载旧侧编辑器与中缝，像素与直接挂载 Unified 逐字节一致。
	srcDS.Layout = editor.DiffUnified
	RefreshDiffState(srcDS)
	SyncDiffClones(srcDS)
	tt.Frame()
	tt.Frame()
	ttClone.Frame()
	ttClone.Frame()

	if tt.HasText("Old text") || !tt.HasText("New text") {
		t.Fatalf("切回 DiffUnified 后不应残留旧侧编辑器，texts=%q", tt.Texts())
	}
	if !bytes.Equal(tt.Image().Pix, wantUnifiedPix) {
		t.Fatal("DiffSplit 切回 DiffUnified 后像素与直接挂载 DiffUnified 不一致（疑似残留旧侧编辑器或中缝重叠）")
	}
	if ttClone.HasText("Old text") || !bytes.Equal(ttClone.Image().Pix, wantUnifiedPix) {
		t.Fatalf("SyncDiffClones 同步切回 DiffUnified 后副窗格像素/结构异常，texts=%q", ttClone.Texts())
	}

	// 2. DiffUnified -> DiffSplit：必须重新挂载旧侧编辑器（不得出现左半边空白）。
	srcDS.Layout = editor.DiffSplit
	RefreshDiffState(srcDS)
	SyncDiffClones(srcDS)
	tt.Frame()
	tt.Frame()
	ttClone.Frame()
	ttClone.Frame()

	if !tt.HasText("Old text") || !tt.HasText("New text") {
		t.Fatalf("切回 DiffSplit 后应重新挂载旧侧编辑器，texts=%q", tt.Texts())
	}
	if !ttClone.HasText("Old text") || !ttClone.HasText("New text") {
		t.Fatalf("副窗格切回 DiffSplit 后应重新挂载旧侧编辑器，texts=%q", ttClone.Texts())
	}
	for name, cur := range map[string]*ui.Tester{"primary": tt, "clone": ttClone} {
		if len(cur.Untracked()) > 0 || len(cur.OwnedWrites()) > 0 || len(cur.StaticEffects()) > 0 {
			t.Fatalf("%s 布局切换存在响应式诊断异常：untracked=%v ownedWrites=%v staticEffects=%v",
				name, cur.Untracked(), cur.OwnedWrites(), cur.StaticEffects())
		}
	}
}
