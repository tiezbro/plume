package markdown

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	uimd "plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/nativeui"
)

type toggleNativeUIPlugin struct{}

func (p *toggleNativeUIPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{
		ID:             "plume.native-ui",
		Version:        "1.0.0",
		Category:       stateplugins.CategoryExtension,
		DefaultEnabled: true,
		CanDisable:     true,
	}
}
func (p *toggleNativeUIPlugin) Activate(stateplugins.HostContext) error { return nil }
func (p *toggleNativeUIPlugin) Deactivate(context.Context) error        { return nil }

func TestMathAndMermaidRenderAndFallbackSafely(t *testing.T) {
	md := strings.Join([]string{
		"能量公式 $E = mc^2$ 与积分：",
		"",
		"$$",
		`\sum_{i=1}^{n} \frac{1}{i^2} = \frac{\pi^2}{6}`,
		"$$",
		"",
		"不安全公式：$\\href{javascript:alert(1)}{click}$",
		"",
		"```mermaid",
		"flowchart LR",
		"  A[用户输入] --> B[矢量引擎]",
		"```",
		"",
		"```mermaid",
		"not a valid diagram syntax",
		"```",
	}, "\n")

	view := &state.SessionView{
		Id: "sess-math",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 1, Mine: false, Text: md, Done: true},
		},
	}
	app := &state.App{
		CurrentID: "sess-math",
		Sessions:  []session.Summary{{ID: "sess-math"}},
		Views:     map[string]*state.SessionView{"sess-math": view},
	}
	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)

	tt := ui.NewTester(func() {
		opts := OptionsForSession(app, nil, pal, "", "sess-math", 1, KindReply)
		ui.Column().Style(s.Width(760), s.Padding(16)).Children(func() {
			uimd.View(md, opts).Key("rich-md")
		})
	}, 840, 900)
	tt.Frame()
	tt.Frame()

	// 合法公式已被 InlineMath/Math 拦截渲染为矢量，不再直接回退显示原始 \sum 源码。
	if tt.HasText(`\sum_{i=1}^{n}`) {
		t.Fatalf("合法块级公式不应退回原始 LaTeX 源码，texts=%q", tt.Texts())
	}
	// 不安全命令触发 trust:false，安静退回原文不崩溃。
	if !tt.HasText(`\href{javascript:alert(1)}{click}`) {
		t.Fatalf("不安全 LaTeX 命令应安静退回原文，texts=%q", tt.Texts())
	}
	// 损坏 Mermaid 退回源码块显示。
	if !tt.HasText("not a valid diagram syntax") {
		t.Fatalf("损坏的 Mermaid 应退回代码块显示，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestNativeUIBlockInteractiveSendDiagnosticAndHotToggle(t *testing.T) {
	uiMD := strings.Join([]string{
		"请确认配置：",
		"",
		"```ui",
		`<Card title="部署确认">`,
		`  <Input name="env" label="环境" value="staging" />`,
		`  <Button send="开始部署到 {env}" primary="true">立即部署</Button>`,
		`</Card>`,
		"```",
	}, "\n")

	reg := stateplugins.NewRegistry()
	if err := reg.Register(&toggleNativeUIPlugin{}); err != nil {
		t.Fatalf("register plugin: %v", err)
	}
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatalf("activate: %v", err)
	}

	view := &state.SessionView{
		Id: "sess-ui",
		Messages: []*state.ChatMessage{
			{Id: 2, Seq: 5, Mine: false, Text: uiMD, Done: true},
		},
	}

	var gotDisp, gotModel string
	var savedKey string
	var savedRaw json.RawMessage
	app := &state.App{
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
		CurrentID: "sess-ui",
		Sessions:  []session.Summary{{ID: "sess-ui"}},
		Views:     map[string]*state.SessionView{"sess-ui": view},
	}
	host := &Host{
		SendNativeUIMessage: func(_, _, disp, model string) bool {
			gotDisp = disp
			gotModel = model
			return true
		},
		SaveNativeUIState: func(_, key string, raw json.RawMessage) {
			savedKey = key
			savedRaw = append(json.RawMessage(nil), raw...)
		},
	}
	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)

	tt := ui.NewTester(func() {
		opts := OptionsForSession(app, host, pal, "", "sess-ui", 2, KindReply)
		ui.Column().Style(s.Width(760), s.Padding(16)).Children(func() {
			uimd.View(uiMD, opts).Key("ui-md")
		})
	}, 840, 800)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("部署确认") || !tt.HasText("立即部署") {
		t.Fatalf("顶层完整回复应渲染原生界面块，texts=%q", tt.Texts())
	}

	btnRect, ok := tt.Find("立即部署")
	if !ok {
		t.Fatalf("找不到「立即部署」按钮")
	}
	tt.ClickAt(ui.Point{X: btnRect.X + btnRect.W/2, Y: btnRect.Y + btnRect.H/2})
	tt.Frame()

	if gotDisp != "开始部署到 staging" {
		t.Fatalf("displayText 异常: got=%q", gotDisp)
	}
	if !strings.Contains(gotModel, "<interface-values>") || !strings.Contains(gotModel, `"env":"staging"`) {
		t.Fatalf("modelText 应附带 <interface-values>: got=%q", gotModel)
	}
	if savedKey == "" || len(savedRaw) == 0 {
		t.Fatalf("点击发送后应触发状态持久化，savedKey=%q raw=%q", savedKey, string(savedRaw))
	}
	if !tt.HasText("已发送") {
		t.Fatalf("发送后按钮应锁定为「已发送」，texts=%q", tt.Texts())
	}

	// 热停用插件后，同一 ```ui 块应退回源码显示。
	if err := reg.SetEnabled("plume.native-ui", false, func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatalf("disable plugin: %v", err)
	}
	app.Signals.Notify(kit.DomainPlugins)
	tt.Frame()
	if !tt.HasText(`<Card title="部署确认">`) {
		t.Fatalf("热停用后 ```ui 应退回源码块，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestNativeUIBlockDisabledForAbortedAndUserAndReportsBadBlockDiagnostic(t *testing.T) {
	badMD := "```ui\n<Card><Button send=\"ok\">确定</Button>\n```"
	validMD := "```ui\n<Card title=\"不可交互\"><Button send=\"go\">触发</Button></Card>\n```"

	var diags []string
	var sentCount int
	view := &state.SessionView{
		Id: "sess-guard",
		Messages: []*state.ChatMessage{
			{Id: 10, Seq: 1, Mine: false, Text: badMD, Done: true},
			{Id: 11, Seq: 2, Mine: false, Text: validMD, Done: true, Stopped: true},
			{Id: 12, Seq: 3, Mine: true, Text: validMD, Done: true},
		},
	}
	app := &state.App{
		CurrentID: "sess-guard",
		Sessions:  []session.Summary{{ID: "sess-guard"}},
		Views:     map[string]*state.SessionView{"sess-guard": view},
	}
	host := &Host{
		RecordNativeUIDiagnostic: func(_, _, msg string) {
			diags = append(diags, msg)
		},
		SendNativeUIMessage: func(_, _, _, _ string) bool {
			sentCount++
			return true
		},
	}
	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)

	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(760), s.Gap(12)).Children(func() {
			optsBad := OptionsForSession(app, host, pal, "", "sess-guard", 10, KindReply)
			uimd.View(badMD, optsBad).Key("bad")

			optsStop := OptionsForSession(app, host, pal, "", "sess-guard", 11, KindReply)
			uimd.View(validMD, optsStop).Key("stopped")

			optsUser := OptionsForSession(app, host, pal, "", "sess-guard", 12, KindBubble)
			uimd.View(validMD, optsUser).Key("user")
		})
	}, 840, 900)
	tt.Frame()
	tt.Frame()

	if len(diags) == 0 {
		t.Fatalf("坏 ```ui 块应退源码并上报诊断条目")
	}
	if !tt.HasText(`<Card><Button send="ok">确定</Button>`) {
		t.Fatalf("坏块应退回原始源码显示，texts=%q", tt.Texts())
	}
	// 点击已中断回复中的按钮不应触发发送。
	if r, ok := tt.Find("触发"); ok {
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt.Frame()
	}
	if sentCount != 0 {
		t.Fatalf("中断回复与用户气泡中的按钮严禁触发发送，sentCount=%d", sentCount)
	}
	assertCleanReactive(t, tt)
}

