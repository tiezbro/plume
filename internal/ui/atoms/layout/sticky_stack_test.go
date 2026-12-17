package layout

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestComputeTwoLevelStickyAllTransitions(t *testing.T) {
	const topY = float32(150)

	t.Run("at-top-only-bottom-fade", func(t *testing.T) {
		got := ComputeTwoLevelSticky(topY, 0, 400, nil, nil)
		if got.L1ID != "" || got.L2ID != "" || got.TopClear != 0 || got.TopFade != 0 || got.BotFade != stickyBottomFade {
			t.Fatalf("unexpected top layout: %+v", got)
		}
		short := ComputeTwoLevelSticky(topY, 0, 0, nil, nil)
		if short.BotFade != 0 {
			t.Fatalf("short list should not have bottom fade: %+v", short)
		}
	})

	t.Run("two-projects-L1-stays-still-while-L2-pushes-out", func(t *testing.T) {
		l1 := []StickyBand{
			{ID: "projects", Open: true, HeadY: topY - 80, HeadH: 28, WrapBottom: topY + 260, Height: 28},
		}
		// 项目 A 正在被项目 B 向上推走（WrapBottom = topY + 48 => L2PushY = -12），项目 B 在其下。
		l2 := []StickyBand{
			{ID: "projA", ParentID: "projects", Open: true, HeadY: topY - 52, HeadH: 32, WrapBottom: topY + 48, Height: 32, HasNextL2: true},
			{ID: "projB", ParentID: "projects", Open: true, HeadY: topY + 56, HeadH: 32, WrapBottom: topY + 252, Height: 32, HasNextL2: false},
		}
		got := ComputeTwoLevelSticky(topY, 120, 500, l1, l2)
		if got.L1ID != "projects" || got.L2ID != "projA" {
			t.Fatalf("expected projects+projA, got %+v", got)
		}
		if got.GroupPushY != 0 {
			t.Fatalf("L1 must stay still during intra-project push, got GroupPushY=%.1f", got.GroupPushY)
		}
		if got.L2PushY != -12 {
			t.Fatalf("L2PushY = %.1f, want -12", got.L2PushY)
		}
		if got.L2TopFade <= 0 || got.OuterTopFade != 0 {
			t.Fatalf("expected L2 top fade only, got L2TopFade=%.1f OuterTopFade=%.1f", got.L2TopFade, got.OuterTopFade)
		}
		// 可见总高 28 + 20 = 48px，底层挖空必须 >= 48px 防末条会话叠字。
		if got.TopClear < 48 {
			t.Fatalf("TopClear = %.1f < visible height 48", got.TopClear)
		}
	})

	t.Run("last-project-pushes-together-with-L1-no-margin-flashback", func(t *testing.T) {
		for _, push := range []float32{-4, -12, -24, -40, -56} {
			wrapBot := topY + 60 + push
			l1 := []StickyBand{
				// sec-wrap-projects 底部含 8px margin
				{ID: "projects", Open: true, HeadY: topY - 120, HeadH: 28, WrapBottom: wrapBot + 8, Height: 28},
				{ID: "recent", Open: true, HeadY: wrapBot + 24, HeadH: 28, WrapBottom: wrapBot + 400, Height: 28},
			}
			l2 := []StickyBand{
				{ID: "projLast", ParentID: "projects", Open: true, HeadY: topY - 80, HeadH: 32, WrapBottom: wrapBot, Height: 32, HasNextL2: false},
			}
			got := ComputeTwoLevelSticky(topY, 200, 600, l1, l2)
			if got.L1ID != "projects" || got.L2ID != "projLast" {
				t.Fatalf("push=%.0f: expected projects+projLast, got %+v", push, got)
			}
			if got.GroupPushY != push || got.L2PushY != 0 {
				t.Fatalf("push=%.0f: expected unified GroupPushY=%.0f L2PushY=0, got %+v", push, push, got)
			}
			if got.OuterTopFade <= 0 {
				t.Fatalf("push=%.0f: expected OuterTopFade > 0 to eliminate hard clip edge", push)
			}
			if visH := 60 + push; got.TopClear < visH {
				t.Fatalf("push=%.0f: TopClear=%.1f < visible %.1f (would leak text!)", push, got.TopClear, visH)
			}
		}

		// 末项目刚好完全推出 topY（wrapBot == topY），即使 L1 还有 8px margin，也必须同步清空不闪回 L1！
		l1Done := []StickyBand{
			{ID: "projects", Open: true, HeadY: topY - 180, HeadH: 28, WrapBottom: topY + 8, Height: 28},
			{ID: "recent", Open: true, HeadY: topY + 24, HeadH: 28, WrapBottom: topY + 400, Height: 28},
		}
		l2Done := []StickyBand{
			{ID: "projLast", ParentID: "projects", Open: true, HeadY: topY - 140, HeadH: 32, WrapBottom: topY, Height: 32, HasNextL2: false},
		}
		done := ComputeTwoLevelSticky(topY, 260, 600, l1Done, l2Done)
		if done.L1ID != "" || done.L2ID != "" {
			t.Fatalf("L1 must not flash back on trailing 8px margin after last project exits: %+v", done)
		}
	})

	t.Run("collapsed-L2-or-L1-immediately-exits-sticky", func(t *testing.T) {
		l1Open := []StickyBand{{ID: "projects", Open: true, HeadY: topY - 40, HeadH: 28, WrapBottom: topY + 200, Height: 28}}
		l2Collapsed := []StickyBand{{ID: "projA", ParentID: "projects", Open: false, HeadY: topY - 10, HeadH: 32, WrapBottom: topY + 120, Height: 32}}
		got := ComputeTwoLevelSticky(topY, 80, 300, l1Open, l2Collapsed)
		if got.L1ID != "projects" || got.L2ID != "" || got.TopClear != 28 {
			t.Fatalf("collapsed project must yield L2 while L1 stays 28px: %+v", got)
		}

		l1Closed := []StickyBand{{ID: "projects", Open: false, HeadY: topY - 40, HeadH: 28, WrapBottom: topY + 200, Height: 28}}
		gotClosed := ComputeTwoLevelSticky(topY, 80, 300, l1Closed, l2Collapsed)
		if gotClosed.L1ID != "" || gotClosed.L2ID != "" || gotClosed.TopClear != 0 {
			t.Fatalf("collapsed L1 must exit sticky immediately: %+v", gotClosed)
		}
	})

	t.Run("near-top-and-near-bottom-fades-ramp-smoothly", func(t *testing.T) {
		l1 := []StickyBand{{ID: "projects", Open: true, HeadY: topY - 3, HeadH: 28, WrapBottom: topY + 300, Height: 28}}
		nearTop := ComputeTwoLevelSticky(topY, 3, 400, l1, nil)
		if nearTop.TopClear != 28 || nearTop.TopFade != 3 {
			t.Fatalf("scrollY=3 should ramp TopFade to 3 while keeping TopClear=28, got %+v", nearTop)
		}
		nearBot := ComputeTwoLevelSticky(topY, 395, 400, l1, nil)
		if nearBot.BotFade != 5 {
			t.Fatalf("maxY-scrollY=5 should ramp BotFade to 5, got %+v", nearBot)
		}
	})
}

