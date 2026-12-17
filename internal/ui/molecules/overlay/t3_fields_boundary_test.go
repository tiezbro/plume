// t3_fields_boundary_test.go 覆盖 overlay 包单入口结构体（CommandMenuItem、CommandMenuSpec、ModalDialogSpec、ConfirmDialogSpec、MenuItemSpec、MenuItemShellSpec、PopoverSpec）的静态、热更新、nil、空串、false、首行 0 与无选中、动态 AnchorRect 及 BlockClose/BlockEscape 边界。
package overlay

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func assertOverlayClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects: %v", got)
	}
}

func TestT3CommandMenuAndItemsBoundaries(t *testing.T) {
	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)
	openSig := ui.NewSignal(true)
	lblSig := ui.NewSignal("命令补全")
	querySig := ui.NewSignal("")
	emptySig := ui.NewSignal("无匹配命令")
	activeSig := ui.NewSignal(0) // 首行 0 为有效选中
	iconColSig := ui.NewSignal(s.Hex("#339cff"))
	itemsSig := ui.NewSignalFunc([]CommandMenuItem{
		{Key: "plan", Name: "plan", Title: "/plan", Icon: icons.Check, IconColor: iconColSig.Get},
		{Key: "clear", Name: "clear", Title: "/clear", Icon: icons.Close},
	}, nil)

	var anchorDyn, anchorNil ui.Element
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(20, 20), s.Gap(24)).Children(func() {
				anchorDyn = ui.Box().Key("t3-cm-anchor-dyn").Style(s.Width(240), s.Height(28))
				anchorNil = ui.Box().Key("t3-cm-anchor-nil").Style(s.Width(240), s.Height(28))
			})
			// 1. 全动态 CommandMenuSpec（含 Active=0 首行选中 + IconColor 动态）
			CommandMenu(CommandMenuSpec{
				Key:       "t3-cm-dyn",
				Open:      openSig.Get,
				Anchor:    anchorDyn,
				Width:     240,
				Label:     lblSig.Get,
				Query:     querySig.Get,
				EmptyText: emptySig.Get,
				Items:     itemsSig.Get,
				Active:    activeSig.Get,
			})
			// 2. Active == nil 无选中边界 + EmptyText/Items nil 边界
			CommandMenu(CommandMenuSpec{
				Key:    "t3-cm-nil",
				Open:   func() bool { return true },
				Anchor: anchorNil,
				Width:  240,
				Items:  func() []CommandMenuItem { return []CommandMenuItem{{Key: "only", Name: "only", Title: "/only"}} },
			})
		})
	}, 640, 480)
	defer tt.Close()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	if !tt.HasText("plan") || !tt.HasText("clear") || !tt.HasText("only") {
		t.Fatalf("CommandMenu 初始候选项未渲染: %v", tt.Texts())
	}
	// 验证 Active=0 首行像素高亮 vs Active=nil 无选中（像素保持透明底色）
	img0 := tt.Image()
	planNode, okPlan := tt.AccessByRole(ui.RoleMenuItem, "/plan")
	clearNode, okClear := tt.AccessByRole(ui.RoleMenuItem, "/clear")
	onlyNode, okOnly := tt.AccessByRole(ui.RoleMenuItem, "/only")
	if !okPlan || !okClear || !okOnly {
		t.Fatalf("CommandMenu RoleMenuItem 未完整挂载: plan=%v clear=%v only=%v", okPlan, okClear, okOnly)
	}
	planPx := img0.RGBAAt(int(planNode.Bounds.X+planNode.Bounds.W-6), int(planNode.Bounds.Y+planNode.Bounds.H/2))
	clearPx := img0.RGBAAt(int(clearNode.Bounds.X+clearNode.Bounds.W-6), int(clearNode.Bounds.Y+clearNode.Bounds.H/2))
	onlyPx := img0.RGBAAt(int(onlyNode.Bounds.X+onlyNode.Bounds.W-6), int(onlyNode.Bounds.Y+onlyNode.Bounds.H/2))
	if planPx == clearPx {
		t.Fatalf("Active=0 时首行 /plan 应呈现高亮背景色且异于未选行 /clear: plan=%v clear=%v", planPx, clearPx)
	}
	if onlyPx != clearPx {
		t.Fatalf("Active=nil 时首行 /only 不应高亮（应与未选行同底色）: only=%v clear=%v", onlyPx, clearPx)
	}

	// 热更新：切到第 2 行、改色、改查询词、清空触发 EmptyText
	activeSig.Set(1)
	iconColSig.Set(s.Hex("#22c55e"))
	lblSig.Set("Commands")
	querySig.Set("cl")
	tt.Frame()
	img1 := tt.Image()
	planPx1 := img1.RGBAAt(int(planNode.Bounds.X+planNode.Bounds.W-6), int(planNode.Bounds.Y+planNode.Bounds.H/2))
	clearPx1 := img1.RGBAAt(int(clearNode.Bounds.X+clearNode.Bounds.W-6), int(clearNode.Bounds.Y+clearNode.Bounds.H/2))
	if clearPx1 == planPx1 {
		t.Fatalf("Active 热更新为 1 后第 2 行 /clear 应呈现高亮且异于 /plan: plan=%v clear=%v", planPx1, clearPx1)
	}

	itemsSig.Set(nil)
	emptySig.Set("No matching commands")
	tt.Frame()
	if !tt.HasText("No matching commands") {
		t.Fatalf("EmptyText 热更新后应显示空态文案: %v", tt.Texts())
	}
	assertOverlayClean(t, tt)
}

