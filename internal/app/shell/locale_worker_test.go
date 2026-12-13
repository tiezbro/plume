//go:build plume_mygo

package shell

import (
	"sync"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

// 强制工作协程恰好在挂载体执行期间读取词条，验证语言变更只更新订阅文案。
func TestBackgroundLocaleReadDoesNotRemountWindow(t *testing.T) {
	h := newHarness(t)
	h.replaceTester(func() *ui.Tester {
		return ui.NewTester(func() {
			h.viewRuns++
			done := make(chan struct{})
			go func() {
				_ = locales.ScriptsViewTerminal()
				close(done)
			}()
			<-done
			h.app.view()
			ui.Text(locales.SettingsTitle)
		}, 1240, 760)
	})
	before := h.viewRuns
	for _, lang := range []string{"zh-Hans", "en", "zh-Hans", "en", "zh-Hans"} {
		h.tester.SetLocale(lang)
		h.settle()
		if h.viewRuns != before || !h.tester.HasText(locales.In(lang).SettingsTitle()) {
			t.Fatalf("切到 %s 时后台翻译干扰了语言绑定，根视图构建 %d → %d", lang, before, h.viewRuns)
		}
	}
}

// TestConcurrentBackgroundTasksDuringLocaleSwitchNeverRemountsWindow 回归云舟 #20：
// 模拟流式回复、后台刷新与错误格式化多协程持续读取本地化词条的同时，主线程在浮层展开状态下反复切换语言，
// 断言零数据竞态、零整窗重载且浮层状态与本地化文案稳定保持。
func TestConcurrentBackgroundTasksDuringLocaleSwitchNeverRemountsWindow(t *testing.T) {
	h := newT4Harness(t)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					switch idx % 4 {
					case 0:
						_ = locales.ScriptsViewTerminal()
					case 1:
						_ = locales.SettingsTitle()
					case 2:
						_ = locales.CommonCancel()
					default:
						_ = mygo.App.Locale()
					}
				}
			}
		}(i)
	}
	defer func() {
		close(stop)
		wg.Wait()
	}()

	before := h.viewRuns
	for _, lang := range []string{"en", "zh-Hans", "en", "zh-Hans", "en", "zh-Hans"} {
		h.tester.SetLocale(lang)
		h.settle()
		if h.viewRuns != before || !h.app.Settings.SettingsOpen {
			t.Fatalf("后台并发读取词条期间切到 %s 触发整窗重载或状态重置：viewRuns %d->%d settingsOpen=%v",
				lang, before, h.viewRuns, h.app.Settings.SettingsOpen)
		}
		if !h.tester.HasText(locales.In(lang).SettingsTitle()) {
			t.Fatalf("后台并发读取词条期间切到 %s 后文案未原地更新", lang)
		}
	}
}