func TestTwoLevelStickyControllerSyncPreservesPairBeforeLayout(t *testing.T) {
	scroll := ui.NewScrollState()
	var sticky *TwoLevelStickyController
	tester := ui.NewTester(func() {
		sticky = NewTwoLevelStickyController(scroll, nil)
		sc := ui.Box().Key("sc").Style(s.Width(240), s.Height(300))
		sticky.AttachScroll(sc)
	}, 260, 320)
	tester.Frame()

	wantPair := StickyPair{L1ID: "projects", L2ID: "p1", L1H: 28, L2H: 32}
	sticky.Pair.Set(wantPair)
	sticky.TopClear.Set(60)

	// 模拟树刚重建并登记尚未经历首次布局（Bounds.H == 0）的新分组头，当帧 Sync 不应清空已吸顶状态。
	sticky.ResetEntries()
	sticky.RegisterL1("projects", ui.Element{}, ui.Element{}, 28, func() bool { return true })
	sticky.Sync()
	if got := sticky.Pair.Peek(); got != wantPair {
		t.Fatalf("未布局新节点当帧 Sync 清空了吸顶状态：got=%+v want=%+v", got, wantPair)
	}
	if got := sticky.TopClear.Peek(); got != 60 {
		t.Fatalf("未布局新节点当帧 Sync 清空了 TopClear：got=%.1f want=60", got)
	}

	// 真清空全部条目（空列表态）时应立即清零吸顶状态。
	sticky.ResetEntries()
	sticky.Sync()
	if got := sticky.Pair.Peek(); got != (StickyPair{}) || sticky.TopClear.Peek() != 0 {
		t.Fatalf("清空所有分组条目后应清零吸顶状态：pair=%+v topClear=%.1f", got, sticky.TopClear.Peek())
	}
}

func TestTwoLevelStickyControllerRegisterAndUnregisterL1(t *testing.T) {
	scroll := ui.NewScrollState()
	var sticky *TwoLevelStickyController
	var head1, wrap1, head2, wrap2 ui.Element
	tester := ui.NewTester(func() {
		sticky = NewTwoLevelStickyController(scroll, nil)
		head1 = ui.Box().Key("h1").Style(s.Width(100), s.Height(38))
		wrap1 = ui.Box().Key("w1").Style(s.Width(100), s.Height(120))
		head2 = ui.Box().Key("h2").Style(s.Width(100), s.Height(38))
		wrap2 = ui.Box().Key("w2").Style(s.Width(100), s.Height(160))
	}, 200, 300)
	tester.Frame()

	sticky.RegisterL1("g1", head1, wrap1, 38, func() bool { return true })
	sticky.RegisterL1("g1", head2, wrap2, 38, func() bool { return true })
	if len(sticky.l1Entries) != 1 || sticky.l1Entries[0].wrapEl != wrap2 {
		t.Fatalf("同 ID 重复登记应原地更新句柄，实际=%d wrapMatch=%v", len(sticky.l1Entries), len(sticky.l1Entries) == 1 && sticky.l1Entries[0].wrapEl == wrap2)
	}

	// 旧句柄清理不应误删已更新的新句柄。
	sticky.UnregisterL1("g1", wrap1)
	if len(sticky.l1Entries) != 1 {
		t.Fatalf("不匹配句柄注销不应移除新项，实际=%d", len(sticky.l1Entries))
	}

	sticky.UnregisterL1("g1", wrap2)
	if len(sticky.l1Entries) != 0 {
		t.Fatalf("匹配句柄注销后应清空登记项，实际=%d", len(sticky.l1Entries))
	}
}
