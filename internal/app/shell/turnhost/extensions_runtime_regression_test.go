package turnhost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/content"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/agent/runtime/websearch"
	"plume/internal/core/commands/memory"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func strPtr(v string) *string { return &v }

// TestWave4B_MCPConfigSealOpenSanitizeAndProjectReject 验证 Core P0-2：
// 1. 用户级 servers.json 写盘前强制调用 Vault SealServers/SealPluginStates，磁盘绝不存明文密钥；
// 2. 读出解密后仅用于连接池与脱敏 VarView，传给前端 ConnectorItem.Config 时剥离敏感明文；
// 3. 项目级 .mcp.json 严禁写入明文机密字段，提示改用 ${VAR} 占位符或用户级加密连接器。
func TestWave4B_MCPConfigSealOpenSanitizeAndProjectReject(t *testing.T) {
	dataDir := t.TempDir()
	projDir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	s := &state.App{RT: rt, DataDir: dataDir}
	InitExtensionsRuntime(s, nil, nil)
	defer CloseExtensionsRuntime(s)

	secretToken := "sk-live-secret-token-9876543210"
	draft := mcp.ServerDraft{
		Name:      "secure-api",
		Transport: mcp.TransportHTTP,
		URL:       "https://api.example.com/mcp",
		Vars: []mcp.VarDraft{
			{Name: "Authorization", Value: strPtr("Bearer " + secretToken)},
			{Name: "X-Client-Name", Value: strPtr("plume-desktop")},
		},
	}
	if err := saveMCPServerDraft(s, projDir, store.ScopeUser, "", draft); err != nil {
		t.Fatalf("保存用户级 MCP 连接器失败: %v", err)
	}

	rawDisk, err := os.ReadFile(userMCPConfigPath(s))
	if err != nil {
		t.Fatalf("读取用户 servers.json 失败: %v", err)
	}
	diskStr := string(rawDisk)
	if strings.Contains(diskStr, secretToken) {
		t.Fatalf("用户级 servers.json 绝不允许以明文落盘机密，磁盘内容=%s", diskStr)
	}
	if !strings.Contains(diskStr, "plume-sealed:v1:") {
		t.Fatalf("用户级 servers.json 必须包含 Vault 密文前缀 plume-sealed:v1:，磁盘内容=%s", diskStr)
	}

	// 验证读出解密后：底层配置拿得到明文以供连接池与 BuildVarView，但前端 ConnectorItem.Config 已剥离敏感值。
	userCfg, projSrvs, extSrvs := loadMCPConfigs(s)
	if len(userCfg.Servers) != 1 || userCfg.Servers[0].Headers["Authorization"] != "Bearer "+secretToken {
		t.Fatalf("readUserMCPConfig 应经 OpenServers 还原明文供运行时使用，实际=%+v", userCfg.Servers)
	}
	items := buildConnectorItems(s, s.RT.Ext.ExtBundle, userCfg, projSrvs, extSrvs)
	if len(items) != 1 {
		t.Fatalf("期望 1 条连接器视图，实际=%d", len(items))
	}
	if got := items[0].Config.Headers["Authorization"]; got != "" {
		t.Fatalf("传给前端的 ConnectorItem.Config 必须剥离敏感请求头明文，实际=%q", got)
	}
	if got := items[0].Config.Headers["X-Client-Name"]; got != "plume-desktop" {
		t.Fatalf("非敏感请求头应原样保留，实际=%q", got)
	}
	var authView *mcp.VarView
	for i := range items[0].Vars {
		if items[0].Vars[i].Name == "Authorization" {
			authView = &items[0].Vars[i]
		}
	}
	if authView == nil || !authView.Secret || !authView.Filled || authView.Value != "" {
		t.Fatalf("Authorization VarView 应为 Secret+Filled 且不回传明文，实际=%+v", authView)
	}

	// 验证项目级 .mcp.json 拒绝明文机密，允许 ${VAR} 占位符。
	if err := saveMCPServerDraft(s, projDir, store.ScopeProject, "", draft); err == nil {
		t.Fatalf("项目级 .mcp.json 写入明文 Authorization 必须报错拦截")
	} else if !strings.Contains(err.Error(), "${VAR}") {
		t.Fatalf("错误提示应引导用户改用 ${VAR} 占位符或用户级加密连接器，实际=%v", err)
	}

	safeProjDraft := mcp.ServerDraft{
		Name:      "proj-safe",
		Transport: mcp.TransportHTTP,
		URL:       "https://api.example.com/mcp",
		Vars: []mcp.VarDraft{
			{Name: "Authorization", Value: strPtr("Bearer ${API_TOKEN}")},
		},
	}
	if err := saveMCPServerDraft(s, projDir, store.ScopeProject, "", safeProjDraft); err != nil {
		t.Fatalf("使用 ${API_TOKEN} 占位符保存项目级连接器应成功，实际=%v", err)
	}
}

