// chat_alignment_session_switch_reveal_test.go 验证新会话切换无闪烁以及流式回复揭示与尾部交接零纵向跳动。
package shell

import (
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func TestSwitchFromNewSessionNoFlicker(t *testing.T) {
	cloneImage := func(src image.Image) *image.RGBA {
		b := src.Bounds()
		dst := image.NewRGBA(b)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				dst.Set(x, y, src.At(x, y))
			}
		}
		return dst
	}
	diffPixels := func(a, b image.Image, x0, y0, x1, y1 int) int {
		changed := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				r1, g1, b1, _ := a.At(x, y).RGBA()
				r2, g2, b2, _ := b.At(x, y).RGBA()
				d := math.Abs(float64(r1>>8)-float64(r2>>8)) +
					math.Abs(float64(g1>>8)-float64(g2>>8)) +
					math.Abs(float64(b1>>8)-float64(b2>>8))
				if d > 6 {
					changed++
				}
			}
		}
		return changed
	}

	t.Run("TranscriptLayoutScrollAndFocusBorderStable", func(t *testing.T) {
		h := newHarness(t)
		h.app.Prefs.WideChat = true
		h.app.Prefs.SidebarWidth = 354
		h.app.Prefs.Theme = "dark"
		h.tester.SetDark(true)
		h.tester.Resize(1508, 946)
		h.notifyAll()
		h.tester.Frame()
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

		now := time.Now().UnixMilli()
		var msgs []llm.Message
		for i := 0; i < 4; i++ {
			msgs = append(msgs,
				llm.Message{
					Role:      llm.RoleUser,
					Content:   []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %d 轮提问：请梳理整个项目的入口模块与状态同步机制。", i+1)}},
					Timestamp: now - int64(500-i*100)*1000,
				},
				llm.Message{
					Role:       llm.RoleAssistant,
					Content:    []llm.Content{{Type: "text", Text: strings.Repeat("这是一段较长的结构说明，用来撑开消息列表产生垂直滚动并验证换行宽度稳定。", 4)}},
					StopReason: llm.StopDone,
					Timestamp:  now - int64(480-i*100)*1000,
				},
			)
		}
		msgs = append(msgs,
			llm.Message{
				Role:      llm.RoleUser,
				Content:   []llm.Content{{Type: "text", Text: "最后总结一下配置项与架构取舍"}},
				Timestamp: now - 30_000,
			},
			llm.Message{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: "## 旁路：配置与状态\n\n| 数据 | 位置 | 更新方式 |\n| --- | --- | --- |\n| 会话 | `sessions/sessions.db` | 每次追加同步写 |\n| 偏好 | `preferences.json` | 内存快照后台顺序落盘 |\n\n需要我继续深入哪一块？"}},
				StopReason: llm.StopDone,
				Timestamp:  now - 10_000,
			},
		)

		s := seedTestSession(t, h, "项目架构梳理", msgs)
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == len(msgs)
		})
		h.settle()

		v := h.app.CurrentView()
		beforeHd, ok := h.tester.Find("旁路：配置与状态")
		if !ok {
			t.Fatalf("切换前找不到正文标题，画面上是 %q", h.tester.Texts())
		}
		beforeInp, ok := h.tester.Find("消息")
		if !ok {
			t.Fatal("切换前找不到输入框")
		}
		beforeY := kit.ScrollY(v.ScrollState)
		beforeImg := cloneImage(h.tester.Image())

		// 切到新对话再切回该会话：
		// 1. 贴底状态、滚动位置与输入框位置/聚焦边框首帧即精确到位、零边框闪烁；
		// 2. 普通模式下正文区执行 Arc UI 6px 微升显影并在 384ms 后逐像素落回 beforeImg；
		// 3. ReduceMotion="on" 模式下正文区首帧即与 beforeImg 零像素差异。
		h.app.sessions.OpenSession("")
		h.tester.Frame()
		h.settle()

		h.app.sessions.OpenSession(s.ID)
		h.tester.Frame()
		afterImg0 := cloneImage(h.tester.Image())

		afterHd, ok := h.tester.Find("旁路：配置与状态")
		if !ok {
			t.Fatal("切回后找不到正文标题")
		}
		afterInp, ok := h.tester.Find("消息")
		if !ok {
			t.Fatal("切回后找不到输入框")
		}
		if v.ListEl == nil || !v.ListEl.AtEnd() {
			t.Fatalf("切回会话后应保持贴底，实际 scrollY=%.1f/%.1f atEnd=false", kit.ScrollY(v.ScrollState), kit.ScrollMaxY(v.ScrollState))
		}
		if math.Abs(float64(kit.ScrollY(v.ScrollState)-beforeY)) > 0.5 {
			t.Fatalf("切回会话后滚动位置漂移：before=%.1f after=%.1f", beforeY, kit.ScrollY(v.ScrollState))
		}
		if math.Abs(float64(afterHd.X-beforeHd.X)) > 0.5 || math.Abs(float64(afterHd.Y-beforeHd.Y)) > 6.5 {
			t.Fatalf("切回会话后首帧正文位置超出微升上限：before=%+v after=%+v", beforeHd, afterHd)
		}
		if math.Abs(float64(afterInp.X-beforeInp.X)) > 0.5 || math.Abs(float64(afterInp.W-beforeInp.W)) > 0.5 {
			t.Fatalf("切回会话后输入框位置/宽度漂移：before=%+v after=%+v", beforeInp, afterInp)
		}

		// 推进若干动画帧：输入框卡片及聚焦边框首帧即应处于聚焦态边框色，不应出现 HoverColors 边框过渡闪烁。
		// 采样范围精确限定在输入框卡片不透明主体内（避开卡片圆角外侧与上方露出的正文流显影像素）。
		cardRect := h.app.Composer.ComposerHandle.Bounds()
		cx0 := int(cardRect.X) + 16
		cy0 := int(cardRect.Y)
		cx1 := int(cardRect.X+cardRect.W) - 16
		cy1 := int(cardRect.Y + cardRect.H)
		prev := afterImg0
		for step := 1; step <= 4; step++ {
			h.tester.Advance(16 * time.Millisecond)
			h.tester.Frame()
			cur := cloneImage(h.tester.Image())
			if changed := diffPixels(prev, cur, cx0, cy0, cx1, cy1); changed != 0 {
				t.Fatalf("切回后第 %d 帧输入框区域仍有 %d px 变化（边框聚焦过渡闪烁）", step, changed)
			}
			prev = cur
		}
		for range 22 {
			h.tester.Advance(16 * time.Millisecond)
			h.tester.Frame()
		}
		settledHd, ok := h.tester.Find("旁路：配置与状态")
		if !ok {
			t.Fatal("切回收敛后找不到正文标题")
		}
		if math.Abs(float64(settledHd.X-beforeHd.X)) > 0.5 || math.Abs(float64(settledHd.Y-beforeHd.Y)) > 0.5 {
			t.Fatalf("切回会话收敛后正文位置漂移：before=%+v settled=%+v", beforeHd, settledHd)
		}
		if changed := diffPixels(beforeImg, h.tester.Image(), 400, 45, 1495, 760); changed != 0 {
			t.Fatalf("切回会话收敛后正文区域与切换前存在 %d px 差异，说明发生了重排或未收敛", changed)
		}

		// ReduceMotion="on" 切回时正文首帧应零像素差异直达稳态。
		h.app.Prefs.ReduceMotion = "on"
		h.notifyAll()
		h.settle()
		h.app.sessions.OpenSession("")
		h.tester.Frame()
		h.settle()
		h.app.sessions.OpenSession(s.ID)
		h.tester.Frame()
		if changed := diffPixels(beforeImg, h.tester.Image(), 400, 45, 1495, 760); changed != 0 {
			t.Fatalf("ReduceMotion=on 切回会话首帧正文区域应零差异，实际存在 %d px 差异", changed)
		}
	})

	t.Run("GitStatusCachedAcrossNewSession", func(t *testing.T) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

		repo := initTempGitRepo(t)
		if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, repo)
		h.applyUntil("加载 Git 状态", func() bool {
			return h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.IsRepo && len(h.app.Workspace.GitStatus.Changes) == 1
		})

		now := time.Now().UnixMilli()
		s := seedTestSession(t, h, "仓库会话", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "查看状态"}}, Timestamp: now - 5000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的"}}, StopReason: llm.StopDone, Timestamp: now - 2000},
		})
		sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, s.ID, h.app.Projects[0].ID)
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载仓库会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == 2 && h.app.Workspace.GitStatus != nil
		})
		h.settle()
		branch := h.app.Workspace.GitStatus.Branch
		if branch == "" {
			branch = "HEAD"
		}

		// 切到不绑定项目的新对话：工作区条不显示该仓库 Git 状态。
		h.app.sessions.OpenSession("")
		sidebarproj.SelectWorkspaceProject(&h.app.App, &h.app.sidebar.projects, "")
		h.tester.Frame()
		if h.app.Workspace.GitStatus != nil {
			t.Fatalf("新对话无工作目录时 gitStatus 应为空，实际 %+v", h.app.Workspace.GitStatus)
		}

		// 切回仓库会话：在后台 gitutil.Inspect 尚未回报前，首帧即应命中缓存立即显示分支与改动，不闪空。
		h.app.sessions.OpenSession(s.ID)
		h.tester.Frame()
		if h.app.Workspace.GitStatus == nil || !h.app.Workspace.GitStatus.IsRepo || h.app.Workspace.GitStatus.Branch != branch || len(h.app.Workspace.GitStatus.Changes) != 1 {
			t.Fatalf("切回已查过的仓库目录时应立即命中缓存 Git 状态（含分支 %q 与改动数 1），实际 %+v", branch, h.app.Workspace.GitStatus)
		}

		// 后台静默刷新仍应正常完成。
		h.applyUntil("后台刷新 Git 状态完成", func() bool {
			return !h.app.Workspace.GitStatusBusy && h.app.Workspace.GitStatus != nil && h.app.Workspace.GitStatus.IsRepo
		})
	})

	t.Run("ColdSessionLoadingKeepsComposerMounted", func(t *testing.T) {
		h := newHarness(t)
		h.app.Prefs.WideChat = true
		h.app.Prefs.SidebarWidth = 354
		h.tester.Resize(1508, 946)
		h.notifyAll()
		h.tester.Frame()
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

		now := time.Now().UnixMilli()
		s := seedTestSession(t, h, "冷会话", []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "你好"}}, Timestamp: now - 5000},
			{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "你好，这是历史回复"}}, StopReason: llm.StopDone, Timestamp: now - 2000},
		})
		// 确保从新会话切入未缓存的冷会话。
		h.app.sessions.OpenSession("")
		h.tester.Frame()
		h.settle()

		h.app.sessions.OpenSession(s.ID)
		// 故意不先 drain h.updates，检查 view.loading == true 时的首帧。
		h.tester.Frame()
		v := h.app.CurrentView()
		if v == nil || !v.Loading {
			t.Fatalf("未处理后台加载回调前应处于 loading 状态，实际 view=%+v", v)
		}
		loadingInp, ok := h.tester.Find("消息")
		if !ok {
			t.Fatalf("冷会话加载中应保留底部输入框不闪失，画面上是 %q", h.tester.Texts())
		}

		// 加载中按 Enter 不应吞掉草稿。
		if err := h.tester.Focus("消息"); err != nil {
			t.Fatalf("加载中聚焦输入框失败：%v", err)
		}
		h.tester.Type("草稿内容")
		if h.app.Composer.Input != "草稿内容" {
			t.Fatalf("加载中输入草稿应写入输入框，实际 input=%q", h.app.Composer.Input)
		}
		h.tester.Key(0, ui.KeyEnter)
		if h.app.Composer.Input != "草稿内容" {
			t.Fatalf("会话加载中按 Enter 不应清空草稿，实际 input=%q", h.app.Composer.Input)
		}

		// 加载完成后输入框横向位置与宽度保持一致，不跳动。
		h.applyUntil("冷会话加载完成", func() bool {
			return !v.Loading && len(v.Messages) == 2
		})
		loadedInp, ok := h.tester.Find("消息")
		if !ok {
			t.Fatal("冷会话加载完成后找不到输入框")
		}
		if math.Abs(float64(loadedInp.X-loadingInp.X)) > 0.5 || math.Abs(float64(loadedInp.W-loadingInp.W)) > 0.5 {
			t.Fatalf("冷会话加载前后输入框发生跳动：loading=%+v loaded=%+v", loadingInp, loadedInp)
		}
	})
}

