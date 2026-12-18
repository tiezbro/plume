// panel_plugin_slots_test.go 验证双分屏面板宽度预留与关闭面板后焦点归还至激活分屏或单屏输入框。
package frame

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
)

func TestPanelWidthForReservesDualSplitWidthWithoutAffectingSingleScreen(t *testing.T) {
	a := &state.App{
		Prefs: state.Preferences{PanelWidth: 500},
	}
	h := &Host{}
	NewController(a, h)

	avail1500 := float32(1500) - kit.RailWidth - kit.CardInset - 248

	// 1. 单屏模式：100% 保持既有计算公式。
	wSingle, minSingle, maxSingle := PanelWidthFor(a, h, 1500, 248)
	if wSingle != 500 || minSingle != kit.PanelMinWidth || maxSingle != avail1500-kit.ContentMinWidth {
		t.Fatalf("单屏公式不应变化：got=(%v, %v, %v)", wSingle, minSingle, maxSingle)
	}

	// 2. 双分屏激活：在 1240px（avail=936 >= 642+260）下为中央双屏预留 2*320+2 = 642px，右侧面板最小压到 260px，三栏仍可共存。
	a.EnsureSplitStage().OpenSplit("", "s2", 1240)
	avail1240 := float32(1240) - kit.RailWidth - kit.CardInset - 248
	wSplit, minSplit, maxSplit := PanelWidthFor(a, h, 1240, 248)
	wantMax := avail1240 - (splitPaneMinWidth*2 + 2)
	if wSplit != wantMax || minSplit != splitPanelMinWidth || maxSplit != wantMax {
		t.Fatalf("1240px 双分屏下应为两屏预留 642px 并允许面板压到 260px：got=(%v, %v, %v) wantMax=%v", wSplit, minSplit, maxSplit, wantMax)
	}
	if avail1240-wSplit < splitPaneMinWidth*2+1 {
		t.Fatalf("双分屏剩余舞台宽不足 641px：%v", avail1240-wSplit)
	}

	// 3. 更窄窗口（1112px, available=856 < 642+260）无法同时容纳双屏与 260px 面板，优雅退回常规单屏最小内容宽公式。
	avail1112 := float32(1112) - kit.CardInset - 248
	wNarrow, minNarrow, maxNarrow := PanelWidthFor(a, h, 1112, 248)
	if minNarrow != kit.PanelMinWidth || maxNarrow != avail1112-kit.ContentMinWidth || wNarrow != maxNarrow {
		t.Fatalf("过窄窗口回落常规公式不符：got=(%v, %v, %v) wantMax=%v", wNarrow, minNarrow, maxNarrow, avail1112-kit.ContentMinWidth)
	}
}

func TestClosePanelReturnsFocusToActiveSplitPaneOrLegacyInput(t *testing.T) {
	a := &state.App{}
	h := &Host{}
	ctrl := NewController(a, h)
	if _, ok := ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true}); !ok {
		t.Fatal("预期成功打开开始页标签")
	}

	a.EnsurePanes()
	sec, ok := a.Composer.Panes.OpenSecondary("s2")
	if !ok {
		t.Fatal("预期成功打开副分屏")
	}

	legacySig := ui.NewSignal("")
	secSig := ui.NewSignal("")
	panelSig := ui.NewSignal("")
	splitSig := ui.NewSignal(true)
	var panelInputHandle ui.Element

	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.TextInputBase(legacySig).Key("legacy-in").Ref(&a.Composer.InputHandle)
			ui.Show(splitSig, func() {
				ui.TextInputBase(secSig).Key("sec-in").Ref(&sec.Composer.InputHandle)
			})
			ui.Box().Key("panel-box").Ref(&ctrl.panelHandle).Children(func() {
				ui.TextInputBase(panelSig).Key("panel-in").Ref(&panelInputHandle)
			})
		})
	}, 640, 480)

	// 1. 双分屏激活且副屏为焦点时，从面板内关闭面板应将焦点归还副屏输入框而非全局 a.InputHandle。
	tester.Frame()
	panelInputHandle.Focus()
	tester.Frame()
	ctrl.closePanel()
	tester.Frame()
	if !isElementFocused(sec.Composer.InputHandle) || isElementFocused(a.Composer.InputHandle) {
		t.Fatalf("双分屏关闭面板应回焦当前激活窗格输入框：secFocused=%v legacyFocused=%v",
			isElementFocused(sec.Composer.InputHandle), isElementFocused(a.Composer.InputHandle))
	}

	// 2. 收起为单屏后，关闭最后一个面板标签应回焦单屏全局 a.InputHandle。
	a.Composer.Panes.ClosePane(sec.ID)
	splitSig.Set(false)
	ref2, ok := ctrl.Open(OpenRequest{Kind: state.PanelStart, OpenPanel: true})
	if !ok {
		t.Fatal("预期重新打开开始页标签")
	}
	tester.Frame()
	panelInputHandle.Focus()
	tester.Frame()
	ForceClosePanelTab(a, h, ref2.ID)
	tester.Frame()
	if !isElementFocused(a.Composer.InputHandle) {
		t.Fatal("单屏关闭最后一个面板标签应回焦 a.InputHandle")
	}
	assertNoReactiveIssues(t, tester)
}