type fakeSummaryModel struct {
	mu      sync.Mutex
	calls   int
	reply   string
	stopped string
}

func (m *fakeSummaryModel) Stream(_ context.Context, _ []llm.Message, _ func(string)) (llm.Message, error) {
	m.mu.Lock()
	m.calls++
	reply, reason := m.reply, m.stopped
	m.mu.Unlock()
	if reason == "" {
		reason = llm.StopDone
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: reply}},
		StopReason: reason,
	}, nil
}

// TestWave4B_WebFetchBlockPrivateAndIdleSummarizerWired 验证 Core P0-3（SSRF 默认拦截）与 Core P1-2（IdleSummarizer 生产接线）。
func TestWave4B_WebFetchBlockPrivateAndIdleSummarizerWired(t *testing.T) {
	dataDir := t.TempDir()
	projDir := t.TempDir()
	st, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	fakeModel := &fakeSummaryModel{reply: "- 本项目使用 Go 1.27，CI 通过 make check 验证。"}
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir, Store: st})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	s := &state.App{
		RT:      rt,
		DataDir: dataDir,
		Models: []state.ComposerModel{
			{Id: "test/mini", ProviderID: "test", ModelID: "mini", Name: "Mini"},
		},
	}
	s.Prefs.Model = "test/mini"
	th := &Host{
		TurnOps: TurnOps{
			CreateTurnModel: func(state.ComposerModel) agent.Model { return fakeModel },
		},
	}

	InitExtensionsRuntime(s, th, nil)
	defer CloseExtensionsRuntime(s)

	b := s.RT.Ext.ExtBundle
	if b == nil || b.Fetcher == nil || b.IdleSummarizer == nil {
		t.Fatalf("ExtBundle/Fetcher/IdleSummarizer 未初始化")
	}

	// 1. 验证 Core P0-3：web_fetch 生产默认拦截私网/回环地址（SSRF 防护）。
	if _, err := b.Fetcher.Fetch(context.Background(), websearch.FetchRequest{URL: "http://127.0.0.1:9/admin"}); err == nil {
		t.Fatalf("InitExtensionsRuntime 必须默认开启 WebFetchBlockPrivate 拦截 127.0.0.1")
	}

	// 2. 验证 Core P1-2：IdleSummarizer 已接入真实 storeSessionSource 与 appMemorySummarizer。
	if err := b.Memory.SaveSettings(memory.Settings{
		UserEnabled:          true,
		ProjectEnabled:       true,
		AutoSummarizeEnabled: true,
	}); err != nil {
		t.Fatalf("开启自动总结开关失败: %v", err)
	}
	sess, err := st.CreateInProject(context.Background(), "p1", projDir)
	if err != nil {
		t.Fatalf("创建测试会话失败: %v", err)
	}
	// 写入已结束的对话记录，时间回拨到 15 小时前以落入 12h-30d 总结窗口。
	endedAt := time.Now().Add(-15 * time.Hour)
	if err := st.Append(context.Background(), sess.ID, llm.Message{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: "记住本项目使用 make check 做提交前门禁。"}},
		Timestamp: endedAt.UnixMilli(),
	}); err != nil {
		t.Fatalf("写入用户消息失败: %v", err)
	}
	if err := st.Append(context.Background(), sess.ID, llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "好的，已了解本项目使用 make check。"}},
		StopReason: llm.StopDone,
		Timestamp:  endedAt.Add(time.Second).UnixMilli(),
	}); err != nil {
		t.Fatalf("写入助手消息失败: %v", err)
	}

	src := newStoreSessionSource(s.RT)
	ended, err := src.ListEndedSessions(context.Background())
	if err != nil || len(ended) != 1 || ended[0].ID != sess.ID || len(ended[0].Messages) != 2 {
		t.Fatalf("storeSessionSource 未正确列出已结束会话: err=%v ended=%+v", err, ended)
	}

	sum := newAppMemorySummarizer(s, th)
	res, err := sum.Summarize(context.Background(), memory.SummarizeRequest{
		CanonicalProject: projDir,
		Transcripts:      "用户：记住使用 make check",
	})
	if err != nil || res.Incomplete || res.Truncated || !strings.Contains(res.Content, "make check") {
		t.Fatalf("appMemorySummarizer 调用失败: err=%v res=%+v", err, res)
	}

	// 无可用模型时安全返回 Incomplete 且不报错。
	noModelApp := &state.App{DataDir: dataDir}
	resEmpty, errEmpty := newAppMemorySummarizer(noModelApp, nil).Summarize(context.Background(), memory.SummarizeRequest{Transcripts: "hello"})
	if errEmpty != nil || !resEmpty.Incomplete {
		t.Fatalf("无可用模型时应安全返回 Incomplete 且 err==nil，实际 err=%v res=%+v", errEmpty, resEmpty)
	}

	// 3. 验证 OnMemoryUpdated 回调写入最近会话轻提示并同步刷新独立会话窗。
	rt.BindDispatch(func(fn func()) { fn() })
	popWin := &stubPopoutWin{}
	s.Panels.SessionWindows = map[string]*state.SessionPopoutWindow{
		sess.ID: {SessionID: sess.ID, Win: popWin},
	}
	applyMemoryUpdateNotice(s, memory.UpdateNotice{
		LatestSessionID: sess.ID,
		SummaryPath:     filepath.Join(dataDir, "MEMORY.md"),
		SummarizedCount: 1,
		WrittenAt:       time.Now(),
	})
	hint, ok := s.AgentRuntime.MemoryPreview.SessionHint(sess.ID)
	if !ok || hint.FileName != "MEMORY.md" || hint.SummarizedCount != 1 {
		t.Fatalf("OnMemoryUpdated 应将轻提示挂到最近会话：ok=%v hint=%+v", ok, hint)
	}
	if popWin.updates.Load() == 0 {
		t.Fatal("OnMemoryUpdated 应同步调用 NotifyPopoutWindows 刷新独立会话窗")
	}
}