func TestReplyRevealAndTailHandoffNoVerticalJump(t *testing.T) {
	seedOverflowSession := func(title string) (*harness, *state.SessionView, *state.ChatMessage, *state.ChatMessage) {
		t.Helper()
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		base := time.Now().UnixMilli()
		var msgs []llm.Message
		for k := 0; k < 10; k++ {
			ts := base - int64((15-k)*60_000)
			msgs = append(msgs,
				llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: fmt.Sprintf("问题 %d：请问这是什么？", k)}}, Timestamp: ts},
				llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: fmt.Sprintf("回答 %d：用来撑满视口的历史消息。\n\n- 要点一\n- 要点二", k)}}, StopReason: llm.StopDone, Timestamp: ts + 2000},
			)
		}
		s := seedTestSession(t, h, title, msgs)
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == len(msgs)
		})
		v := h.app.CurrentView()
		h.replaceTester(func() *ui.Tester {
			return ui.NewTesterWith(func() {
				h.ctx = ui.Current()
				h.app.view()
			}, 1000, 560, ui.TesterOptions{Dark: true})
		})
		v.ListEl.ScrollToEnd()
		h.settle()
		h.tester.Advance(500 * time.Millisecond)

		now := h.now()
		userMsg := h.app.turns.NewMessage(true, "收到", now)
		userMsg.Done = true
		reply := h.app.turns.NewMessage(false, "", now)
		reply.Done = false
		reply.StartedAt = now
		v.Messages = append(v.Messages, userMsg, reply)
		v.Cancel = func() {}
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		h.notifyAll()
		h.tester.Frame()
		v.ListEl.ScrollToEnd()
		h.tester.Frame()
		h.tester.Advance(500 * time.Millisecond)
		return h, v, userMsg, reply
	}

	// 1. 短回复：首包到达后立即结束，淡入收尾切换为真实操作栏时不得再把对话往上顶 30dp。
	t.Run("short_reply_no_jump_when_revealed", func(t *testing.T) {
		h, v, _, reply := seedOverflowSession("短回复不顶跳")
		reply.FirstWordAt = h.now()
		reply.Text = "好的！有需要随时说。"
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		h.tester.Frame()
		h.tester.Advance(16 * time.Millisecond)

		reply.Done = true
		reply.FinishedAt = reply.StartedAt.Add(2600 * time.Millisecond)
		reply.OutputTokens = 10
		v.Cancel = nil
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		h.notifyAll()
		h.tester.Frame()

		// 淡入期间页脚先占槽、不提前构建操作栏按钮；记录稳定后的用户气泡基准位置。
		h.tester.Advance(33 * time.Millisecond)
		if h.tester.HasText("重新生成") {
			t.Fatalf("淡入收尾期间不应提前构建最新回复操作栏，画面上是 %q", h.tester.Texts())
		}
		baseUser, ok := h.tester.Find("收到")
		if !ok {
			t.Fatalf("淡入期间找不到用户消息，画面上是 %q", h.tester.Texts())
		}

		// 推进穿过 streamPace 与 400ms 淡入及 FollowAnimation，确认页脚已切换出来且全程零上顶。
		sawActions := false
		for step := 0; step < 40; step++ {
			h.tester.Advance(33 * time.Millisecond)
			if h.tester.HasText("重新生成") {
				sawActions = true
			}
			curUser, ok := h.tester.Find("收到")
			if !ok {
				t.Fatalf("第 %d 帧找不到用户消息", step)
			}
			if math.Abs(float64(curUser.Y-baseUser.Y)) > 0.5 {
				t.Fatalf("第 %d 帧回复淡入/操作栏切换导致对话位移：baseY=%.1f curY=%.1f (delta=%.1f)",
					step, baseUser.Y, curUser.Y, curUser.Y-baseUser.Y)
			}
		}
		if !sawActions {
			t.Fatalf("淡入结束后应切换到真实操作栏，画面上是 %q", h.tester.Texts())
		}
	})

	// 2. 流式长回复：结束交接帧（itemTail 30dp → actions-slot 30dp）与淡入完成帧（actions-slot → actions）均不得上下跳动。
	t.Run("streaming_reply_zero_delta_handoff", func(t *testing.T) {
		h, v, _, reply := seedOverflowSession("流式长回复无缝交接")
		reply.FirstWordAt = h.now()
		reply.Text = "这是一段用于验证运行行与页脚零高度差交接的流式回复。"
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		for range 12 {
			h.tester.Advance(33 * time.Millisecond)
		}
		// 等待流式出字和列表滑行完全落定后再结束本轮，单独测量交接瞬间与淡入结束时的位移。
		h.tester.Advance(600 * time.Millisecond)
		beforeFinish, ok := h.tester.Find("收到")
		if !ok {
			t.Fatalf("流式结束前找不到用户消息，画面上是 %q", h.tester.Texts())
		}

		// 再追加最后几个字并立刻结束，确保结束时仍处于淡入期（revealed=false）。
		reply.Text += "收尾。"
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		h.tester.Frame()
		reply.Done = true
		reply.FinishedAt = reply.StartedAt.Add(2600 * time.Millisecond)
		reply.OutputTokens = 40
		v.Cancel = nil
		reply.EnsureStream().Sync(reply.Text, reply.Thinking, reply.Done, true)
		h.notifyAll()
		h.tester.Frame()

		sawActions := false
		for step := 0; step < 40; step++ {
			h.tester.Advance(33 * time.Millisecond)
			if h.tester.HasText("重新生成") {
				sawActions = true
			}
			curUser, ok := h.tester.Find("收到")
			if !ok {
				t.Fatalf("交接后第 %d 帧找不到用户消息", step)
			}
			if math.Abs(float64(curUser.Y-beforeFinish.Y)) > 0.5 {
				t.Fatalf("交接或淡入完成后第 %d 帧出现垂直跳动：beforeY=%.1f curY=%.1f (delta=%.1f)",
					step, beforeFinish.Y, curUser.Y, curUser.Y-beforeFinish.Y)
			}
		}
		if !sawActions {
			t.Fatalf("淡入结束后应切换到真实操作栏，画面上是 %q", h.tester.Texts())
		}
	})
}