func TestT3ModalAndConfirmDialogBlockCloseEscapeBoundaries(t *testing.T) {
	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)
	modalOpen := ui.NewSignal(true)
	modalLabel := ui.NewSignal("设置弹窗")
	blockClose := ui.NewSignal(true)
	blockEsc := ui.NewSignal(true)
	confirmOpen := ui.NewSignal(false)
	confirmBlock := ui.NewSignal(true)
	cancelLbl := ui.NewSignal("返回")
	var modalCloses, confirmCancels int

	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
			ui.Show(modalOpen.Get, func() {
				ModalDialog(ModalDialogSpec{
					DialogKey:   "t3-modal",
					Label:       modalLabel.Get,
					Width:       260,
					BlockClose:  blockClose.Get,
					BlockEscape: blockEsc.Get,
					OnClose:     func() { modalCloses++; modalOpen.Set(false) },
					Body:        func() { ui.Text("弹窗正文") },
				})
			})
			ui.Show(confirmOpen.Get, func() {
				ConfirmDialog(ConfirmDialogSpec{
					DialogKey:    "t3-confirm",
					Title:        "删除确认",
					CancelKey:    "t3-confirm-cancel",
					ConfirmKey:   "t3-confirm-ok",
					ConfirmLabel: "删除",
					CancelLabel:  cancelLbl.Get,
					BlockClose:   confirmBlock.Get,
					OnCancel:     func() { confirmCancels++; confirmOpen.Set(false) },
					OnConfirm:    func() {},
				})
			})
		})
	}, 600, 400)
	defer tt.Close()
	tt.Frame()

	// 1. BlockClose=true 阻断暗幕点击与 Escape
	tt.ClickAt(ui.Point{X: 10, Y: 10})
	tt.Frame()
	if modalCloses != 0 {
		t.Fatalf("BlockClose=true 时点击暗幕不应关闭弹窗，closes=%d", modalCloses)
	}
	tt.KeyPress(0, ui.KeyEscape)
	tt.Frame()
	if modalCloses != 0 {
		t.Fatalf("BlockClose=true 时 Escape 不应关闭弹窗，closes=%d", modalCloses)
	}

	// 解除 BlockClose、保持 BlockEscape=true：Escape 仍被单独阻断
	blockClose.Set(false)
	tt.Frame()
	tt.KeyPress(0, ui.KeyEscape)
	tt.Frame()
	if modalCloses != 0 {
		t.Fatalf("BlockEscape=true 时 Escape 应继续被阻断，closes=%d", modalCloses)
	}

	// 再解除 BlockEscape 后 Escape 成功关闭
	modalLabel.Set("Settings Dialog")
	blockEsc.Set(false)
	tt.Frame()
	tt.KeyPress(0, ui.KeyEscape)
	tt.Frame()
	if modalCloses != 1 {
		t.Fatalf("BlockEscape=false 且 BlockClose=false 后 Escape 应关闭弹窗，closes=%d", modalCloses)
	}

	// 重新打开并验证 BlockClose=false 时暗幕点击关闭
	modalOpen.Set(true)
	tt.Frame()
	tt.ClickAt(ui.Point{X: 10, Y: 10})
	tt.Frame()
	if modalCloses != 2 {
		t.Fatalf("BlockClose=false 后点击暗幕应关闭弹窗，closes=%d", modalCloses)
	}

	// 2. ConfirmDialogSpec: BlockClose + CancelLabel 热更新与空串回退 "Cancel"
	confirmOpen.Set(true)
	tt.Frame()
	if !tt.HasText("返回") {
		t.Fatalf("ConfirmDialog 初始 CancelLabel 未渲染: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: 10, Y: 10})
	tt.Frame()
	if confirmCancels != 0 {
		t.Fatalf("ConfirmDialog BlockClose=true 时点击暗幕不应关闭，cancels=%d", confirmCancels)
	}
	cancelLbl.Set("")
	confirmBlock.Set(false)
	tt.Frame()
	if !tt.HasText("Cancel") {
		t.Fatalf("ConfirmDialog CancelLabel 返回空串应回退 Cancel: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: 10, Y: 10})
	tt.Frame()
	if confirmCancels != 1 {
		t.Fatalf("ConfirmDialog BlockClose=false 后点击暗幕应关闭，cancels=%d", confirmCancels)
	}
	assertOverlayClean(t, tt)
}

func TestT3PopoverAndMenuItemBoundaries(t *testing.T) {
	pal := theme.Compute(false, s.Hex("#339cff"), 0.5)
	popRect := ui.NewSignal(ui.Rect{X: 20, Y: 20, W: 80, H: 24})
	popLbl := ui.NewSignal("信息浮层")
	itemSel := ui.NewSignal(false)
	itemAct := ui.NewSignal(false)
	shellLbl := ui.NewSignal("自定义项")

	var popCard ui.Element
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Column().Style(s.Width(280), s.Gap(4)).Children(func() {
				// MenuItemSpec: Selected/Active 动态 + nil
				MenuItem(MenuItemSpec{
					Key:      "t3-mi-dyn",
					Title:    "菜单条目",
					Selected: itemSel.Get,
					Active:   itemAct.Get,
				})
				MenuItem(MenuItemSpec{Key: "t3-mi-nil", Title: "默认条目"})
				// MenuItemShellSpec: Label/Selected/Active 动态 + nil
				MenuItemShell(MenuItemShellSpec{
					Key:      "t3-shell-dyn",
					Label:    shellLbl.Get,
					Selected: itemSel.Get,
					Active:   itemAct.Get,
				}, func() { ui.Text("壳内容") })
				MenuItemShell(MenuItemShellSpec{Key: "t3-shell-nil"}, func() { ui.Text("空壳") })
			})

			// PopoverSpec: 动态 AnchorRect + Label
			Popover(PopoverSpec{
				Key:        "t3-pop-dyn",
				AnchorRect: popRect.Get,
				Label:      popLbl.Get,
				Placement:  PlacementBottom,
				NoExit:     true,
				Body: func(card ui.Element) {
					popCard = card
					ui.Text("浮层内容")
				},
			})
		})
	}, 640, 420)
	defer tt.Close()
	tt.Frame()

	if !popCard.Valid() {
		t.Fatal("Popover 卡片应成功挂载")
	}
	popX0 := popCard.Bounds().X

	// 动态更新 AnchorRect、Label、Selected/Active
	popRect.Set(ui.Rect{X: 120, Y: 20, W: 80, H: 24})
	popLbl.Set("Info Popover")
	itemSel.Set(true)
	itemAct.Set(true)
	shellLbl.Set("Custom Shell")
	tt.Frame()

	if popCard.Bounds().X <= popX0+50 {
		t.Fatalf("PopoverSpec AnchorRect 动态更新后卡片应跟随右移: before=%v after=%v", popX0, popCard.Bounds().X)
	}
	assertOverlayClean(t, tt)
}