func TestNativeUIBlockSQLitePersistenceCap200AndReload(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	sum, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sid := sum.ID
	for i := 0; i < 205; i++ {
		st := nativeui.NewBlockState()
		st.SetValue("env", fmt.Sprintf("v-%d", i))
		raw := st.MarshalState()
		if err := store.SaveNativeUIState(ctx, sid, fmt.Sprintf("seq:%d:idx:1", i), raw); err != nil {
			t.Fatalf("save state %d: %v", i, err)
		}
	}
	// 最新条目写入 seq:204:idx:1，应保留最新 200 条。
	loaded, err := store.LoadNativeUIStates(ctx, sid)
	if err != nil {
		t.Fatalf("load states: %v", err)
	}
	if len(loaded) != 200 {
		t.Fatalf("每会话持久化状态上限应为 200 块，实际=%d", len(loaded))
	}

	// 验证打开会话视图后异步恢复状态到 BlockState。
	view := &state.SessionView{
		Id: sid,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 204, Mine: false, Text: "```ui\n<Card><Input name=\"env\" value=\"default\" /></Card>\n```", Done: true},
		},
	}
	updateCh := make(chan func(), 4)
	rt := state.NewRuntime(state.RuntimeOptions{
		Store: store,
		Dispatch: func(fn func()) {
			updateCh <- fn
		},
	})
	defer rt.Close(time.Second, nil, nil)
	app := &state.App{
		RT:        rt,
		CurrentID: sid,
		Sessions:  []session.Summary{{ID: sid}},
		Views:     map[string]*state.SessionView{sid: view},
	}
	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)
	tt := ui.NewTester(func() {
		opts := OptionsForSession(app, nil, pal, "", sid, 1, KindReply)
		uimd.View(view.Messages[0].Text, opts).Key("reload-md")
	}, 800, 400)
	tt.Frame()

	select {
	case fn := <-updateCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatalf("等待异步 LoadNativeUIStates 超时")
	}
	tt.Frame()
	st, ok := view.NativeUI.Live["seq:204:idx:1"]
	if !ok || st == nil {
		t.Fatalf("应存在 Live 状态键 seq:204:idx:1，keys=%v", view.NativeUI.Live)
	}
	if got := st.Values["env"]; got != "v-204" {
		t.Fatalf("应从 SQLite 恢复 seq:204:idx:1 的持久化值 v-204，实际=%v", got)
	}
	assertCleanReactive(t, tt)
}

