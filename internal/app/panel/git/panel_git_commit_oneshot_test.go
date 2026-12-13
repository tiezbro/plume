// panel_git_commit_oneshot_test.go 验证 Git Commit 说明生成的三级能力链路（直连 / 外部引擎 oneshot 记账 / 第三级禁用态与提示）。
package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/tokens/theme"
)

type stubGitDirectModel struct {
	text  string
	calls *atomic.Int32
}

func (m *stubGitDirectModel) Stream(_ context.Context, _ []llm.Message, _ func(string)) (llm.Message, error) {
	if m.calls != nil {
		m.calls.Add(1)
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: m.text}},
		StopReason: llm.StopDone,
		Usage:      &llm.Usage{Input: 80, Output: 20},
	}, nil
}

func initDirtyGitRepoForOneshot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "main.go")
	runGit("commit", "-m", "chore: init")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "main.go")
	return dir
}

func newGitOneshotHarness(t *testing.T, models []state.ComposerModel, host *Host) (*view, *session.Store, string, *state.GitPanelState) {
	t.Helper()
	ctx := context.Background()
	repo := initDirtyGitRepoForOneshot(t)
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sess, err := store.CreateWithOptions(ctx, session.CreateOptions{CWD: repo, Title: "Git Session"})
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.NewKernel(store, nil)
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir(), Store: store})
	rt.Agent = ag
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: sess.ID,
		Models:    models,
		ModelIdx:  0,
	}
	st := &state.GitPanelState{
		Cwd:              repo,
		CommitDialogOpen: true,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   repo,
			Branch: "main",
			Changes: []gitutil.FileChange{
				{Path: "main.go", Staged: true},
			},
		},
	}
	return newView(a, host), store, sess.ID, st
}