type stubPopoutWin struct {
	updates atomic.Int32
}

func (*stubPopoutWin) Focus()              {}
func (*stubPopoutWin) IsFocused() bool     { return false }
func (*stubPopoutWin) Close()              {}
func (*stubPopoutWin) SetAlwaysOnTop(bool) {}
func (w *stubPopoutWin) Update(fn func()) {
	w.updates.Add(1)
	if fn != nil {
		fn()
	}
}
func (*stubPopoutWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (*stubPopoutWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (*stubPopoutWin) OnClosed(func()) func()                { return func() {} }

// TestWave4B_MCPElicitationFIFOQueueAndCancelByToken 验证 Core P0-11：
// 并发 Elicitation 请求严格 FIFO 排队绝不覆写，且 ctx.Done 经 CancelByToken 精准取消。
func TestWave4B_MCPElicitationFIFOQueueAndCancelByToken(t *testing.T) {
	uiCh := make(chan func(), 32)
	doneLoop := make(chan struct{})
	go func() {
		defer close(doneLoop)
		for fn := range uiCh {
			fn()
		}
	}()
	defer func() {
		close(uiCh)
		<-doneLoop
	}()

	s := &state.App{RT: &state.Runtime{}}
	s.RT.BindDispatch(func(fn func()) { uiCh <- fn })

	req1 := mcp.ElicitContext{
		ServerID:   "srv-1",
		ServerName: "Server One",
		SessionID:  "sess-1",
		Request: content.FormRequest{
			Message: "请输入第一条参数",
			Fields:  []content.FormField{{Name: "k1", Label: "K1", Type: "string", Required: true}},
		},
	}
	req2 := mcp.ElicitContext{
		ServerID:   "srv-2",
		ServerName: "Server Two",
		SessionID:  "sess-2",
		Request: content.FormRequest{
			Message: "请输入第二条参数",
			Fields:  []content.FormField{{Name: "k2", Label: "K2", Type: "string", Required: true}},
		},
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	ctx2, cancel2 := context.WithCancel(context.Background())

	res1Ch := make(chan mcp.ElicitAnswer, 1)
	err2Ch := make(chan error, 1)
	go func() {
		ans, _ := handleMCPElicitation(s, ctx1, req1)
		res1Ch <- ans
	}()

	// 等待 req1 成为 Active。
	waitUI := func(cond func() bool) {
		deadline := time.After(2 * time.Second)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			okCh := make(chan bool, 1)
			s.RT.Dispatch(func() { okCh <- cond() })
			if <-okCh {
				return
			}
			select {
			case <-tick.C:
			case <-deadline:
				t.Fatalf("等待 Elicitation 状态条件超时")
			}
		}
	}
	waitUI(func() bool {
		return s.AgentRuntime.Elicitation.Active != nil && s.AgentRuntime.Elicitation.Active.ServerID == "srv-1"
	})

	// 并发发起 req2：必须进入 FIFO 队列而非覆写 req1。
	go func() {
		_, err := handleMCPElicitation(s, ctx2, req2)
		err2Ch <- err
	}()
	waitUI(func() bool { return s.AgentRuntime.Elicitation.QueueLen() == 1 })

	// 取消 req2 的 ctx：仅精准取消队列中的 req2，不得影响活跃的 req1。
	cancel2()
	select {
	case err := <-err2Ch:
		if err == nil {
			t.Fatalf("取消 ctx2 后 req2 应返回 context.Canceled")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("等待 req2 取消返回超时")
	}
	waitUI(func() bool {
		return s.AgentRuntime.Elicitation.QueueLen() == 0 &&
			s.AgentRuntime.Elicitation.Active != nil &&
			s.AgentRuntime.Elicitation.Active.ServerID == "srv-1"
	})

	// 提交 req1：应正常唤醒第一个协程并返回 ElicitAccept。
	s.RT.Dispatch(func() {
		s.AgentRuntime.Elicitation.SetTextDraft("k1", "val1")
		ans, ok := s.AgentRuntime.Elicitation.TryAccept()
		if !ok {
			t.Errorf("req1 TryAccept 失败")
			return
		}
		_ = s.AgentRuntime.Elicitation.OnResolve(ans)
		s.AgentRuntime.Elicitation.Close()
	})
	select {
	case ans := <-res1Ch:
		if ans.Action != mcp.ElicitAccept || ans.Content["k1"] != "val1" {
			t.Fatalf("req1 应收到 accept 决议，实际=%+v", ans)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("等待 req1 决议超时")
	}
}

// TestWave4B_ExtensionsHubCacheMagpieCountAndMemoryLimit 验证 UI P1-2（2s TTL 缓存）、UI P1-10（Magpie 技能统计与根目录）与 UI P1-11（512KiB 记忆截断）。
func TestWave4B_ExtensionsHubCacheMagpieCountAndMemoryLimit(t *testing.T) {
	dataDir := t.TempDir()
	projDir := t.TempDir()
	magpieSkillDir := filepath.Join(dataDir, "magpie", "skills", "magpie-demo")
	if err := os.MkdirAll(magpieSkillDir, 0o755); err != nil {
		t.Fatalf("mkdir magpie skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(magpieSkillDir, "SKILL.md"), []byte("---\nname: magpie-demo\ndescription: Magpie 托管技能\n---\nbody\n"), 0o600); err != nil {
		t.Fatalf("write magpie skill: %v", err)
	}

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	s := &state.App{RT: rt, DataDir: dataDir}
	th := &Host{}
	InitExtensionsRuntime(s, th, nil)
	defer CloseExtensionsRuntime(s)

	// 1. 首次加载：应准确统计 SkillScopeMagpie 数量并取 b.MagpieRoot，并回写强类型 th.extHubCache。
	snap1 := loadExtensionsHubSnapshot(s, th, projDir)
	if snap1.magpieSum.SkillCount != 1 {
		t.Fatalf("期望 Magpie SkillCount=1，实际=%d", snap1.magpieSum.SkillCount)
	}
	if snap1.magpieSum.RootDir != s.RT.Ext.ExtBundle.MagpieRoot {
		t.Fatalf("期望 Magpie RootDir=%q，实际=%q", s.RT.Ext.ExtBundle.MagpieRoot, snap1.magpieSum.RootDir)
	}
	if th.extHubCache != snap1 || snap1.cacheGen != s.AgentRuntime.ExtHubCacheGen {
		t.Fatalf("首次加载应写入 th.extHubCache 并对齐 ExtHubCacheGen=%d，实际 gen=%d", s.AgentRuntime.ExtHubCacheGen, snap1.cacheGen)
	}

	// 2. 在 2s TTL 内往磁盘新增第二个 Magpie 技能：未标脏前必须命中缓存不重扫磁盘。
	magpieSkill2 := filepath.Join(dataDir, "magpie", "skills", "magpie-demo-2")
	_ = os.MkdirAll(magpieSkill2, 0o755)
	_ = os.WriteFile(filepath.Join(magpieSkill2, "SKILL.md"), []byte("---\nname: magpie-demo-2\ndescription: 第二个\n---\nbody\n"), 0o600)
	snapCached := loadExtensionsHubSnapshot(s, th, projDir)
	if snapCached != snap1 || snapCached.magpieSum.SkillCount != 1 {
		t.Fatalf("2s TTL 内应命中缓存避免每帧扫盘，实际 SkillCount=%d", snapCached.magpieSum.SkillCount)
	}

	// 标脏递增 ExtHubCacheGen 后立刻重新扫盘得到 2 个 Magpie 技能。
	InvalidateExtensionsHubCache(s)
	snapFresh := loadExtensionsHubSnapshot(s, th, projDir)
	if snapFresh == snap1 || snapFresh.magpieSum.SkillCount != 2 || snapFresh.cacheGen != s.AgentRuntime.ExtHubCacheGen {
		t.Fatalf("InvalidateExtensionsHubCache 后应刷新为 2 且对齐 ExtHubCacheGen=%d，实际 count=%d gen=%d",
			s.AgentRuntime.ExtHubCacheGen, snapFresh.magpieSum.SkillCount, snapFresh.cacheGen)
	}

	// 3. 验证 OpenMemoryFilePreview 对超过 512KiB 的大文件进行有界截断并标明截断。
	bigPath := filepath.Join(dataDir, "huge-memory.md")
	bigContent := strings.Repeat("这是一条长记忆条目。\n", 30000) // > 600 KiB
	if err := os.WriteFile(bigPath, []byte(bigContent), 0o600); err != nil {
		t.Fatalf("写入大记忆文件失败: %v", err)
	}
	overlaySig := s.Signals.Signal(kit.DomainOverlays)
	pluginsSig := s.Signals.Signal(kit.DomainPlugins)
	beforeOverlay := overlaySig.Peek()
	OpenMemoryFilePreview(s, bigPath, "超大记忆")
	if !s.AgentRuntime.MemoryPreview.Open || overlaySig.Peek() <= beforeOverlay {
		t.Fatalf("OpenMemoryFilePreview 应打开弹窗并通知 DomainOverlays: open=%v rev=%d->%d", s.AgentRuntime.MemoryPreview.Open, beforeOverlay, overlaySig.Peek())
	}
	beforeHookModal := overlaySig.Peek()
	OpenHookRunsModal(s, "s-demo")
	if !s.AgentRuntime.HookRunsModal.Open || overlaySig.Peek() <= beforeHookModal {
		t.Fatalf("OpenHookRunsModal 应打开弹窗并通知 DomainOverlays: open=%v rev=%d->%d", s.AgentRuntime.HookRunsModal.Open, beforeHookModal, overlaySig.Peek())
	}
	mktDeps := marketOpsDeps(s, nil)
	if mktDeps.SyncHubState == nil {
		t.Fatal("marketOpsDeps 必须注入 SyncHubState 以驱动 Retained Mode 插件市场刷新")
	}
	beforePlugins := pluginsSig.Peek()
	mktDeps.SyncHubState()
	if pluginsSig.Peek() <= beforePlugins {
		t.Fatalf("marketOpsDeps.SyncHubState 应推进 DomainPlugins 修订号: %d->%d", beforePlugins, pluginsSig.Peek())
	}
	if !strings.Contains(s.AgentRuntime.MemoryPreview.Content, "已截断") {
		t.Fatalf("超过 512KiB 的记忆预览必须包含截断提示")
	}
	if int64(len(s.AgentRuntime.MemoryPreview.Content)) > maxMemoryPreviewBytes+512 {
		t.Fatalf("截断后预览长度超限: %d", len(s.AgentRuntime.MemoryPreview.Content))
	}

	// 4. 验证 OAuth 登出异步非阻塞与防重入。
	s.AgentRuntime.ExtensionsHub.SetOAuthInFlight("srv-busy", true)
	if err := triggerMCPOAuthLogin(s, s.RT.Ext.ExtBundle, "srv-busy", func() {}); err != nil {
		t.Fatalf("OAuth 登录进行中重入应静默跳过而非报错，实际=%v", err)
	}
	if err := triggerMCPOAuthLogout(s, s.RT.Ext.ExtBundle, "srv-busy", func() {}); err != nil {
		t.Fatalf("OAuth 登出进行中重入应静默跳过而非报错，实际=%v", err)
	}
	s.AgentRuntime.ExtensionsHub.SetOAuthInFlight("srv-busy", false)

	// 验证 OAuth 登出确实异步执行并在收尾清零 OAuthInFlight（以一个已保存的远程连接器触发）。
	remoteCfg := store.ConfigFile{
		Servers: []store.ServerConfig{{
			ID:        "srv-oauth-demo",
			Name:      "OAuth Demo",
			Transport: mcp.TransportHTTP,
			URL:       "https://oauth.example.com/mcp",
			Enabled:   true,
		}},
	}
	if err := writeUserMCPConfig(s, userMCPConfigPath(s), remoteCfg); err != nil {
		t.Fatalf("写入远程测试连接器失败: %v", err)
	}
	doneLogout := make(chan struct{})
	s.RT.BindDispatch(func(fn func()) {
		fn()
		if !s.AgentRuntime.ExtensionsHub.IsOAuthInFlight("srv-oauth-demo") {
			select {
			case <-doneLogout:
			default:
				close(doneLogout)
			}
		}
	})
	if err := triggerMCPOAuthLogout(s, s.RT.Ext.ExtBundle, "srv-oauth-demo", func() {}); err != nil {
		t.Fatalf("异步触发 OAuth 登出失败: %v", err)
	}
	select {
	case <-doneLogout:
	case <-time.After(3 * time.Second):
		t.Fatalf("等待异步 OAuth 登出结束超时")
	}
	var rawCheck map[string]any
	bRaw, _ := os.ReadFile(userMCPConfigPath(s))
	_ = json.Unmarshal(bRaw, &rawCheck)
}

// TestWave6_ArchiveSessionAsyncHookDoesNotBlockUI 验证 UI P1-1（先红后绿）：
// 1. 归档会话时主线程同步完成 cwd 快照、Wakeups/Elicitation 清理，并在 < 50ms 内即刻返回，绝不被慢 SessionEnd 钩子冻结；
// 2. SessionEnd(archived) 钩子与 LSP/MCP 会话清理在受 LifeCtx 管理的后台协程中异步完成；
// 3. LifeCtx 取消时正在执行的慢归档钩子可被及时中断回收。
func TestWave6_ArchiveSessionAsyncHookDoesNotBlockUI(t *testing.T) {
	dataDir := t.TempDir()
	projDir := t.TempDir()
	lifeCtx, lifeCancel := context.WithCancel(context.Background())

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	rt.LifeCtx = lifeCtx
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	s := &state.App{
		RT:        rt,
		DataDir:   dataDir,
		CurrentID: "s-arch-slow",
	}
	InitJobsRuntime(s, nil, nil, nil)
	InitExtensionsRuntime(s, nil, nil)
	defer func() {
		lifeCancel()
		s.RT.WaitTurns()
		CloseExtensionsRuntime(s)
		CloseJobsRuntime(s)
	}()

	if err := s.RT.Ext.ExtBundle.HooksStore.SaveUserHooks(hooks.HookSet{
		Events: map[hooks.Event][]hooks.MatcherGroup{
			hooks.EventSessionEnd: {{
				Hooks: []hooks.HookDefinition{{Type: "command", Command: "sleep 0.4"}},
			}},
		},
	}); err != nil {
		t.Fatalf("save slow SessionEnd hook: %v", err)
	}
	s.RT.Ext.ExtBundle.OnSessionWorkspaceChanged("s-arch-slow", projDir)
	if s.RT.Ext.ExtBundle.LSP.SessionCount(projDir) != 1 {
		t.Fatalf("前置应绑定 LSP 工作区会话")
	}
	if _, _, err := s.RT.Ext.Wakeups.ScheduleWakeup("s-arch-slow", "call-slow-1", 120, "归档前唤醒", "检查"); err != nil {
		t.Fatalf("schedule wakeup: %v", err)
	}
	s.AgentRuntime.Elicitation.Enqueue(mcp.ElicitContext{
		ServerID:   "srv-arch",
		ServerName: "ArchMCP",
		SessionID:  "s-arch-slow",
		Request:    content.FormRequest{Message: "归档前请求"},
	}, func(mcp.ElicitAnswer) error { return nil })

	// 1. 主线程调用 OnSessionArchivedRuntime 必须在 < 50ms 返回（旧同步实现会被 400ms 钩子阻塞）。
	start := time.Now()
	OnSessionArchivedRuntime(s, "s-arch-slow")
	elapsed := time.Since(start)
	if elapsed >= 50*time.Millisecond {
		t.Fatalf("归档会话触发慢 SessionEnd 钩子阻塞了 UI 主线程：elapsed=%v（要求 < 50ms）", elapsed)
	}
	if rem := s.RT.Ext.Wakeups.List("s-arch-slow"); len(rem) != 0 {
		t.Fatalf("归档返回瞬间应已同步取消 Wakeups，剩余=%d", len(rem))
	}
	if s.AgentRuntime.Elicitation.Active != nil {
		t.Fatalf("归档返回瞬间应已同步取消待答 Elicitation")
	}

	// 2. 等待后台异步完成 SessionEnd(archived) 钩子与 LSP 会话解绑（无 time.Sleep，使用 Ticker 轮询）。
	waitCond := func(what string, cond func() bool) {
		t.Helper()
		if cond() {
			return
		}
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case <-ticker.C:
				if cond() {
					return
				}
			case <-deadline:
				t.Fatalf("等待 %s 超时", what)
			}
		}
	}
	waitCond("后台异步完成 SessionEnd(archived) 钩子与 LSP 解绑", func() bool {
		if s.RT.Ext.ExtBundle.LSP.SessionCount(projDir) != 0 {
			return false
		}
		for _, rec := range s.RT.Ext.ExtBundle.Hooks.Records().RecentBySession("s-arch-slow") {
			if rec.Event == hooks.EventSessionEnd {
				return true
			}
		}
		return false
	})

	// 3. 验证 LifeCtx 取消时能及时中断更慢的 5s 归档钩子并快速收敛 TurnWG。
	if err := s.RT.Ext.ExtBundle.HooksStore.SaveUserHooks(hooks.HookSet{
		Events: map[hooks.Event][]hooks.MatcherGroup{
			hooks.EventSessionEnd: {{
				Hooks: []hooks.HookDefinition{{Type: "command", Command: "sleep 5"}},
			}},
		},
	}); err != nil {
		t.Fatalf("save 5s SessionEnd hook: %v", err)
	}
	s.RT.Ext.ExtBundle.OnSessionWorkspaceChanged("s-arch-cancel", projDir)
	startCancel := time.Now()
	OnSessionArchivedRuntime(s, "s-arch-cancel")
	if el := time.Since(startCancel); el >= 50*time.Millisecond {
		t.Fatalf("5s 慢钩子归档阻塞了主线程：elapsed=%v", el)
	}
	lifeCancel()
	wgDone := make(chan struct{})
	go func() {
		s.RT.WaitTurns()
		close(wgDone)
	}()
	select {
	case <-wgDone:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("LifeCtx 取消后归档后台协程未在预期时间内收敛")
	}
}
