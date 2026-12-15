package nativeui

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("owned writes: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}

func TestAll22ComponentsHeadlessRenderAndInteractiveLifecycle(t *testing.T) {
	// 覆盖全部 22 类原生组件：Card, Stack, Row, Grid, Tabs, Tab, Each, Divider,
	// Text, Heading, Stat, Badge, Callout, Progress, Table, Chart, Input, Select, Choice, Toggle, Slider, Button。
	src := `
<Card title="发布控制面板" subtitle="22 类原生组件全量回归">
  <Stack gap="8">
    <Heading level="2">关键指标</Heading>
    <Grid cols="2">
      <Stat label="成功率" value="99.8" unit="%" delta="+0.4%" />
      <Stat label="延迟" value="42" unit="ms" delta="-5ms" />
    </Grid>
    <Row gap="6">
      <Badge label="稳定" tone="success" dot="true" />
      <Text tone="muted">所有节点健康</Text>
    </Row>
    <Callout title="提示" tone="info">提交后将触发灰度发布。</Callout>
    <Progress label="构建进度" value="75" max="100" tone="accent" />
    <Divider label="数据视图" />
    <Tabs id="main-tabs" default="overview">
      <Tab id="overview" label="总览">
        <Table title="节点列表" columns='["节点","延迟"]' rows='[["us-east",32],["ap-east",48]]' />
        <Chart kind="bar" title="请求量" x="day" y="reqs" unit="k" data='[{"day":"Mon","reqs":12},{"day":"Tue","reqs":18}]' />
        <Chart kind="line" x="day" y='["a","b"]' data='[{"day":"Mon","a":3,"b":5},{"day":"Tue","a":7,"b":4}]' />
        <Chart kind="area" x="day" y="v" data='[{"day":"Mon","v":2},{"day":"Tue","v":6}]' />
        <Chart kind="pie" x="name" y="val" data='[{"name":"Go","val":70},{"name":"TS","val":30}]' />
      </Tab>
      <Tab id="list" label="清单">
        <Each items='["Alpha","Beta"]' as="it">
          <Text>项目 {it}</Text>
        </Each>
      </Tab>
    </Tabs>
    <Divider label="表单配置" />
    <Input name="env" label="环境" default="staging" />
    <Select name="region" label="区域" options='["ap-east","us-west"]' default="ap-east" />
    <Choice name="mode" label="模式" options='["canary","full"]' default="canary" />
    <Toggle name="dryrun" label="演练模式" default="true" />
    <Slider name="ratio" label="灰度比例" min="0" max="100" step="10" default="20" unit="%" />
    <Button id="deploy-btn" send="部署到 {env} ({region}) 比例 {ratio}%" primary="true">立即部署</Button>
  </Stack>
</Card>`

	st := NewBlockState()
	var sentDisplay, sentModel string
	var persisted []json.RawMessage
	interactive := ui.NewSignal(true)

	tt := ui.NewTester(func() {
		diag, err := Render(src, st, RenderOptions{
			Key:         "test-all-22",
			Interactive: interactive.Get,
			OnStateChange: func(raw json.RawMessage) {
				persisted = append(persisted, raw)
			},
			OnSend: func(disp, model string) bool {
				sentDisplay, sentModel = disp, model
				return true
			},
		})
		if err != nil || diag != nil {
			t.Fatalf("unexpected render error: err=%v diag=%+v", err, diag)
		}
	}, 900, 2600)
	tt.Frame()

	// 1. 仅渲染绝不自动触发 Button send
	if sentDisplay != "" || sentModel != "" {
		t.Fatalf("Button send must never fire without explicit user click")
	}
	if !tt.HasText("发布控制面板") || !tt.HasText("立即部署") {
		t.Fatalf("expected card and button text in %q", tt.Texts())
	}

	// 1b. 切换 Tab 到「清单」，验证 <Each> 展开内容即时呈现
	clickByText(t, tt, "清单")
	tt.Frame()
	if !tt.HasText("项目 Alpha") || !tt.HasText("项目 Beta") {
		t.Fatalf("switching tab must render Each items, got %q", tt.Texts())
	}
	clickByText(t, tt, "总览")
	tt.Frame()

	// 2. 点击「立即部署」按钮 -> 触发 OnSend（干净 displayText + <interface-values> modelText），按钮变为「已发送」并锁定
	clickByText(t, tt, "立即部署")
	tt.Frame()
	if sentDisplay != "部署到 staging (ap-east) 比例 20%" {
		t.Fatalf("unexpected displayText: %q", sentDisplay)
	}
	if !strings.Contains(sentModel, "<interface-values>") || !strings.Contains(sentModel, `"env":"staging"`) {
		t.Fatalf("modelText missing <interface-values>: %q", sentModel)
	}
	if clean, ok := StripInterfaceValues(sentModel); !ok || clean != sentDisplay {
		t.Fatalf("StripInterfaceValues failed: ok=%v clean=%q want=%q", ok, clean, sentDisplay)
	}
	if !tt.HasText("已发送") {
		t.Fatalf("button should display '已发送' after send, got %q", tt.Texts())
	}

	// 3. 再次点击已发送按钮不得重复发送；修改表单值（点击 Choice 选项 "full"）后按钮自动解锁恢复「立即部署」
	prevSent := sentDisplay
	sentDisplay = ""
	clickByText(t, tt, "已发送")
	tt.Frame()
	if sentDisplay != "" {
		t.Fatalf("sent button must stay locked until form values change")
	}
	clickByText(t, tt, "full")
	tt.Frame()
	if !tt.HasText("立即部署") {
		t.Fatalf("changing form value must unlock sent button, got %q", tt.Texts())
	}
	_ = prevSent

	// 4. 序列化/反序列化完整保留表单值与已发送指纹
	if len(persisted) == 0 {
		t.Fatal("expected state persistence callbacks")
	}
	restored := UnmarshalState(persisted[len(persisted)-1])
	if restored.Values["mode"] != "full" {
		t.Fatalf("restored state lost mode=full: %+v", restored.Values)
	}

	// 5. 非顶层/中断态 Interactive=false 时点击 Choice 与 Button 全部禁用
	interactive.Set(false)
	tt.Frame()
	clickByText(t, tt, "canary")
	clickByText(t, tt, "立即部署")
	tt.Frame()
	if st.Values["mode"] != "full" || sentDisplay != "" {
		t.Fatalf("non-interactive block must reject interaction: mode=%v sent=%q", st.Values["mode"], sentDisplay)
	}

	assertCleanReactive(t, tt)
}

func TestStreamingPlaceholderReducedAndAnimated(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		tt := ui.NewTester(func() {
			RenderStreamingPlaceholder("stream-ph", Labels{}, reduced)
		}, 600, 160)
		tt.Frame()
		tt.Advance(240 * time.Millisecond)
		if !tt.HasText("正在构建界面…") {
			t.Fatalf("missing streaming placeholder text (reduced=%v): %q", reduced, tt.Texts())
		}
		assertCleanReactive(t, tt)
	}
}

