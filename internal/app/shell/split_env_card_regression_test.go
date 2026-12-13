// split_env_card_regression_test.go 回归验证双分屏下环境卡片仅由当前焦点分屏独占，杜绝两屏同帧 ResetForSession 闪灭与滚位重置。
package shell

import (
	"context"
	"fmt"
	"testing"

	envview "plume/internal/app/state/environment"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestSplitPaneEnvCardDoesNotFlashCloseOrResetScroll(t *testing.T) {
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")
	ctx := context.Background()
	cwd := t.TempDir()

	s1, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "分屏左", TitleEdited: true, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "分屏右", TitleEdited: true, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	_ = h.store.Append(ctx, s1.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "左屏消息"}}})
	_ = h.store.Append(ctx, s2.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "右屏消息"}}})
	h.app.Sessions = []session.Summary{s2, s1}

	h.app.sessions.OpenSession(s1.ID)
	waitSessionLoaded(t, h, s1.ID)
	openSplitViaSidebarMenu(t, h, m, s2.ID)
	waitSessionLoaded(t, h, s2.ID)
	h.settle()

	if !h.app.Composer.Panes.IsSplit() {
		t.Fatalf("expected split mode active")
	}
	activeSID := h.app.ActivePane().SessionID
	if sv := h.app.Views[activeSID]; sv != nil && len(sv.Messages) > 0 {
		refs := make([]llm.FileAttachment, 0, 16)
		for i := range 16 {
			refs = append(refs, llm.FileAttachment{Name: fmt.Sprintf("ref_%02d.go", i), Path: fmt.Sprintf("%s/ref_%02d.go", cwd, i)})
		}
		sv.Messages[0].FileRefs = refs
	}
	prefs := h.app.Prefs.EnvironmentCardPrefs()
	if prefs.IsCollapsed(envview.SectionReferences) {
		next := prefs.ToggleCollapsed(envview.SectionReferences)
		h.app.Prefs.EnvironmentCard = &next
	}
	h.tester.Resize(1280, 320)

	// 窄分屏下打开环境卡悬浮态，连续渲染多帧后必须保持展开，不被非焦点分屏同帧 ResetForSession 闪灭。
	mainWin := h.app.MainWindow()
	mainWin.EnvCard.OverlayOpen = true
	h.app.Signals.Notify()
	h.settle()
	mainWin.EnvCard.EnsureBodyScroll().ScrollTo(0, 42)
	h.tester.Frame()
	for range 4 {
		h.tester.Frame()
	}
	if !mainWin.EnvCard.OverlayOpen {
		t.Fatalf("split-pane EnvCard OverlayOpen was wiped by sibling pane ResetForSession")
	}
	if mainWin.EnvCard.ActiveSessionID != activeSID {
		t.Fatalf("expected EnvCard owned by active pane %q, got %q", activeSID, mainWin.EnvCard.ActiveSessionID)
	}
	if mainWin.EnvCard.EnsureBodyScroll().Y() != 42 {
		t.Fatalf("expected EnvCard BodyScroll.Y preserved (42), got %v (maxY=%v)", mainWin.EnvCard.EnsureBodyScroll().Y(), mainWin.EnvCard.EnsureBodyScroll().MaxY())
	}
}
