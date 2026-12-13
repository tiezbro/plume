// environment_registry_lifecycle_test.go 验证环境注册表由界面宿主持有并独立于后台运行时。
package overlays

import (
	"testing"

	"github.com/egoist/mygo/ui"

	envreg "plume/internal/app/desktop/overlays/environment"
	"plume/internal/app/state"
)

func TestEnvironmentRegistryBelongsToHostWithoutRuntime(t *testing.T) {
	app := &state.App{CurrentID: "session-target"}
	main := newView(app, nil)
	popout := newView(app, nil)
	mainRegistry := main.ensureEnvRegistry()
	popoutRegistry := popout.ensureEnvRegistry()
	if mainRegistry != main.ensureEnvRegistry() || mainRegistry == popoutRegistry {
		t.Fatal("注册表应由各自界面宿主持有并稳定复用")
	}
	mainRegistry.Unregister(envreg.SectionJobs)
	if len(mainRegistry.Providers())+1 != len(popoutRegistry.Providers()) {
		t.Fatal("一个宿主替换注册项不得影响另一个窗口")
	}
	// 公开入口允许省略 Host，且空后台运行时仍可渲染内置开关。
	tt := ui.NewTester(func() {
		BuildEnvironmentToggle(app, nil)
	}, 600, 400)
	defer tt.Close()
	tt.Frame()
	if !app.MainWindow().EnvCard.ToggleBtn.Valid() {
		t.Fatal("空 Host 与空 Runtime 应仍构建环境卡片开关")
	}
	if len(tt.Untracked()) != 0 || len(tt.StaticEffects()) != 0 || len(tt.OwnedWrites()) != 0 {
		t.Fatalf("空运行时渲染响应式检查异常，untracked=%v static=%v writes=%v", tt.Untracked(), tt.StaticEffects(), tt.OwnedWrites())
	}
}