func TestGitCommitMessageThreeTierChainAndSpend(t *testing.T) {
	ctx := context.Background()

	t.Run("tier1_direct_model_preferred", func(t *testing.T) {
		var directCalls, oneshotCalls atomic.Int32
		models := []state.ComposerModel{
			{Id: "codex/gpt-5.4", AgentID: "codex", ModelID: "gpt-5.4", EngineCaps: pluginapi.EngineCapabilities{OneshotText: true}},
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"},
		}
		v, store, sid, st := newGitOneshotHarness(t, models, &Host{
			CreateTurnModel: func(m state.ComposerModel) agent.Model {
				if m.Id == "openai/gpt-5" {
					return &stubGitDirectModel{text: "feat(main): add main entrypoint", calls: &directCalls}
				}
				return nil
			},
			RunOneshotText: func(_ context.Context, _ state.ComposerModel, _, _, _, _ string) (string, pluginapi.EngineTurnUsage, error) {
				oneshotCalls.Add(1)
				return "should-not-run", pluginapi.EngineTurnUsage{}, nil
			},
		})
		v.submitGitCommitDialog(st, false)
		if directCalls.Load() != 1 || oneshotCalls.Load() != 0 {
			t.Fatalf("expected direct=1 oneshot=0, got direct=%d oneshot=%d", directCalls.Load(), oneshotCalls.Load())
		}
		if st.CommitDialogOpen {
			t.Fatal("commit dialog should close after successful tier1 commit")
		}
		spends, err := store.QuerySpend(ctx, 0, 0)
		if err != nil || len(spends) != 1 || spends[0].SessionID != sid || spends[0].Input != 80 || spends[0].Output != 20 {
			t.Fatalf("expected direct commit spend (80/20), got %+v err=%v", spends, err)
		}
	})

	t.Run("tier2_external_oneshot_commits_and_records_real_usage", func(t *testing.T) {
		var oneshotCalls atomic.Int32
		models := []state.ComposerModel{
			{
				Id:         "codex/gpt-5.4",
				AgentID:    "codex",
				ProviderID: "codex",
				ModelID:    "gpt-5.4",
				EngineCaps: pluginapi.EngineCapabilities{OneshotText: true},
			},
		}
		var gotSID string
		v, store, sid, st := newGitOneshotHarness(t, models, &Host{
			RunOneshotText: func(_ context.Context, m state.ComposerModel, sessionID, cwd, sys, user string) (string, pluginapi.EngineTurnUsage, error) {
				oneshotCalls.Add(1)
				gotSID = sessionID
				if m.AgentID != "codex" || sessionID == "" || cwd == "" || !strings.Contains(sys, "Conventional Commits") || !strings.Contains(user, "main.go") {
					t.Errorf("unexpected oneshot args: model=%+v sid=%q cwd=%q", m, sessionID, cwd)
				}
				return "```text\nfeat(main): wire entrypoint via oneshot\n```", pluginapi.EngineTurnUsage{
					InputTokens:     180,
					OutputTokens:    35,
					CacheReadTokens: 15,
				}, nil
			},
		})
		v.submitGitCommitDialog(st, false)
		if oneshotCalls.Load() != 1 || gotSID != sid {
			t.Fatalf("expected 1 oneshot call for sid=%q, got calls=%d gotSID=%q", sid, oneshotCalls.Load(), gotSID)
		}
		if st.CommitDialogOpen {
			t.Fatal("commit dialog should close after successful tier2 commit")
		}
		out, err := exec.Command("git", "-C", st.Status.Root, "log", "-1", "--pretty=%s").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(out)); got != "feat(main): wire entrypoint via oneshot" {
			t.Fatalf("unexpected commit subject: %q", got)
		}
		spends, err := store.QuerySpend(ctx, 0, 0)
		if err != nil || len(spends) != 1 || spends[0].SessionID != sid || spends[0].Input != 180 || spends[0].Output != 35 || spends[0].CacheRead != 15 {
			t.Fatalf("expected oneshot commit spend (180/35/15), got %+v err=%v", spends, err)
		}
	})

	t.Run("tier3_unsupported_external_engine_refuses_generation_but_allows_manual_commit", func(t *testing.T) {
		var oneshotCalls atomic.Int32
		models := []state.ComposerModel{
			{
				Id:         "legacy/m1",
				AgentID:    "legacy-agent",
				ModelID:    "m1",
				EngineCaps: pluginapi.EngineCapabilities{OneshotText: false},
			},
		}
		v, _, _, st := newGitOneshotHarness(t, models, &Host{
			RunOneshotText: func(_ context.Context, _ state.ComposerModel, _, _, _, _ string) (string, pluginapi.EngineTurnUsage, error) {
				oneshotCalls.Add(1)
				return "bad", pluginapi.EngineTurnUsage{}, nil
			},
		})
		plan := v.resolveCommitGenPlan(false)
		if plan.tier != commitGenTierUnavailable || plan.canGenerate() || !strings.Contains(plan.reason, "legacy-agent") {
			t.Fatalf("expected tier3 unavailable with engine reason, got %+v", plan)
		}
		v.generateCommitMessageIntoDialog(st)
		v.submitGitCommitDialog(st, false)
		if oneshotCalls.Load() != 0 {
			t.Fatalf("tier3 must never call external engine, got calls=%d", oneshotCalls.Load())
		}
		if !st.CommitDialogOpen {
			t.Fatal("empty commit on tier3 must stay open instead of committing")
		}
		// 手动输入提交说明后仍可正常提交。
		st.CommitMsg = "chore: manual commit message"
		v.submitGitCommitDialog(st, false)
		if st.CommitDialogOpen {
			t.Fatal("manual commit message should succeed even on tier3")
		}
	})
}

func TestGitCommitDialogTier3DisablesGenerateUIAndShowsReason(t *testing.T) {
	var oneshotCalls atomic.Int32
	models := []state.ComposerModel{
		{
			Id:         "nooneshot/m1",
			AgentID:    "nooneshot-engine",
			ModelID:    "m1",
			EngineCaps: pluginapi.EngineCapabilities{OneshotText: false},
		},
	}
	v, _, _, st := newGitOneshotHarness(t, models, &Host{
		RunOneshotText: func(_ context.Context, _ state.ComposerModel, _, _, _, _ string) (string, pluginapi.EngineTurnUsage, error) {
			oneshotCalls.Add(1)
			return "bad", pluginapi.EngineTurnUsage{}, nil
		},
	})
	pal := theme.Compute(false, s.RGB(59, 130, 246), 1.0)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		v.buildGitCommitDialog(1, st)
	}, 720, 560)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	plan := v.resolveCommitGenPlan(false)
	if !tester.HasText(plan.reason) {
		t.Fatalf("expected tier3 dialog to show explicit reason %q, texts=%q", plan.reason, tester.Texts())
	}
	if !tester.HasText("AI 生成") {
		t.Fatalf("expected AI 生成 button in commit dialog, texts=%q", tester.Texts())
	}
	// 点击被禁用的「AI 生成」按钮绝不得触发外部引擎调用。
	tester.Click("AI 生成")
	tester.Frame()
	if oneshotCalls.Load() != 0 {
		t.Fatalf("clicking disabled tier3 generate button must not invoke oneshot, got %d", oneshotCalls.Load())
	}
}
