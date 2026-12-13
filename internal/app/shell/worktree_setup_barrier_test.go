package shell

import (
	"context"
	"sync/atomic"
	"testing"

	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/workspace/project"
	"plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
)

type setupTerminal struct {
	stubUITermExec
	started chan bgjobs.TerminalRunOptions
	exit    chan bgjobs.TerminalExitResult
}

func (e *setupTerminal) Run(_ context.Context, opts bgjobs.TerminalRunOptions) (bgjobs.TerminalRunResult, error) {
	e.started <- opts
	return bgjobs.TerminalRunResult{TabID: "setup", Completion: e.exit}, nil
}

func TestFirstTurnRespectsWorktreeInitialization(t *testing.T) {
	for _, tc := range []struct {
		name string
		wait bool
		code int
	}{
		{"同步成功", true, 0}, {"同步非零退出", true, 7}, {"异步初始化", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if err := shellbuiltin.Init(&h.app.App, nil, &h.app.builtinHost); err != nil {
				t.Fatal(err)
			}
			h.app.setGateway(testGateway)
			autoTitle := false
			h.app.Prefs.AutoTitle = &autoTitle
			h.app.Projects = []project.Project{{ID: "project", Name: "Project", Path: initTempGitRepo(t)}}
			h.app.Prefs.SelectedProjectID = "project"
			exec := &setupTerminal{started: make(chan bgjobs.TerminalRunOptions, 1), exit: make(chan bgjobs.TerminalExitResult, 1)}
			ext := h.app.RT.Ext
			script := scripts.ProjectScript{ID: "init", Name: "Setup", Command: "setup", RunOnWorktreeCreate: true, WaitForSetup: tc.wait}
			if err := ext.Scripts.SetGlobal([]scripts.ProjectScript{script}, script.ID); err != nil {
				t.Fatal(err)
			}
			ext.TermExec = exec
			ext.WorktreeInit = &scripts.DefaultWorktreeInitRunner{Store: ext.Scripts, Executor: exec}
			var requested, released, premature atomic.Bool
			model := &captureReplyModel{notify: func() {
				premature.Store(!released.Load())
				requested.Store(true)
			}}
			h.app.NewModel = func(magpie.Gateway, string) agent.Model { return model }
			shellbuiltin.SetWorktreePickForProject(&h.app.App, "project", true)
			h.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer)
			h.settle()
			h.sendByEnter("检查初始化顺序")
			h.applyUntil("脚本启动", func() bool { return len(exec.started) > 0 })
			if opts := <-exec.started; opts.WaitForExit != tc.wait || opts.CWD == h.app.Projects[0].Path {
				t.Fatalf("初始化模式或工作树目录错误：%+v", opts)
			}
			if tc.wait {
				h.applyUntil("显示等待条", func() bool { return h.app.AgentRuntime.SetupBar.Active })
				h.settle()
				if err := h.tester.Click(locales.ScriptsViewTerminal()); err != nil || len(exec.revealedTabs) != 1 {
					t.Fatalf("查看终端未切换到初始化终端：%v", err)
				}
			} else {
				h.applyUntil("异步初始化期间发起请求", requested.Load)
			}
			released.Store(true)
			exec.exit <- bgjobs.TerminalExitResult{ExitCode: tc.code, HasCode: true}
			h.applyUntil("首轮完成", func() bool { return h.app.CurrentView().Cancel == nil })
			if requested.Load() != (tc.code == 0) || tc.wait && premature.Load() || h.app.AgentRuntime.SetupBar.Active {
				t.Fatalf("模型请求=%v 提前请求=%v 等待条=%v", requested.Load(), premature.Load(), h.app.AgentRuntime.SetupBar.Active)
			}
		})
	}
}
