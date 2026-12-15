// browser_test.go 覆盖 P9-01 浏览器纯领域核心全部硬规则：协议拦截、本地 .html 防穿越与敏感路径、
// 20 页上限与同页去重、3 会话+轮次保活 LRU、登录/验证墙、5 工具审批与短路/遮挡/分页/元素上限及免审批截图。
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/plugin/harness"
)

type fakePage struct {
	mu           sync.Mutex
	url          string
	title        string
	loading      bool
	agentMode    bool
	closed       bool
	fullText     string
	selectorText map[string]string
	elements     []InteractiveElement
	wallSignals  WallSignals
	viewport     ViewportSpec
	actFn        func(req ActRequest) (ActOutcome, error)
	shotPNG      []byte
	acts         []ActRequest
}

func (p *fakePage) Load(_ context.Context, target ResolvedTarget) error {
	p.mu.Lock()
	p.url = target.URL
	if p.title == "" {
		p.title = target.DisplayLabel
	}
	p.mu.Unlock()
	return nil
}

func (p *fakePage) URL() string          { p.mu.Lock(); defer p.mu.Unlock(); return p.url }
func (p *fakePage) Title() string        { p.mu.Lock(); defer p.mu.Unlock(); return p.title }
func (p *fakePage) IsLoading() bool      { p.mu.Lock(); defer p.mu.Unlock(); return p.loading }
func (p *fakePage) CanGoBack() bool      { return false }
func (p *fakePage) CanGoForward() bool   { return false }
func (p *fakePage) SetAgentMode(on bool) { p.mu.Lock(); p.agentMode = on; p.mu.Unlock() }

func (p *fakePage) ReadSnapshot(_ context.Context, req PageReadRequest) (PageSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	raw := p.fullText
	fallback := false
	if req.Selector != "" {
		if t, ok := p.selectorText[req.Selector]; ok {
			raw = t
		} else {
			fallback = true
		}
	}
	chunk, total, next := PaginateText(raw, req.Offset, req.MaxChars)
	return PageSnapshot{
		URL:              p.url,
		Title:            p.title,
		Text:             chunk,
		TotalChars:       total,
		Offset:           req.Offset,
		NextOffset:       next,
		FallbackFullPage: fallback,
		ViewportWidth:    p.viewport.Width,
		ViewportHeight:   p.viewport.Height,
		Elements:         append([]InteractiveElement(nil), p.elements...),
		WallSignals:      p.wallSignals,
	}, nil
}

func (p *fakePage) Act(_ context.Context, req ActRequest) (ActOutcome, error) {
	p.mu.Lock()
	p.acts = append(p.acts, req)
	fn := p.actFn
	p.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return ActOutcome{OK: true, Message: req.Action + " ok"}, nil
}

func (p *fakePage) SetViewport(_ context.Context, vp ViewportSpec) error {
	p.mu.Lock()
	p.viewport = vp
	p.mu.Unlock()
	return nil
}

func (p *fakePage) Screenshot(_ context.Context) (ScreenshotResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pngBytes := p.shotPNG
	if len(pngBytes) == 0 {
		pngBytes = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	}
	return ScreenshotResult{PNG: pngBytes, Width: 800, Height: 600, URL: p.url, Title: p.title}, nil
}

func (p *fakePage) Close() { p.mu.Lock(); p.closed = true; p.mu.Unlock() }

type fakeDriver struct {
	mu      sync.Mutex
	created int
	pages   map[string]*fakePage
	factory func(tabID string, target ResolvedTarget) *fakePage
}

func newFakeDriver() *fakeDriver {
	return &fakeDriver{pages: map[string]*fakePage{}}
}

func (d *fakeDriver) NewPage(_ context.Context, _, tabID string, target ResolvedTarget) (PageHandle, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.created++
	var p *fakePage
	if d.factory != nil {
		p = d.factory(tabID, target)
	} else {
		p = &fakePage{url: target.URL, title: target.DisplayLabel, fullText: "page body for " + target.URL}
	}
	d.pages[tabID] = p
	return p, nil
}

