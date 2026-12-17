// embedded_approval_stability_regression_test.go 回归验证嵌入式子会话（如 SSH AI 运维助手，!FloatingApprovalHost）
// 在较矮窗口下展示多行命令审批卡与多选项问答卡时，绝不会因 ComposerDockH 自反馈陷入高频高度震荡跳动。
package shell

import (
	"context"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func dumpApprovalStabilityShot(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_APPROVAL_STABILITY_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建审批稳态截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("创建审批稳态截图失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatalf("编码审批稳态截图失败: %v", err)
	}
}

func TestEmbeddedChildPaneApprovalAndAskCardNoLayoutPingPong(t *testing.T) {
	const longMultilineCmd = "echo '=== 1. OS & Kernel ==='\n" +
		"uname -a\n" +
		"cat /etc/os-release 2>/dev/null | head -n 5\n" +
		"echo '=== 2. CPU & Load ==='\n" +
		"nproc\n" +
		"uptime\n" +
		"echo '=== 3. Memory ==='\n" +
		"free -h\n" +
		"echo '=== 4. Disk Usage ==='\n" +
		"df -hT | grep -v tmpfs\n" +
		"echo '=== 5. Listening Ports ==='\n" +
		"ss -tulnp | head -n 20\n"

	heights := []float32{656, 700, 760}
	for _, winH := range heights {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		sess, err := h.app.RT.Data.Store.Create(context.Background())
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		h.app.Sessions = append(h.app.Sessions, sess)
		h.app.Views[sess.ID] = &state.SessionView{
			Id: sess.ID,
			Messages: []*state.ChatMessage{
				{Id: 1, Seq: 0, Mine: true, Text: "帮我全面巡检这台服务器的系统、CPU、内存和磁盘占用", Done: true},
				{Id: 2, Seq: 1, Mine: false, Text: "好的，我现在先检查系统版本、负载、内存与磁盘信息，请确认执行巡检命令。", Done: true},
			},
		}

		// 精确复刻 SSH「AI 运维助手」嵌入方式：传 HeaderSlot + EmptySlot + AboveComposerSlot，
		// 命中 ChildPane.buildCustomChildPaneBody（FloatingApprovalHost == false）。
		cpHost := chattranscript.NewChildPane(&h.app.chat.transcript)
		p := theme.Compute(false, theme.AccentBlue, 0.5)
		p.Reduced = true

		tester := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(p))
			ui.Current().Root().Style(s.Background(p.Shell))
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				// 左侧模拟 SSH 终端主区（占满剩余宽）。
				ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Background(p.Card))
				// 右侧 360px 窄侧栏模拟「AI 运维助手」嵌入面板。
				ui.Column().Style(s.Width(360), s.NoShrink(true), s.Height(s.Fill)).Children(func() {
					cpHost.Build(&h.app.App, chattranscript.ChildPaneOptions{
						PaneID:         "ssh-assistant-pane",
						SessionID:      sess.ID,
						ClaimApprovals: true,
						HeaderSlot: func() {
							ui.Row().Style(s.Width(s.Fill), s.Height(40), s.Padding(0, 12), s.Align(s.Center)).Children(func() {
								ui.Text("AI 运维助手").Style(s.FontSize(theme.FontControl), s.TextColor(p.Ink))
							})
						},
						EmptySlot: func() {
							ui.Box().Style(s.Grow(1), s.Width(s.Fill))
						},
						AboveComposerSlot: func() {
							ui.Box().Style(s.Width(s.Fill), s.Height(2))
						},
					})
				})
			})
		}, 1000, winH)
		tester.SetLocale("zh-Hans")
		tester.Frame()

		// 1. 推入多行 bash 命令审批卡。
		respCh := make(chan agent.ApprovalDecision, 1)
		chattools.EnqueueApproval(&h.app.App, agent.ApprovalRequest{
			ID:        "req-ssh-multiline",
			CallID:    "call-ssh-1",
			SessionID: sess.ID,
			ToolName:  "bash",
			Title:     "允许运行命令？",
			Reason:    "查看服务器当前运行状态与资源占用",
			Detail:    longMultilineCmd,
		}, respCh, time.Now().Add(5*time.Minute))
		h.app.Signals.Notify(kit.DomainChat, kit.DomainOverlays)

		// 给 4 帧完成初始挂载与首轮尺寸测量，然后检查后续 24 帧是否出现任何高度震荡跳动。
		for range 4 {
			tester.Frame()
			tester.Advance(16 * time.Millisecond)
		}

		allowLabel := locales.In("zh-Hans").ApprovalAllowOnce()
		var minY, maxY float32
		var minTitleY, maxTitleY float32
		var minDock, maxDock float32
		var ySamples []float32
		childPane := cpHost.Pane("ssh-assistant-pane")
		if childPane == nil {
			t.Fatalf("winH=%.0f: 未获取到嵌入式 ChildPane", winH)
		}
		if childPane.FloatingApprovalHost {
			t.Fatalf("winH=%.0f: 嵌入式自定义 ChildPane 应处于 !FloatingApprovalHost 模式", winH)
		}

		for i := range 24 {
			tester.Frame()
			tester.Advance(16 * time.Millisecond)
			rect, ok := tester.Find(allowLabel)
			if !ok {
				t.Fatalf("winH=%.0f frame=%d: 未渲染审批按钮 %q，texts=%q", winH, i, allowLabel, tester.Texts())
			}
			titleRect, okTitle := tester.Find("允许运行命令？")
			if !okTitle {
				t.Fatalf("winH=%.0f frame=%d: 未渲染审批标题，texts=%q", winH, i, tester.Texts())
			}
			dockH := childPane.EnsureComposerDockH().Peek()
			if i == 0 {
				minY, maxY = rect.Y, rect.Y
				minTitleY, maxTitleY = titleRect.Y, titleRect.Y
				minDock, maxDock = dockH, dockH
			} else {
				minY, maxY = min(minY, rect.Y), max(maxY, rect.Y)
				minTitleY, maxTitleY = min(minTitleY, titleRect.Y), max(maxTitleY, titleRect.Y)
				minDock, maxDock = min(minDock, dockH), max(maxDock, dockH)
			}
			ySamples = append(ySamples, titleRect.Y)
		}

		if winH == 656 {
			dumpApprovalStabilityShot(t, tester, "approval_embedded_656_light")
		}

		if maxY-minY > 0.5 || maxTitleY-minTitleY > 0.5 || maxDock-minDock > 0.5 {
			t.Fatalf("winH=%.0f 嵌入式审批卡出现高度震荡跳动！allowY=[%.1f..%.1f] titleY=[%.1f..%.1f] dockH=[%.1f..%.1f] samples=%v",
				winH, minY, maxY, minTitleY, maxTitleY, minDock, maxDock, ySamples)
		}

		// 清理审批卡并验证同窗口下的长问答卡（ask_user）同样零震荡。
		chattools.ResolveApproval(&h.app.App, "req-ssh-multiline", agent.DecisionDeny)
		h.app.Signals.Notify(kit.DomainChat, kit.DomainOverlays)
		tester.Frame()

		askPayload := &statewf.AskUserPayload{
			Question:         "请选择下一步要执行的服务器诊断方案（含多项可选配置）",
			SelectionMode:    "single",
			AllowCustomInput: true,
			Options: []statewf.AskUserOption{
				{Label: "方案 1：仅采集基础 CPU、内存、磁盘与网络端口快照", Description: "只读低开销检查，不影响线上业务", Recommended: true},
				{Label: "方案 2：分析 systemd 关键服务日志与近期 OOM 记录", Description: "拉取最近 200 行 journalctl 错误摘要"},
				{Label: "方案 3：检查 Docker 容器状态与僵尸进程占用", Description: "定位容器重启与高内存占用实例"},
				{Label: "方案 4：排查数据库连接池与慢查询日志", Description: "统计连接数峰值及锁等待"},
				{Label: "方案 5：执行磁盘 IO 吞吐与 inode 耗尽扫描", Description: "定位大日志文件目录"},
				{Label: "方案 6：检查 Nginx 反向代理与证书过期时间", Description: "校验上游健康状态与 TLS 有效期"},
			},
		}
		h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
			Req: agent.ApprovalRequest{
				ID:        "req-ssh-ask",
				CallID:    "call-ssh-ask-1",
				SessionID: sess.ID,
				ToolName:  "ask_user",
				Title:     askPayload.Question,
			},
			Kind:       statewf.RequestKindQuestion,
			AskPayload: askPayload,
			ExpiresAt:  time.Now().Add(5 * time.Minute),
		})
		h.app.Signals.Notify(kit.DomainChat, kit.DomainOverlays)

		for range 4 {
			tester.Frame()
			tester.Advance(16 * time.Millisecond)
		}

		submitLabel := locales.In("zh-Hans").AskUserSubmitButton()
		var askMinY, askMaxY float32
		var askMinDock, askMaxDock float32
		for i := range 24 {
			tester.Frame()
			tester.Advance(16 * time.Millisecond)
			rect, ok := tester.Find(submitLabel)
			if !ok {
				t.Fatalf("winH=%.0f frame=%d: 未渲染问答卡提交按钮 %q，texts=%q", winH, i, submitLabel, tester.Texts())
			}
			dockH := childPane.EnsureComposerDockH().Peek()
			if i == 0 {
				askMinY, askMaxY = rect.Y, rect.Y
				askMinDock, askMaxDock = dockH, dockH
			} else {
				if rect.Y < askMinY {
					askMinY = rect.Y
				}
				if rect.Y > askMaxY {
					askMaxY = rect.Y
				}
				if dockH < askMinDock {
					askMinDock = dockH
				}
				if dockH > askMaxDock {
					askMaxDock = dockH
				}
			}
		}

		if winH == 656 {
			dumpApprovalStabilityShot(t, tester, "ask_embedded_656_light")
		}

		if math.Abs(float64(askMaxY-askMinY)) > 0.5 || math.Abs(float64(askMaxDock-askMinDock)) > 0.5 {
			t.Fatalf("winH=%.0f 嵌入式问答卡出现高度震荡跳动！submitY=[%.1f..%.1f] dockH=[%.1f..%.1f]",
				winH, askMinY, askMaxY, askMinDock, askMaxDock)
		}
		if u := tester.Untracked(); len(u) > 0 {
			t.Fatalf("winH=%.0f 存在 Untracked 读取: %v", winH, u)
		}
		if w := tester.OwnedWrites(); len(w) > 0 {
			t.Fatalf("winH=%.0f 存在 OwnedWrites: %v", winH, w)
		}
		if se := tester.StaticEffects(); len(se) > 0 {
			t.Fatalf("winH=%.0f 存在 StaticEffects: %v", winH, se)
		}
		cpHost.ReleaseAll()
	}
}
