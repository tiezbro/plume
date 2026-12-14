// plan14_ui_acceptance_test.go 验证 Plan 14 封板 120fps 大负载帧预算与静置停钟红线：
//  1. 10,000 节点文件树高速滚动（P95 <= 8.33ms）；
//  2. 大文件 Git Diff 展开与高速滚动（P95 <= 8.33ms）；
//  3. 持续 PTY 终端输出期间主界面渲染（P95 <= 8.33ms）；
//  4. 主窗口 + PanelPopoutWindow（155 KiB Markdown 预览）双窗并行渲染（P95 <= 8.33ms）及静置 2 秒后双窗帧循环均停钟。
//
// 全程零 time.Sleep，显式校验主副双窗 Untracked/OwnedWrites/StaticEffects 为空。
package shell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	"plume/internal/core/llm"
)

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=PlumeTest",
		"GIT_AUTHOR_EMAIL=test@plume.invalid",
		"GIT_COMMITTER_NAME=PlumeTest",
		"GIT_COMMITTER_EMAIL=test@plume.invalid",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestPlan14Panel120FPSHeavyLoadAndIdleClockStop(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过 Plan 14 重负载 120fps 预算验证")
	}
	strict := os.Getenv("PLUME_PERF_STRICT") == "1"
	const budgetP95 = 8.33

	t.Run("Files10000NodesScroll", func(t *testing.T) {
		h := newPerfHarness(t, 1280, 780)
		workDir := t.TempDir()
		const totalFiles = 10000
		for i := 0; i < totalFiles; i++ {
			name := fmt.Sprintf("node_%05d.txt", i)
			f, err := os.Create(filepath.Join(workDir, name))
			if err != nil {
				t.Fatalf("create %s: %v", name, err)
			}
			_ = f.Close()
		}
		seedPerfSession(h, "10k 文件树压测", workDir, []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查万级节点文件树滚动"}}, Timestamp: time.Now().UnixMilli()},
		})
		panelfiles.OpenFilesPanelFor(&h.app.App, &h.app.panels.files, workDir, nil)
		h.waitUntil("10,000 节点文件树加载完成", func() bool {
			h.tester.Frame()
			return h.tester.HasText("node_00000.txt")
		})
		h.settle()

		pr := h.panelRect()
		pt := ui.Point{X: pr.X + pr.W*0.5, Y: pr.Y + pr.H*0.5}
		const frames = 120
		samples := make([]time.Duration, 0, frames)
		for i := 0; i < frames; i++ {
			t0 := time.Now()
			h.tester.Scroll(pt, 0, 220)
			h.drain()
			h.tester.Frame()
			samples = append(samples, time.Since(t0))
		}
		if h.tester.HasText("node_00000.txt") {
			t.Fatalf("10,000 节点文件树滚动 120 帧后应离开首行")
		}
		stats := computeFrameStats(samples)
		t.Logf("Files10000NodesScroll: avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms", stats.avgMS, stats.p50MS, stats.p95MS, stats.maxMS)
		if strict && stats.p95MS > budgetP95 {
			t.Fatalf("10,000 节点文件树滚动 P95=%.2fms 超过 %.2fms 预算", stats.p95MS, budgetP95)
		}
	})

	t.Run("LargeGitDiffScroll", func(t *testing.T) {
		h := newPerfHarness(t, 1280, 780)
		repoDir := t.TempDir()
		runGitCmd(t, repoDir, "init")
		var orig, mod strings.Builder
		const totalLines = 2400
		for i := 1; i <= totalLines; i++ {
			fmt.Fprintf(&orig, "func computeMetric_%04d(x int) int { return x + %d }\n", i, i)
			if i%30 == 0 {
				fmt.Fprintf(&mod, "func computeMetric_%04d(x int) int { return x*2 + %d } // updated hunk\n", i, i+1000)
			} else {
				fmt.Fprintf(&mod, "func computeMetric_%04d(x int) int { return x + %d }\n", i, i)
			}
		}
		target := filepath.Join(repoDir, "large_diff.go")
		if err := os.WriteFile(target, []byte(orig.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		runGitCmd(t, repoDir, "add", "large_diff.go")
		runGitCmd(t, repoDir, "commit", "-m", "initial large file")
		if err := os.WriteFile(target, []byte(mod.String()), 0o644); err != nil {
			t.Fatal(err)
		}

		seedPerfSession(h, "大文件 Git Diff 压测", repoDir, []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查大文件 Git Diff 滚动"}}, Timestamp: time.Now().UnixMilli()},
		})
		panelgit.OpenGitPanelFor(&h.app.App, &h.app.panels.git, repoDir)
		h.waitUntil("Git 状态加载出 large_diff.go", func() bool {
			h.tester.Frame()
			return h.tester.HasText("large_diff.go")
		})
		h.settle()
		if err := h.tester.Click("large_diff.go"); err != nil {
			t.Fatalf("未点击到 large_diff.go 变更行: %v", err)
		}
		h.waitUntil("大文件 Git Diff 展开完成", func() bool {
			h.tester.Frame()
			for _, txt := range h.tester.Texts() {
				if strings.Contains(txt, "行未修改") {
					return true
				}
			}
			return false
		})
		h.settle()

		pr := h.panelRect()
		pt := ui.Point{X: pr.X + pr.W*0.5, Y: pr.Y + pr.H*0.6}
		const frames = 120
		samples := make([]time.Duration, 0, frames)
		for i := 0; i < frames; i++ {
			t0 := time.Now()
			h.tester.Scroll(pt, 0, 180)
			h.drain()
			h.tester.Frame()
			samples = append(samples, time.Since(t0))
		}
		stats := computeFrameStats(samples)
		t.Logf("LargeGitDiffScroll: avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms", stats.avgMS, stats.p50MS, stats.p95MS, stats.maxMS)
		if strict && stats.p95MS > budgetP95 {
			t.Fatalf("大文件 Git Diff 滚动 P95=%.2fms 超过 %.2fms 预算", stats.p95MS, budgetP95)
		}
	})

	t.Run("ContinuousTerminalOutput", func(t *testing.T) {
		h := newPerfHarness(t, 1280, 780)
		workDir := t.TempDir()
		h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
			opts.Command = []string{
				"/bin/sh", "-c",
				"i=0; while [ $i -lt 500 ]; do printf 'TERM_STREAM_%04d payload=0123456789abcdef\n' $i; i=$((i+1)); done; printf 'TERM_STREAM_END\n'; exec /bin/sh",
			}
			opts.Dir = workDir
			opts.ShellIntegration = false
			return terminal.New(opts)
		}
		seedPerfSession(h, "持续终端输出压测", workDir, []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查持续终端输出渲染"}}, Timestamp: time.Now().UnixMilli()},
		})
		panelterminal.OpenInDir(&h.app.App, &h.app.panels.terminal, workDir)
		h.waitUntil("活终端实例启动", func() bool {
			h.tester.Frame()
			tab, ok := h.app.panelCtrl.ActiveTab()
			return ok && tab.Kind == string(state.PanelTerminal) && panelterminal.HasLiveTerminal(&h.app.panels.terminal, tab.ID)
		})

		const frames = 120
		samples := make([]time.Duration, 0, frames)
		for i := 0; i < frames; i++ {
			t0 := time.Now()
			h.drain()
			h.tester.Advance(8 * time.Millisecond)
			h.tester.Frame()
			samples = append(samples, time.Since(t0))
		}
		stats := computeFrameStats(samples)
		t.Logf("ContinuousTerminalOutput: avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms", stats.avgMS, stats.p50MS, stats.p95MS, stats.maxMS)
		if strict && stats.p95MS > budgetP95 {
			t.Fatalf("持续终端输出渲染 P95=%.2fms 超过 %.2fms 预算", stats.p95MS, budgetP95)
		}
	})

	t.Run("DualWindowParallelRenderAndIdleClockStop", func(t *testing.T) {
		h := newPerfHarness(t, 1280, 780)
		workDir := t.TempDir()
		paperPath := filepath.Join(workDir, "dual_window_155kb.md")
		paperText := buildLargePaperMarkdown(155 * 1024)
		if err := os.WriteFile(paperPath, []byte(paperText), 0o644); err != nil {
			t.Fatal(err)
		}
		seedPerfSession(h, "主副双窗并行与停钟验证", workDir, []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "主窗口对话与独立面板副窗并行渲染"}}, Timestamp: time.Now().UnixMilli()},
		})

		var popWin *fakePopoutWindow
		h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow {
			popWin = &fakePopoutWindow{opts: opts}
			return popWin
		}

		panelfiles.OpenFilesPanelFor(&h.app.App, &h.app.panels.files, workDir, nil)
		panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, paperPath)
		var previewTabID int
		h.waitUntil("155KB 预览在主窗加载就绪", func() bool {
			h.tester.Frame()
			tab, ok := h.app.panelCtrl.ActiveTab()
			if ok && tab.Kind == string(state.PanelPreview) && h.tester.HasText("第 1 章 人性概念的历史谱系与现代演进") {
				previewTabID = tab.ID
				return true
			}
			return false
		})

		deskwin.PopoutPanelTab(&h.app.App, &h.app.desktop.windows, previewTabID)
		pw := deskwin.FindPanelWindowByTabID(&h.app.desktop.windows, previewTabID)
		if popWin == nil || pw == nil {
			t.Fatal("PanelPopoutWindow 弹出失败")
		}
		popTester := ui.NewTester(func() {
			deskwin.BuildPanelWindowView(&h.app.App, &h.app.desktop.windows, pw)
		}, 720, 560)
		popTester.SetLocale("zh-Hans")
		popTester.SetPreferences(ui.Preferences{ReduceMotion: true})
		defer func() {
			deskwin.ClosePanelWindowByTabID(&h.app.App, &h.app.desktop.windows, previewTabID, true)
			h.drain()
			assertTesterDiagnosticsClean(t, popTester)
			popTester.Close()
		}()
		popTester.Frame()
		popTester.Frame()
		if !popTester.HasText("第 1 章 人性概念的历史谱系与现代演进") {
			t.Fatalf("独立面板副窗未渲染出 155KB 预览内容，texts=%q", popTester.Texts())
		}

		mainPr := h.panelRect()
		mainPt := ui.Point{X: mainPr.X + mainPr.W*0.5, Y: mainPr.Y + mainPr.H*0.5}
		popPt := ui.Point{X: 360, Y: 300}
		const frames = 120
		samples := make([]time.Duration, 0, frames)
		for i := 0; i < frames; i++ {
			t0 := time.Now()
			h.tester.Scroll(mainPt, 0, 80)
			popTester.Scroll(popPt, 0, 180)
			h.drain()
			h.tester.Frame()
			popTester.Frame()
			samples = append(samples, time.Since(t0))
		}
		stats := computeFrameStats(samples)
		t.Logf("DualWindowParallelRender(Main+Popout155KB): avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms", stats.avgMS, stats.p50MS, stats.p95MS, stats.maxMS)
		if strict && stats.p95MS > budgetP95 {
			t.Fatalf("主副双窗并行渲染 P95=%.2fms 超过 %.2fms 预算", stats.p95MS, budgetP95)
		}

		// 静置 2 秒后核验主副双窗均停止请求重绘（帧循环停钟）。
		for i := 0; i < 10; i++ {
			h.drain()
			h.tester.Advance(220 * time.Millisecond)
			popTester.Advance(220 * time.Millisecond)
			h.tester.Frame()
			popTester.Frame()
		}
		if h.tester.FrameRequested() {
			t.Fatal("主窗口静置超过 2 秒后仍持续请求重绘，未停钟")
		}
		if popTester.FrameRequested() {
			t.Fatal("PanelPopoutWindow 静置超过 2 秒后仍持续请求重绘，未停钟")
		}
	})
}