func clickByText(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	r, ok := tt.Find(text)
	if !ok {
		t.Fatalf("text %q not found in %q", text, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
}

func TestHardLimitsFallbackWithoutTruncation(t *testing.T) {
	// 1. Each > 200
	items201 := make([]string, MaxEachItems+1)
	for i := range items201 {
		items201[i] = fmt.Sprintf(`"i%d"`, i)
	}
	eachSrc := fmt.Sprintf(`<Stack><Each items='[%s]' as="x"><Text>{x}</Text></Each></Stack>`, strings.Join(items201, ","))
	if _, diag, err := ResolveAndValidate(eachSrc, nil); err == nil || diag == nil {
		t.Fatal("expected Each > 200 to fail hard limit")
	}

	// 2. TotalNodes > 4000（用两层嵌套 Each 50*100 = 5000 节点）
	items50 := make([]string, 50)
	for i := range items50 {
		items50[i] = fmt.Sprintf(`%d`, i)
	}
	items100 := make([]string, 100)
	for i := range items100 {
		items100[i] = fmt.Sprintf(`%d`, i)
	}
	nodesSrc := fmt.Sprintf(`<Stack><Each items='[%s]' as="a"><Each items='[%s]' as="b"><Text>{a}-{b}</Text></Each></Each></Stack>`,
		strings.Join(items50, ","), strings.Join(items100, ","))
	if _, diag, err := ResolveAndValidate(nodesSrc, nil); err == nil || diag == nil {
		t.Fatal("expected > 4000 nodes to fail hard limit")
	}

	// 3. Table > 500 rows & > 30 cols
	rows501 := make([]string, MaxTableRows+1)
	for i := range rows501 {
		rows501[i] = fmt.Sprintf(`{"a":%d}`, i)
	}
	tblRowsSrc := fmt.Sprintf(`<Table columns='["a"]' rows='[%s]' />`, strings.Join(rows501, ","))
	if _, _, err := ResolveAndValidate(tblRowsSrc, nil); err == nil {
		t.Fatal("expected Table > 500 rows to fail")
	}
	cols31 := make([]string, MaxTableCols+1)
	for i := range cols31 {
		cols31[i] = fmt.Sprintf(`"c%d"`, i)
	}
	tblColsSrc := fmt.Sprintf(`<Table columns='[%s]' rows='[]' />`, strings.Join(cols31, ","))
	if _, _, err := ResolveAndValidate(tblColsSrc, nil); err == nil {
		t.Fatal("expected Table > 30 cols to fail")
	}

	// 4. Chart > 500 points & > 6 series
	pts501 := make([]string, MaxChartPoints+1)
	for i := range pts501 {
		pts501[i] = fmt.Sprintf(`{"x":"p%d","y":%d}`, i, i)
	}
	chartPtsSrc := fmt.Sprintf(`<Chart kind="line" x="x" y="y" data='[%s]' />`, strings.Join(pts501, ","))
	if _, _, err := ResolveAndValidate(chartPtsSrc, nil); err == nil {
		t.Fatal("expected Chart > 500 points to fail")
	}
	chartSerSrc := `<Chart kind="line" x="x" y='["s1","s2","s3","s4","s5","s6","s7"]' data='[{"x":"1","s1":1}]' />`
	if _, _, err := ResolveAndValidate(chartSerSrc, nil); err == nil {
		t.Fatal("expected Chart > 6 series to fail")
	}
}

func TestSecurityBlocksArbitraryScriptAndHTML(t *testing.T) {
	badInputs := []string{
		`<script>alert(1)</script>`,
		`<div onclick="evil()">hi</div>`,
		`<Button onClick="evil()" send="ok">go</Button>`,
		`<Text>{eval("1+1")}</Text>`,
	}
	for _, src := range badInputs {
		if _, _, err := ResolveAndValidate(src, nil); err == nil {
			t.Fatalf("expected unsafe DSL %q to fail", src)
		}
	}
}

func TestRenderBlockForCopyAndMarkdownTableConversion(t *testing.T) {
	src := `<Card title="季度报表">
  <Table columns='["产品","销量"]' rows='[["Plume",120],["MyGo",95]]' />
  <Chart kind="bar" x="month" y="rev" unit="万" data='[{"month":"1月","rev":45},{"month":"2月","rev":60}]' />
</Card>`
	got := RenderBlockForCopy(src, nil)
	if !strings.Contains(got, "### 季度报表") {
		t.Fatalf("missing card title in copy output:\n%s", got)
	}
	if !strings.Contains(got, "| 产品 | 销量 |\n| --- | --- |\n| Plume | 120 |\n| MyGo | 95 |") {
		t.Fatalf("Table not converted to standard Markdown table:\n%s", got)
	}
	if !strings.Contains(got, "| month | rev (万) |\n| --- | --- |\n| 1月 | 45 |\n| 2月 | 60 |") {
		t.Fatalf("Chart not converted to standard Markdown table:\n%s", got)
	}

	// 坏块原样保留源码
	broken := `<UnknownTag />`
	badCopy := RenderBlockForCopy(broken, nil)
	if !strings.Contains(badCopy, "```ui\n<UnknownTag />\n```") {
		t.Fatalf("broken block should preserve original source, got:\n%s", badCopy)
	}

	// 整篇 Markdown 转换仅转换 ```ui，保留其他代码块
	fullMD := "前面正文\n\n```ui\n" + src + "\n```\n\n```go\nfmt.Println(1)\n```"
	converted := RenderMarkdownForCopy(fullMD, nil)
	if strings.Contains(converted, "```ui") || !strings.Contains(converted, "```go\nfmt.Println(1)\n```") {
		t.Fatalf("RenderMarkdownForCopy unexpected output:\n%s", converted)
	}
}

func TestFollowupExtractAndHide(t *testing.T) {
	raw := "这是主要回答。\n\n:followup[帮我运行全量测试并总结差异]\n"
	stripped, sug, ok := ExtractFollowup(raw)
	if !ok || sug != "帮我运行全量测试并总结差异" || stripped != "这是主要回答。" {
		t.Fatalf("ExtractFollowup mismatch: ok=%v sug=%q stripped=%q", ok, sug, stripped)
	}

	// 位于未闭合代码块内的 :followup[...] 不得误判
	inCode := "示例：\n```md\n:followup[不应被吞掉]\n"
	if _, _, ok := ExtractFollowup(inCode); ok {
		t.Fatal("followup inside unclosed code fence must not match")
	}

	// 流式尚未写完 :followup[ 时提前隐藏不闪现源码
	streaming := "回答结束。\n\n:followup[正在输出"
	if got := StripStreamingFollowup(streaming); got != "回答结束。" {
		t.Fatalf("StripStreamingFollowup = %q, want %q", got, "回答结束。")
	}
}

func TestDoSGuardsNestedEmptyEachOptionsExprDepthAndStringLimit(t *testing.T) {
	// L3-04: 4 层空体 <Each> (200^4 = 16 亿次) 必须在预算内快速失败
	items200 := make([]string, MaxEachItems)
	for i := range items200 {
		items200[i] = fmt.Sprintf("%d", i)
	}
	arr := "[" + strings.Join(items200, ",") + "]"
	nestedEach := fmt.Sprintf(`<Stack><Each items='%s'><Each items='%s'><Each items='%s'><Each items='%s'></Each></Each></Each></Each></Stack>`, arr, arr, arr, arr)
	if _, diag, err := ResolveAndValidate(nestedEach, nil); err == nil || diag == nil {
		t.Fatal("expected 4-level empty <Each> to exceed node/iteration budget")
	}

	// R2-L3-01: 外层 <Each> 包裹大量空 <Each items="[]" /> 也必须逐个扣减总节点预算，防止绕过 MaxTotalNodes=4000
	emptyEachChildren := strings.Repeat(`<Each items='[]' />`, 25)
	emptyEachFlood := fmt.Sprintf(`<Stack><Each items='%s'>%s</Each></Stack>`, arr, emptyEachChildren)
	if _, diag, err := ResolveAndValidate(emptyEachFlood, nil); err == nil || diag == nil {
		t.Fatal("expected empty <Each items='[]'/> flood (>4000 nodes) to fail MaxTotalNodes budget")
	}

	// L3-06: Select / Choice options > MaxEachItems 报错
	opts201 := make([]string, MaxEachItems+1)
	for i := range opts201 {
		opts201[i] = fmt.Sprintf(`"o%d"`, i)
	}
	optJSON := "[" + strings.Join(opts201, ",") + "]"
	if _, _, err := ResolveAndValidate(fmt.Sprintf(`<Select name="s" options='%s' />`, optJSON), nil); err == nil {
		t.Fatal("expected Select options > 200 to fail")
	}
	if _, _, err := ResolveAndValidate(fmt.Sprintf(`<Choice name="c" options='%s' />`, optJSON), nil); err == nil {
		t.Fatal("expected Choice options > 200 to fail")
	}

	// L3-06: exprParser 深度上限与字符串拼接 64 KiB 上限
	deepParens := strings.Repeat("(", maxExprDepth+10) + "1" + strings.Repeat(")", maxExprDepth+10)
	if _, err := EvalExpr(deepParens, nil); err == nil {
		t.Fatal("expected deep nested parens expr to fail depth limit")
	}
	deepUnary := strings.Repeat("!", maxExprDepth+10) + "true"
	if _, err := EvalExpr(deepUnary, nil); err == nil {
		t.Fatal("expected deep unary expr to fail depth limit")
	}
	big := strings.Repeat("a", 40*1024)
	if _, err := EvalExpr("s + s", map[string]any{"s": big}); err == nil {
		t.Fatal("expected string concat > 64KiB to fail")
	}
}

func TestEachButtonPreservesScopeDataAndUniqueIDs(t *testing.T) {
	// L3-07: <Each> 内 <Button send=...> 保留循环变量、blk.Data 与表单值，且按钮 ID 互不碰撞
	src := `{
  "data": {"project": "Plume", "items": ["Alpha", "Beta"]},
  "children": [
    {"type": "Stack", "children": [
      {"type": "Input", "props": {"name": "env", "default": "prod"}},
      {"type": "Each", "props": {"items": "{items}", "as": "it", "index": "idx"}, "children": [
        {"type": "Button", "props": {"id": "run-item", "send": "运行 {project}:{it}#{idx}@{env}"}, "text": "执行 {it}"}
      ]}
    ]}
  ]
}`

	st := NewBlockState()
	var sent []string
	tt := ui.NewTester(func() {
		if _, err := Render(src, st, RenderOptions{
			Key:         "each-btn",
			Interactive: func() bool { return true },
			OnSend: func(disp, _ string) bool {
				sent = append(sent, disp)
				return true
			},
		}); err != nil {
			t.Fatalf("render failed: %v", err)
		}
	}, 600, 400)
	tt.Frame()

	clickByText(t, tt, "执行 Alpha")
	tt.Frame()
	if len(sent) != 1 || sent[0] != "运行 Plume:Alpha#0@prod" {
		t.Fatalf("first button send mismatch: %v", sent)
	}
	// 第一个锁定，第二个（同 id="run-item"）仍必须可点击发送
	clickByText(t, tt, "执行 Beta")
	tt.Frame()
	if len(sent) != 2 || sent[1] != "运行 Plume:Beta#1@prod" {
		t.Fatalf("second button collided or lost scope: %v", sent)
	}

	assertCleanReactive(t, tt)
}

func TestRenderMarkdownForCopyAlignsGlobalCodeBlockIndex(t *testing.T) {
	// L3-08: 前置普通代码块后，ui 块的 blockIdx 必须与 markdown.Parse 的全局代码块序号严格对齐
	md := "说明\n\n```go\nfmt.Println(1)\n```\n\n```json\n{}\n```\n\n```ui\n<Input name=\"env\" label=\"环境\" default=\"dev\" />\n```"
	var seenIdx []int
	got := RenderMarkdownForCopy(md, func(idx int) *BlockState {
		seenIdx = append(seenIdx, idx)
		st := NewBlockState()
		st.Values["env"] = "prod-aligned"
		return st
	})
	if len(seenIdx) != 1 || seenIdx[0] != 2 {
		t.Fatalf("expected ui block index 2 after 2 regular fenced blocks, got %v", seenIdx)
	}
	if !strings.Contains(got, "环境: prod-aligned") {
		t.Fatalf("expected aligned state value in copy output:\n%s", got)
	}
}

func TestChartNaNInfNonInteractiveTabsAndPaneIsolation(t *testing.T) {
	// L3-16: Chart 过滤 NaN / Inf + Tabs 非交互态不标脏不落盘
	src := `<Stack>
  <Chart kind="bar" x="k" y="v" data='[{"k":"a","v":"NaN"},{"k":"b","v":"Inf"},{"k":"c","v":10}]' />
  <Chart kind="pie" x="k" y="v" data='[{"k":"a","v":"NaN"},{"k":"b","v":20}]' />
  <Tabs id="t1" default="a">
    <Tab id="a" label="标签A"><Text>A内容</Text></Tab>
    <Tab id="b" label="标签B"><Text>B内容</Text></Tab>
  </Tabs>
</Stack>`
	st := NewBlockState()
	persistCalls := 0
	tt := ui.NewTester(func() {
		if _, err := Render(src, st, RenderOptions{
			Key: "ro-tabs",
			OnStateChange: func(json.RawMessage) {
				persistCalls++
			},
		}); err != nil {
			t.Fatalf("render failed: %v", err)
		}
	}, 700, 600)
	tt.Frame()
	clickByText(t, tt, "标签B")
	tt.Frame()
	if !tt.HasText("B内容") {
		t.Fatalf("non-interactive Tabs should still switch preview panel, got %q", tt.Texts())
	}
	if st.Dirty || persistCalls > 0 {
		t.Fatalf("non-interactive Tabs must not set Dirty or persist: dirty=%v persistCalls=%d", st.Dirty, persistCalls)
	}
	assertCleanReactive(t, tt)

	// L4-16: 多窗格 PaneKey 隔离 OpenSelect 瞬态
	shared := NewBlockState()
	selectSrc := `<Select name="region" label="区域" options='["ap-east","us-west"]' default="ap-east" />`
	tMain := ui.NewTester(func() {
		if _, err := Render(selectSrc, shared, RenderOptions{
			Key:         "blk-1",
			PaneKey:     "pane-main",
			Interactive: func() bool { return true },
		}); err != nil {
			t.Fatalf("pane-main render failed: %v", err)
		}
	}, 400, 300)
	tSplit := ui.NewTester(func() {
		if _, err := Render(selectSrc, shared, RenderOptions{
			Key:         "blk-1",
			PaneKey:     "pane-split",
			Interactive: func() bool { return true },
		}); err != nil {
			t.Fatalf("pane-split render failed: %v", err)
		}
	}, 400, 300)
	tMain.Frame()
	tSplit.Frame()
	clickByText(t, tMain, "ap-east")
	tMain.Frame()
	tSplit.Frame()
	if !tMain.HasText("us-west") {
		t.Fatalf("pane-main select should open and show us-west, got %q", tMain.Texts())
	}
	if tSplit.HasText("us-west") {
		t.Fatalf("pane-split select must remain isolated and closed, got %q", tSplit.Texts())
	}
	// 在 pane-main 中选择 us-west：pane-main 收起并显示新值，共享 BlockState 同步到 pane-split。
	clickByText(t, tMain, "us-west")
	tMain.Frame()
	tSplit.Frame()
	if shared.Values["region"] != "us-west" {
		t.Fatalf("expected shared region=us-west, got %v", shared.Values["region"])
	}
	if !tSplit.HasText("us-west") {
		t.Fatalf("pane-split select trigger should reflect synced value us-west, got %q", tSplit.Texts())
	}
	assertCleanReactive(t, tMain)
	assertCleanReactive(t, tSplit)
}

func chartImagesDiffer(a, b *image.RGBA) bool {
	if a == nil || b == nil || a.Bounds() != b.Bounds() {
		return true
	}
	for i := 0; i < len(a.Pix); i += 4 {
		if a.Pix[i] != b.Pix[i] || a.Pix[i+1] != b.Pix[i+1] || a.Pix[i+2] != b.Pix[i+2] {
			return true
		}
	}
	return false
}

func saveChartQAImage(t *testing.T, dir, name string, img *image.RGBA) {
	t.Helper()
	if dir == "" || img == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create chart snapshot dir: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create chart snapshot %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode chart snapshot %s: %v", name, err)
	}
}

func TestChartPaletteMotionHoverAndReducedMotion(t *testing.T) {
	src := `<Stack gap="12">
  <Chart kind="bar" title="模型消耗趋势" x="day" y='["Claude","GPT","Gemini"]' unit="M" height="170"
    data='[{"day":"Mon","Claude":3.2,"GPT":2.1,"Gemini":1.4},{"day":"Tue","Claude":4.6,"GPT":2.8,"Gemini":2.0},{"day":"Wed","Claude":5.4,"GPT":3.5,"Gemini":2.4},{"day":"Thu","Claude":4.1,"GPT":3.1,"Gemini":1.8}]' />
  <Chart kind="area" title="吞吐速率" x="day" y='["主链路","子智能体"]' unit=" t/s" height="160"
    data='[{"day":"09:00","主链路":48,"子智能体":32},{"day":"11:00","主链路":74,"子智能体":52},{"day":"13:00","主链路":66,"子智能体":58},{"day":"15:00","主链路":92,"子智能体":70}]' />
  <Chart kind="pie" title="Token 占比" x="name" y="val" unit="M" height="168"
    data='[{"name":"系统提示","val":42},{"name":"用户消息","val":28},{"name":"助手回复","val":19},{"name":"工具结果","val":11}]' />
</Stack>`

	snapDir := os.Getenv("PLUME_CHART_SNAPSHOT_DIR")

	// 1. 正常动效模式：首帧启动平滑入场动画，450ms 内完全收敛并严格停钟（0fps），且悬停交互生效。
	t.Run("animated_entrance_0fps_settle_and_hover", func(t *testing.T) {
		st := NewBlockState()
		lightPal := theme.Compute(false, s.Hex("#339cff"), 0.6)
		tt := ui.NewTester(func() {
			theme.With(lightPal, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(lightPal.Shell)).Children(func() {
					if _, err := Render(src, st, RenderOptions{Key: "charts-anim", ReducedMotion: false}); err != nil {
						t.Fatalf("render failed: %v", err)
					}
				})
			})
		}, 760, 760)

		tt.Frame()
		if !tt.FrameRequested() {
			t.Fatal("正常动效模式首帧应启动入场动画帧循环")
		}
		firstImg := tt.Image()

		// 推进 480ms 使 bar(320ms)、area(380ms)、pie(380ms) 全部落定并自动停钟。
		tt.Advance(480 * time.Millisecond)
		tt.Frame()
		if tt.FrameRequested() {
			t.Fatal("入场动画播完后应立刻返回 false 停钟（稳态必须 0fps）")
		}
		settledImg := tt.Image()
		if !chartImagesDiffer(firstImg, settledImg) {
			t.Fatal("入场首帧与动画落定帧应存在真实视觉绘制进展")
		}
		saveChartQAImage(t, snapDir, "01_native_charts_light_settled.png", settledImg)

		// 悬停饼图图例项「用户消息」：应触发双向高亮联动，顶栏出现动态占比提示且饼图扇区像素变化。
		legendRect, ok := tt.Find("用户消息")
		if !ok {
			t.Fatalf("未找到饼图图例项「用户消息」，texts=%q", tt.Texts())
		}
		tt.MoveTo(ui.Point{X: legendRect.X + legendRect.W/2, Y: legendRect.Y + legendRect.H/2})
		tt.Frame()
		if !tt.HasText("用户消息 · 28M (28%)") {
			t.Fatalf("悬停饼图图例后应显示动态占比提示，实际 texts=%q", tt.Texts())
		}
		hoverPieImg := tt.Image()
		if !chartImagesDiffer(settledImg, hoverPieImg) {
			t.Fatal("悬停饼图图例后饼图与图例应产生可见高亮重绘")
		}
		saveChartQAImage(t, snapDir, "02_native_charts_light_pie_hover.png", hoverPieImg)

		// 悬停面积图画布区：应吸附数据点并显示动态汇总提示；并等待颜色过渡收敛，验证饼图图例无 Hover 底色残留！
		areaTitleRect, ok := tt.Find("吞吐速率")
		if !ok {
			t.Fatal("未找到面积图标题")
		}
		tt.MoveTo(ui.Point{X: 360, Y: areaTitleRect.Y + 95})
		tt.Advance(180 * time.Millisecond)
		tt.Frame()
		hoverAreaImg := tt.Image()
		if !chartImagesDiffer(hoverPieImg, hoverAreaImg) {
			t.Fatal("悬停面积图后应渲染垂直引导虚线与节点高亮")
		}
		// 严格像素防回归：鼠标离开饼图后，「用户消息」图例行右侧留白底色必须 100% 归零回到 lightPal.Card，绝无 Hover 残留。
		legendBgPx := hoverAreaImg.RGBAAt(int(legendRect.X+legendRect.W-20), int(legendRect.Y+legendRect.H/2))
		if legendBgPx.R != lightPal.Card.R || legendBgPx.G != lightPal.Card.G || legendBgPx.B != lightPal.Card.B {
			t.Fatalf("离开饼图后图例行存在 Hover 底色残留：got=%v want=%+v", legendBgPx, lightPal.Card)
		}
		saveChartQAImage(t, snapDir, "03_native_charts_light_area_hover.png", hoverAreaImg)

		// 悬停柱状图区域：触发单柱提亮与动态提示。
		barTitleRect, ok := tt.Find("模型消耗趋势")
		if !ok {
			t.Fatal("未找到柱状图标题")
		}
		tt.MoveTo(ui.Point{X: 290, Y: barTitleRect.Y + 110})
		tt.Advance(180 * time.Millisecond)
		tt.Frame()
		saveChartQAImage(t, snapDir, "04_native_charts_light_bar_hover.png", tt.Image())

		// 移出图表区域复位，确认零泄漏。
		tt.MoveTo(ui.Point{X: 4, Y: 4})
		tt.Frame()
		assertCleanReactive(t, tt)
	})

	// 2. 暗色主题 + 减弱动效瞬切：首帧直接落定完整形态，零帧循环残留。
	t.Run("dark_theme_and_reduced_motion_instant", func(t *testing.T) {
		st := NewBlockState()
		darkPal := theme.Compute(true, s.Hex("#339cff"), 0.6)
		darkPal.Reduced = true
		tt := ui.NewTester(func() {
			theme.With(darkPal, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(darkPal.Shell)).Children(func() {
					if _, err := Render(src, st, RenderOptions{Key: "charts-dark-rm", ReducedMotion: true}); err != nil {
						t.Fatalf("render failed: %v", err)
					}
				})
			})
		}, 760, 760)

		tt.Frame()
		if tt.FrameRequested() {
			t.Fatal("ReduceMotion 开启时原生图表应单帧瞬切到位，不得启动 OnFrame 循环")
		}
		saveChartQAImage(t, snapDir, "05_native_charts_dark_settled.png", tt.Image())
		assertCleanReactive(t, tt)
	})
}