func TestInlineMathColoringCacheAndDiagDedupOnSeqBackfill(t *testing.T) {
	// 1. 行内公式 SVG 在浅色/深色/思考块下生成独立着色缓存条目，不再复用默认黑色 currentColor SVG。
	raw := `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="14" viewBox="0 0 20 14"><text x="0" y="11" fill="currentColor">x</text></svg>`
	fallback, err := ui.ParseSVG([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	lightPal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.5)
	darkPal := kit.PlumePalette(true, s.RGB(51, 156, 255), 0.5)
	midPal := lightPal
	midPal.DarkMix = 0.5
	midPal.Ink = s.RGBA(123, 125, 127, 1)

	svgLight := coloredInlineMathSVG("x+1", raw, fallback, 14, inlineMathTargetColor(lightPal, KindReply))
	svgDark := coloredInlineMathSVG("x+1", raw, fallback, 14, inlineMathTargetColor(darkPal, KindReply))
	svgThink := coloredInlineMathSVG("x+1", raw, fallback, 14, inlineMathTargetColor(darkPal, KindThinking))
	svgMid := coloredInlineMathSVG("x+1", raw, fallback, 14, inlineMathTargetColor(midPal, KindReply))

	if svgLight == nil || svgDark == nil || svgThink == nil || svgMid == nil {
		t.Fatal("着色后的行内公式 SVG 不应为 nil")
	}
	if svgLight == fallback || svgDark == fallback {
		t.Fatal("包含 currentColor 的行内公式 SVG 必须生成替换色后的新实例")
	}
	if svgLight == svgDark {
		t.Fatal("浅色与深色行内公式必须命中不同色值缓存条目")
	}
	if svgDark == svgThink {
		t.Fatal("正文 Ink 与思考块 InkFaint 必须区分缓存条目")
	}
	// 同色再次调用命中 LRU 缓存返回同一指针。
	if again := coloredInlineMathSVG("x+1", raw, fallback, 14, inlineMathTargetColor(darkPal, KindReply)); again != svgDark {
		t.Fatal("同公式同色阶应命中 LRU 缓存")
	}

	// 2. 坏块在流式结束 Seq=-1 与落盘回填 Seq=9 两帧间使用稳定 msg:<id>:idx:<idx> 诊断键，杜绝双次不同键上报。
	msg := &state.ChatMessage{
		Id:   77,
		Seq:  -1,
		Mine: false,
		Done: true,
		Text: "```ui\n<Card><UnknownBadTag /></Card>\n```",
	}
	sv := &state.SessionView{Id: "s-diag", Messages: []*state.ChatMessage{msg}}
	seenKeys := map[string]int{}
	app := &state.App{
		CurrentID: "s-diag",
		Sessions:  []session.Summary{{ID: "s-diag"}},
		Views:     map[string]*state.SessionView{"s-diag": sv},
	}
	host := &Host{
		RecordNativeUIDiagnostic: func(_, blockKey, _ string) {
			seenKeys[blockKey]++
		},
	}
	tt := ui.NewTester(func() {
		opts := OptionsForSession(app, host, lightPal, "", "s-diag", msg.Id, KindReply)
		uimd.View(msg.Text, opts).Key("diag-dedup")
	}, 720, 320)
	tt.Frame()
	msg.Seq = 9
	app.Signals.Notify(kit.DomainChat)
	tt.Frame()

	if len(seenKeys) != 1 || seenKeys["msg:77:idx:1"] == 0 {
		t.Fatalf("Seq 回填前后坏块诊断键必须稳定归一化为 msg:77:idx:1，实际 keys=%v", seenKeys)
	}
	assertCleanReactive(t, tt)
}
