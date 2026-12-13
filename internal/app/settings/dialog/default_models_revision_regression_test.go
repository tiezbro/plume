// default_models_revision_regression_test.go 回归默认模型页在同批多域更新后仍同步最终模型。
package dialog

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestDefaultModelsHostSyncKeepsBatchedDomainVersions(t *testing.T) {
	app := &state.App{
		Prefs: state.DefaultPreferences(),
		Models: []state.ComposerModel{
			{Id: "test/first", Name: "First model"},
			{Id: "test/second", Name: "Second model"},
			{Id: "test/final", Name: "Final model"},
		},
	}
	app.Prefs.Model = "test/first"
	app.Prefs.ReduceMotion = "on"
	v := newView(app, &Host{})
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(theme.Compute(false, theme.AccentBlue, 0.5), func() {
			v.buildDefaultModelsSettingsPage(locales.In("zh-Hans"))
		})
	}, 800, 800)
	t.Cleanup(tester.Close)
	tester.Frame()
	if !tester.HasText("First model") {
		t.Fatal("首帧应展示原默认模型")
	}
	c.Post(func() {
		app.Prefs.Model = "test/second"
		app.SyncSettingsSignals()
		app.Prefs.Model = "test/final"
		app.SyncSettingsSignals()
		app.Signals.Notify(kit.DomainComposer)
	})
	tester.Frame()
	if !tester.HasText("Final model") || tester.HasText("First model") {
		t.Fatalf("两次模型更新与一次输入域通知合批后应展示最终模型，texts=%v", tester.Texts())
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
