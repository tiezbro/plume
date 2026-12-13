// retry_caption_reactive_regression_test.go 验证真实标题按钮内容随重试请求关闭恢复压暗状态。
package bridge

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

func TestRetryCaptionRecoversAfterConfirmationCloses(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	v := newView(a, &Host{})
	var c *ui.Context
	dimmed := false
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			v.buildWindowsCaptionButtonsContentLive(32, "retry-test", func() bool {
				a.Signals.Watch(kit.DomainOverlays)
				dimmed = v.hasModalBackdropOpen()
				return dimmed
			}, nil, nil, nil)
		})
	}, 240, 60)
	t.Cleanup(tester.Close)
	c.Post(func() { a.RequestRetryConfirmation("primary", "session") })
	tester.Frame()
	if !dimmed {
		t.Fatal("重试确认打开时标题按钮应压暗")
	}
	c.Post(func() { a.CloseRetryConfirmation(a.MainWindow()) })
	tester.Frame()
	if dimmed {
		t.Fatal("重试关闭后标题按钮的生产响应式绑定应恢复正常亮度")
	}
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("存在未跟踪信号读取：%v", got)
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("存在构建期信号写入：%v", got)
	}
	if got := tester.StaticEffects(); len(got) != 0 {
		t.Fatalf("存在无依赖响应式副作用：%v", got)
	}
}