func TestPolicySchemesAndLocalHTML(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	cwd := filepath.Join(home, "work")
	dataDir := filepath.Join(tmp, "plume-data")
	kubeDir := filepath.Join(home, ".kube")
	gcloudDir := filepath.Join(home, ".config", "gcloud")
	chromeDir := filepath.Join(home, "Library", "Application Support", "Google", "Chrome")
	for _, dir := range []string{home, cwd, dataDir, filepath.Join(home, ".ssh"), kubeDir, gcloudDir, chromeDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	okHTML := filepath.Join(cwd, "demo.html")
	if err := os.WriteFile(okHTML, []byte("<h1>hi</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideHTML := filepath.Join(home, "notes.html")
	if err := os.WriteFile(outsideHTML, []byte("<h1>outside</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	sshHTML := filepath.Join(home, ".ssh", "leak.html")
	if err := os.WriteFile(sshHTML, []byte("<h1>secret</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	kubeHTML := filepath.Join(kubeDir, "cfg.html")
	if err := os.WriteFile(kubeHTML, []byte("<h1>kube</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	gcloudHTML := filepath.Join(gcloudDir, "tok.html")
	if err := os.WriteFile(gcloudHTML, []byte("<h1>gcloud</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	chromeHTML := filepath.Join(chromeDir, "profile.html")
	if err := os.WriteFile(chromeHTML, []byte("<h1>chrome</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataHTML := filepath.Join(dataDir, "internal.html")
	if err := os.WriteFile(dataHTML, []byte("<h1>data</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	txtFile := filepath.Join(cwd, "readme.txt")
	if err := os.WriteFile(txtFile, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := PolicyOptions{CWD: cwd, HomeDir: home, DataDir: dataDir}

	// 1. http / https 放行并生成按站点审批 Subject。
	res, err := ResolveTarget("https://Example.COM/docs?q=1", opts)
	if err != nil {
		t.Fatalf("expected https allowed, got %v", err)
	}
	if res.ApprovalSubject != "browser:site:https://example.com" {
		t.Fatalf("unexpected approval subject: %q", res.ApprovalSubject)
	}

	// 2. 非 http/https 协议必须拦截并提示交系统浏览器。
	for _, blocked := range []string{"mailto:a@b.com", "tel:+123", "javascript:alert(1)", "data:text/html,hi", "ftp://host/a", "smb://evil/share", `\\evil\share\a.html`} {
		_, bErr := ResolveTarget(blocked, opts)
		var sb *SchemeBlockedError
		if !errors.As(bErr, &sb) {
			t.Fatalf("expected SchemeBlockedError for %q, got %v", blocked, bErr)
		}
	}

	// 3. 本地单 .html 支持相对 CWD、~/、绝对路径与 file://（均需落在 CWD+ExtraRoots 边界内）。
	for _, raw := range []string{"demo.html", "./demo.html", okHTML, "file://" + okHTML, "~/work/demo.html"} {
		local, lErr := ResolveTarget(raw, opts)
		if lErr != nil {
			t.Fatalf("expected local html %q allowed, got %v", raw, lErr)
		}
		if local.Kind != TargetLocalHTML || !strings.HasPrefix(local.ApprovalSubject, "browser:file:") {
			t.Fatalf("unexpected local target for %q: %+v", raw, local)
		}
	}

	// 4. 绝对路径、file://、~/ 越出 CWD 边界同样必须被拒绝（L2-08）；加入 ExtraRoots 后仅非敏感路径放行。
	for _, escaped := range []string{outsideHTML, "file://" + outsideHTML, "~/notes.html"} {
		if _, err := ResolveTarget(escaped, opts); !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("expected ErrPathTraversal for out-of-CWD %q, got %v", escaped, err)
		}
	}
	optsWithExtra := opts
	optsWithExtra.ExtraRoots = []string{home}
	if _, err := ResolveTarget("~/notes.html", optsWithExtra); err != nil {
		t.Fatalf("expected ~/notes.html allowed when home in ExtraRoots, got %v", err)
	}

	// 5. 禁止非 .html、目录穿越与敏感目录（含 ~/.kube、~/.config/gcloud、Chrome 用户目录与 dataDir）。
	if _, err := ResolveTarget(txtFile, opts); !errors.Is(err, ErrInvalidLocalHTML) {
		t.Fatalf("expected ErrInvalidLocalHTML for txt, got %v", err)
	}
	if _, err := ResolveTarget("../work/demo.html", opts); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal, got %v", err)
	}
	for _, sens := range []string{sshHTML, kubeHTML, gcloudHTML, chromeHTML, dataHTML} {
		if _, err := ResolveTarget(sens, optsWithExtra); !errors.Is(err, ErrSensitivePath) {
			t.Fatalf("expected ErrSensitivePath for %q, got %v", sens, err)
		}
	}

	// 6. Shift 强制走系统浏览器。
	st := DefaultSettings()
	if !ShouldRouteExternalLinkInApp("https://example.com", st, false) {
		t.Fatal("expected in-app routing when DefaultOpenLinks=true")
	}
	if ShouldRouteExternalLinkInApp("https://example.com", st, true) {
		t.Fatal("Shift (forceExternal=true) must always route to system browser")
	}
}

func TestManagerTabLimitDedupAndSessionLRU(t *testing.T) {
	drv := newFakeDriver()
	mgr := NewManager(drv, NewSettingsStore(t.TempDir()))
	ctx := context.Background()

	// 同会话打开 20 个不同页成功，第 21 个报上限；打开已存在页去重复用。
	for i := 1; i <= MaxTabsPerSession; i++ {
		target, _ := ResolveTarget(fmt.Sprintf("https://site%d.example.com", i), PolicyOptions{})
		if _, _, err := mgr.OpenTab(ctx, "s1", target, true, false); err != nil {
			t.Fatalf("open tab %d failed: %v", i, err)
		}
	}
	dupTarget, _ := ResolveTarget("https://site1.example.com/", PolicyOptions{})
	if _, _, err := mgr.OpenTab(ctx, "s1", dupTarget, true, false); err != nil {
		t.Fatalf("duplicate URL should dedup instead of hitting limit: %v", err)
	}
	if got := len(mgr.ListTabs("s1")); got != MaxTabsPerSession {
		t.Fatalf("expected %d tabs after dedup, got %d", MaxTabsPerSession, got)
	}
	extraTarget, _ := ResolveTarget("https://site21.example.com", PolicyOptions{})
	if _, _, err := mgr.OpenTab(ctx, "s1", extraTarget, true, false); !errors.Is(err, ErrTabLimitReached) {
		t.Fatalf("expected ErrTabLimitReached, got %v", err)
	}

	// 3 会话 LRU + 当前轮在用浏览器会话保活。
	mgr2 := NewManager(drv, NewSettingsStore(t.TempDir()))
	mgr2.MarkTurnUsingBrowser("turn-sess")
	for _, sid := range []string{"turn-sess", "sA", "sB", "sC", "sD"} {
		u, _ := ResolveTarget("https://"+sid+".example.com", PolicyOptions{})
		if _, _, err := mgr2.OpenTab(ctx, sid, u, true, false); err != nil {
			t.Fatalf("open %s failed: %v", sid, err)
		}
	}
	warm := mgr2.WarmSessionIDs()
	wantWarm := []string{"sB", "sC", "sD", "turn-sess"}
	if !slices.Equal(warm, wantWarm) {
		t.Fatalf("expected warm sessions %v (3 recent + active turn), got %v", wantWarm, warm)
	}
	// sA 已卸载，回去访问自动重载。
	tabsA := mgr2.ListTabs("sA")
	if len(tabsA) != 1 || tabsA[0].Loaded {
		t.Fatalf("expected sA tab unloaded, got %+v", tabsA)
	}
	info, _, err := mgr2.ResolveHandle(ctx, "sA", tabsA[0].ID, false)
	if err != nil || !info.Loaded {
		t.Fatalf("expected sA tab reloaded on return, info=%+v err=%v", info, err)
	}
	// 轮次结束后解除保活，超出 3 个自动回收。
	mgr2.OnTurnFinished("turn-sess")
	if got := len(mgr2.WarmSessionIDs()); got != MaxWarmSessions {
		t.Fatalf("expected %d warm sessions after turn finish, got %d (%v)", MaxWarmSessions, got, mgr2.WarmSessionIDs())
	}
}

func TestWallDetectionSignInAndVerification(t *testing.T) {
	// 1. 同源 iframe 内可见密码框触发 sign-in 墙。
	res := DetectWall(WallSignals{
		Inputs: []WallInputSignal{{Type: "password", Visible: true, InSameOrigin: true}},
	})
	if res.Wall != WallSignIn || !strings.Contains(res.Hint, "ask_user") {
		t.Fatalf("expected sign-in wall with ask_user hint, got %+v", res)
	}

	// 2. OTP 验证码输入框触发 sign-in 墙；不可见密码框不误报。
	if w := DetectWall(WallSignals{Inputs: []WallInputSignal{{Type: "password", Visible: false}}}); w.Wall != WallNone {
		t.Fatalf("hidden password must not trigger wall, got %+v", w)
	}
	if w := DetectWall(WallSignals{Inputs: []WallInputSignal{{Type: "text", Autocomplete: "one-time-code", Visible: true}}}); w.Wall != WallSignIn {
		t.Fatalf("visible OTP input should trigger sign-in wall, got %+v", w)
	}

	// 3. 验证墙命中 6 类厂商，且排除 reCAPTCHA v3 徽章与隐藏挂件。
	if w := DetectWall(WallSignals{
		Widgets: []WallWidgetSignal{
			{ClassName: "grecaptcha-badge", Src: "https://www.google.com/recaptcha/api2/anchor?size=invisible", Visible: true, Width: 70, Height: 60},
			{ClassName: "cf-turnstile", Src: "https://challenges.cloudflare.com/turnstile", Visible: false, Width: 300, Height: 65},
		},
	}); w.Wall != WallNone {
		t.Fatalf("v3 badge and hidden widgets must be ignored, got %+v", w)
	}
	for _, wSig := range []WallWidgetSignal{
		{Src: "https://www.google.com/recaptcha/api2/bframe", Visible: true, Width: 300, Height: 400},
		{Src: "https://hcaptcha.com/1/api.js", ClassName: "h-captcha", Visible: true, Width: 300, Height: 80},
		{Src: "https://challenges.cloudflare.com/turnstile/v0", Visible: true, Width: 300, Height: 65},
		{ClassName: "geetest_holder", Visible: true, Width: 300, Height: 50},
		{ID: "aliyun-captcha", ClassName: "nc-container", Visible: true, Width: 300, Height: 40},
		{Src: "https://tcaptcha.qq.com/cap", Visible: true, Width: 300, Height: 300},
	} {
		got := DetectWall(WallSignals{Widgets: []WallWidgetSignal{wSig}})
		if got.Wall != WallVerification || !strings.Contains(got.Hint, "ask_user") {
			t.Fatalf("expected verification wall for %+v, got %+v", wSig, got)
		}
	}
}

func TestBrowserToolsApprovalShortCircuitPaginationAndScreenshot(t *testing.T) {
	tmp := t.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(tmp, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	drv := newFakeDriver()
	var bigElems []InteractiveElement
	for i := 0; i < 150; i++ {
		bigElems = append(bigElems, InteractiveElement{Index: i, Tag: "button", Selector: fmt.Sprintf("#btn-%d", i)})
	}
	drv.factory = func(_ string, target ResolvedTarget) *fakePage {
		return &fakePage{
			url:          target.URL,
			title:        "Demo Site",
			fullText:     strings.Repeat("A", 12000),
			selectorText: map[string]string{"#main": "scoped text"},
			elements:     bigElems,
			actFn: func(req ActRequest) (ActOutcome, error) {
				if req.Action == "click" && req.Selector == "#covered" {
					return ActOutcome{OK: false, Occluded: true, OccludedBy: "div.modal-mask", OccludedSelector: ".modal-mask"}, nil
				}
				return ActOutcome{OK: true, Message: req.Action + " ok"}, nil
			},
		}
	}

	mgr := NewManager(drv, NewSettingsStore(tmp))
	mgr.stableWaitFn = func(ctx context.Context, h PageHandle, _ time.Duration) (PageSnapshot, error) {
		return h.ReadSnapshot(ctx, PageReadRequest{MaxChars: DefaultReadChars})
	}
	tools, sc := NewTools(mgr, ToolOptions{DataDir: tmp})
	reg := agent.NewRegistry()
	for _, tl := range tools {
		reg.RegisterPluginTool(PluginID, tl)
	}
	reg.RegisterPluginHook(PluginID, NewBatchResetHook(sc))
	reg.SetPluginEnabled(PluginID, true)
	ag := agent.NewKernel(store, reg)
	always := agent.NewAlwaysAllowStore(tmp)
	ag.SetAlwaysAllowStore(always)

	var approveCalls atomic.Int32
	step := 0
	var toolResults [][]llm.Content
	model := fakeStepModel(func(_ []llm.Message) llm.Message {
		step++
		switch step {
		case 1:
			// 第 1 步：打开页面（触发审批并选 AlwaysAllow）。
			return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{
				{Type: "tool_use", ID: "c1", Name: ToolOpen, Input: json.RawMessage(`{"url":"https://example.com/a"}`)},
			}}
		case 2:
			// 第 2 步：再次打开同站点（免审批）+ 读分页 + 遮挡点击 + 后续非读调用短路 + 后续只读放行 + 免审批截图。
			return llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{
				{Type: "tool_use", ID: "c2", Name: ToolOpen, Input: json.RawMessage(`{"url":"https://example.com/b","newTab":true}`)},
				{Type: "tool_use", ID: "c3", Name: ToolAct, Input: json.RawMessage(`{"action":"read","selector":"#missing","offset":0,"maxChars":99999}`)},
				{Type: "tool_use", ID: "c4", Name: ToolAct, Input: json.RawMessage(`{"action":"click","selector":"#covered"}`)},
				{Type: "tool_use", ID: "c5", Name: ToolAct, Input: json.RawMessage(`{"action":"type","selector":"#input","text":"should-short-circuit"}`)},
				{Type: "tool_use", ID: "c6", Name: ToolAct, Input: json.RawMessage(`{"action":"read","offset":8000,"maxChars":8000}`)},
				{Type: "tool_use", ID: "c7", Name: ToolScreenshot, Input: json.RawMessage(`{}`)},
			}}
		default:
			return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "all done"}}}
		}
	})

	sess, err := store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = harness.NewDefaultHarness(ag).RunTurn(context.Background(), model, agent.TurnRequest{
		SessionID: sess.ID,
		Text:      "test browser",
		Scope:     workspace.Scope{CWD: tmp},
		Approver: func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
			approveCalls.Add(1)
			if req.Subject != "browser:site:https://example.com" || !req.AllowAlways {
				t.Errorf("unexpected approval req: %+v", req)
			}
			return agent.DecisionAlwaysAllow, nil
		},
	}, agent.TurnCallbacks{
		OnToolDone: func(_ llm.Content, res llm.Content) {
			if len(toolResults) == 0 {
				toolResults = append(toolResults, nil)
			}
			toolResults[0] = append(toolResults[0], res)
		},
	})
	if err != nil {
		t.Fatalf("RunTurn failed: %v", err)
	}
	if approveCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 approval for same site with AlwaysAllow, got %d", approveCalls.Load())
	}

	byID := map[string]llm.Content{}
	for _, r := range toolResults[0] {
		byID[r.ToolUseID] = r
	}
	// c1: 默认 8000 字 + nextOffset=8000 + ≤120 元素。
	var snap1 map[string]any
	_ = json.Unmarshal([]byte(byID["c1"].Result), &snap1)
	if int(snap1["nextOffset"].(float64)) != 8000 {
		t.Fatalf("expected nextOffset=8000, got %v", snap1["nextOffset"])
	}
	if gotEls := len(snap1["elements"].([]any)); gotEls != MaxInteractiveElements {
		t.Fatalf("expected elements capped at %d, got %d", MaxInteractiveElements, gotEls)
	}
	// c3: selector 失败回退整页，且 maxChars=99999 被钳位至 40000（正文 12000 一次读完无 nextOffset）。
	var snap3 map[string]any
	_ = json.Unmarshal([]byte(byID["c3"].Result), &snap3)
	if snap3["fallbackFullPage"] != true {
		t.Fatalf("expected fallbackFullPage=true, got %+v", snap3)
	}
	// c4: 点击遮挡报错。
	if !byID["c4"].IsError || !strings.Contains(byID["c4"].Result, "occluded") {
		t.Fatalf("expected occlusion error on c4, got %+v", byID["c4"])
	}
	// c5: 同回复后续非读调用被短路，底层不应执行 type。
	if !byID["c5"].IsError || !strings.Contains(byID["c5"].Result, "短路") {
		t.Fatalf("expected short-circuit on c5, got %+v", byID["c5"])
	}
	// c6: 同回复后续纯 read 放行不短路。
	if byID["c6"].IsError {
		t.Fatalf("expected read c6 NOT short-circuited, got %+v", byID["c6"])
	}
	// c7: browser_screenshot 免审批返回图片。
	if byID["c7"].IsError || len(byID["c7"].Images) != 1 {
		t.Fatalf("expected screenshot image without approval, got %+v", byID["c7"])
	}
}

type fakeStepModel func(msgs []llm.Message) llm.Message

func (f fakeStepModel) Stream(_ context.Context, msgs []llm.Message, _ func(string)) (llm.Message, error) {
	return f(msgs), nil
}

func TestSettingsStorePersistenceAndBookmarks(t *testing.T) {
	dir := t.TempDir()
	st := NewSettingsStore(dir)
	if _, err := st.AddBookmark("Plume", "https://plume.example.com"); err != nil {
		t.Fatal(err)
	}
	if !st.HasBookmark("https://plume.example.com") {
		t.Fatal("expected bookmark saved")
	}
	if _, err := st.Update(func(s *Settings) {
		s.SearchEngine = "custom"
		s.CustomSearchURL = "https://search.local/?q={query}"
		s.DefaultOpenLinks = false
	}); err != nil {
		t.Fatal(err)
	}
	reloaded := NewSettingsStore(dir)
	got := reloaded.Get()
	if got.DefaultOpenLinks || got.SearchURL("hello world") != "https://search.local/?q=hello+world" {
		t.Fatalf("unexpected reloaded settings: %+v", got)
	}
	if len(got.Bookmarks) != 1 || got.Bookmarks[0].Title != "Plume" {
		t.Fatalf("expected 1 persisted bookmark, got %+v", got.Bookmarks)
	}
	if _, err := reloaded.RemoveBookmark("https://plume.example.com"); err != nil {
		t.Fatal(err)
	}
	if reloaded.HasBookmark("https://plume.example.com") {
		t.Fatal("bookmark should be removed")
	}
	if !strings.Contains(BuiltinSkillMarkdown(), "browser_open") {
		t.Fatal("expected embedded browser skill markdown")
	}
	_ = time.Second
}

func TestActRequestJSONTagsAndDefaultBingAndMirrorNav(t *testing.T) {
	// 1. ActRequest 必须序列化为小写 JSON 键，与 preload.js 桥接契约一致。
	raw, err := json.Marshal(ActRequest{Action: "click", Selector: "#submit", Text: "go", X: 10, Y: 20, Key: "Enter"})
	if err != nil {
		t.Fatalf("marshal ActRequest: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal ActRequest: %v", err)
	}
	if m["action"] != "click" || m["selector"] != "#submit" || m["text"] != "go" || m["key"] != "Enter" {
		t.Fatalf("ActRequest JSON keys must be lowercase for preload.js, got %s", string(raw))
	}

	// 2. 默认搜索引擎为必应（Bing）。
	def := DefaultSettings()
	if def.SearchEngine != "bing" || !strings.HasPrefix(def.SearchURL("AI news"), "https://www.bing.com/search?q=") {
		t.Fatalf("expected default engine bing, got %+v url=%q", def, def.SearchURL("AI news"))
	}

	// 3. 必应官方区域镜像与 www. 切换允许，跨子域与降级仍拒绝。
	mgr := NewManager(newFakeDriver(), NewSettingsStore(t.TempDir()))
	mgr.ApproveOrigin("s1", "https://www.bing.com")
	if !mgr.IsOriginApproved("s1", "https://cn.bing.com/search?q=test") {
		t.Fatal("expected cn.bing.com mirror to be approved when www.bing.com is approved")
	}
	if ok, reason := CheckAgentNavigation("https://www.bing.com/search?q=1", "https://cn.bing.com/search?q=1", nil); !ok {
		t.Fatalf("expected www.bing.com -> cn.bing.com mirror nav allowed, got %s", reason)
	}
	if ok, reason := CheckAgentNavigation("https://en.wikipedia.org/wiki/Math", "https://en.m.wikipedia.org/wiki/Math", nil); !ok {
		t.Fatalf("expected wikipedia desktop->mobile mirror nav allowed, got %s", reason)
	}
	if ok, _ := CheckAgentNavigation("https://www.bing.com/search?q=1", "http://cn.bing.com/search?q=1", nil); ok {
		t.Fatal("https->http downgrade to mirror must be blocked")
	}
	if ok, _ := CheckAgentNavigation("https://safe.example.com/a", "https://bank.example.com/b", nil); ok {
		t.Fatal("sibling subdomain navigation must stay blocked")
	}

	// 4. WaitStable 不得把仅含初始占位 URL 标题的空快照判为稳定。
	var reads int
	base := &fakePage{
		url:   "https://en.wikipedia.org/wiki/Portal:Mathematics",
		title: "https://en.wikipedia.org",
	}
	h := &seqReadPage{
		fakePage: base,
		onRead: func() PageSnapshot {
			reads++
			if reads <= 3 {
				return PageSnapshot{URL: base.url, Title: "https://en.wikipedia.org", Text: "", TotalChars: 0}
			}
			return PageSnapshot{URL: base.url, Title: "Portal:Mathematics - Wikipedia", Text: "Mathematics news", TotalChars: 16}
		},
	}
	snap, err := mgr.WaitStable(context.Background(), h, 2*time.Second)
	if err != nil {
		t.Fatalf("WaitStable: %v", err)
	}
	if snap.TotalChars == 0 || snap.Title != "Portal:Mathematics - Wikipedia" {
		t.Fatalf("WaitStable returned premature placeholder snapshot: %+v (reads=%d)", snap, reads)
	}
}

type seqReadPage struct {
	*fakePage
	onRead func() PageSnapshot
}

func (s *seqReadPage) ReadSnapshot(_ context.Context, _ PageReadRequest) (PageSnapshot, error) {
	return s.onRead(), nil
}
