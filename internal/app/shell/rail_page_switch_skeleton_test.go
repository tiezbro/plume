package shell

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	domainssh "plume/internal/plugin/builtin/ops/ssh"
	domainpr "plume/internal/plugin/builtin/vcs/pullrequests"
)

func hasShellStatusRole(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func dumpRailSwitchShot(t *testing.T, h *harness, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_RAIL_SWITCH_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建切页验证截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("创建切页验证截图失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, h.tester.Image()); err != nil {
		t.Fatalf("编码切页验证截图失败: %v", err)
	}
}

func TestRailPageSwitchPullRequestsAndSSHNoSkeletonFlicker(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "zh-Hans")
	h := newSplitE2EHarness(t)
	_ = attachContractPluginsForCollabE2E(t, h)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = true
	h.app.Prefs.Theme = "dark"
	h.app.Prefs.ReduceMotion = "off"

	prPageID := "ext:" + domainpr.PluginID + ":" + domainpr.RailPageID
	sshPageID := "ext:" + domainssh.PluginID + ":" + domainssh.RailPageID
	h.app.Prefs.SetSidebarTopNav([]string{"home", prPageID, sshPageID})
	h.notifyAll()
	h.tester.SetDark(true)
	h.tester.Resize(1280, 760)
	h.tester.SetLocale("zh-Hans")
	h.settle()

	m := locales.In("zh-Hans")

	// 1. 首次切入「拉取请求」（未连接账号空态），等待本地 RPC 落定。
	if err := h.tester.Click(m.PrPageTitle()); err != nil {
		t.Fatalf("点击顶部导航「拉取请求」失败: %v", err)
	}
	h.applyUntil("首次切入拉取请求并呈现未连接账号空态", func() bool {
		h.tester.Frame()
		return h.app.MainWindow().ActivePluginRailPage == prPageID &&
			h.tester.HasText(m.PrEmptyNoAccountsTitle())
	})
	h.settle()
	dumpRailSwitchShot(t, h, "01_pr_steady")

	// 2. 从「拉取请求」切到「SSH」：本地快加载不得在任何过渡帧出现骨架屏或重影。
	if err := h.tester.Click("SSH"); err != nil {
		t.Fatalf("点击顶部导航「SSH」失败: %v", err)
	}
	for i := range 25 {
		h.tester.Advance(16 * time.Millisecond)
		if hasShellStatusRole(h.tester) {
			t.Fatalf("切入 SSH 第 %d 帧不应闪出骨架屏遮罩", i)
		}
		if i == 1 || i == 3 || i == 6 || i == 20 {
			dumpRailSwitchShot(t, h, fmt.Sprintf("02_to_ssh_f%02d", i))
		}
	}
	h.applyUntil("SSH 空态落定", func() bool {
		h.tester.Frame()
		return h.app.MainWindow().ActivePluginRailPage == sshPageID &&
			h.tester.HasText(m.SshHostsEmpty()) &&
			h.tester.HasText(m.SshTermEmpty())
	})
	h.settle()
	if hasShellStatusRole(h.tester) {
		t.Fatal("SSH 落定后不得残留骨架屏")
	}

	// 3. 离开 PR 超过 200ms（侧栏退场已卸载、prWorkspaces 已释放）后再切回「拉取请求」：
	// 必须命中宿主 ViewCache，首帧即呈现缓存空态，且过渡全程零骨架屏重播。
	if err := h.tester.Click(m.PrPageTitle()); err != nil {
		t.Fatalf("切回顶部导航「拉取请求」失败: %v", err)
	}
	h.tester.Frame()
	if hasShellStatusRole(h.tester) {
		t.Fatal("切回已访问过的拉取请求页首帧绝不得重播骨架屏")
	}
	if !h.tester.HasText(m.PrEmptyNoAccountsTitle()) {
		t.Fatalf("切回拉取请求页首帧应命中宿主 ViewCache 直接展示空态，texts=%v", h.tester.Texts())
	}
	dumpRailSwitchShot(t, h, "03_back_to_pr_f00")
	for i := 1; i <= 25; i++ {
		h.tester.Advance(16 * time.Millisecond)
		if hasShellStatusRole(h.tester) {
			t.Fatalf("切回拉取请求页第 %d 帧绝不得出现骨架屏重播", i)
		}
		if i == 2 || i == 5 || i == 18 {
			dumpRailSwitchShot(t, h, fmt.Sprintf("03_back_to_pr_f%02d", i))
		}
	}
	h.settle()
	if h.tester.Animating() {
		t.Fatal("切回拉取请求页收敛后应严格 0fps 停钟")
	}
}
