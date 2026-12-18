// searchindex_page_test.go 无头测试网页搜索页与索引库/LSP 概览页：
// 6 大搜索源卡片、再次点击取消选源回到自动模式、多 Key 自动模式歧义 Banner、Vault 加密保存与显式清除、FocusBind 真失焦；
// 工作区符号统计、40,000 截断告警、重建索引、试搜 <2 字符拦截与 ≥2 字符查询跳转回调、5 语言 LSP 探测状态。
package searchindex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corelsp "plume/internal/core/agent/runtime/lsp"
	"plume/internal/core/agent/runtime/websearch"
	"plume/internal/core/commands/symbols"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/vault"
	"plume/internal/ui/tokens/theme"
)

func TestWebSearchSixProvidersToggleAutoAmbiguousBannerVaultKeyAndFocusBind(t *testing.T) {
	dir := t.TempDir()
	v := vault.New(dir)
	store, err := websearch.NewSettingsStore(websearch.DefaultSettingsPath(dir), v)
	if err != nil {
		t.Fatalf("创建 websearch.SettingsStore 失败：%v", err)
	}

	st := NewWebSearchState()
	host := WebSearchHost{
		Store:   store,
		Reduced: true,
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tavilyFocused := func() bool {
		el := st.KeyHandles[websearch.KeyTavily]
		return el != nil && el.Valid() && ui.Untrack(el.Focused)
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildWebSearchPage(st, host)
		BuildWebSearchOverlays(st, host)
	}, 900, 1100)

	tester.Frame()

	// 1. 验证精确 6 大搜索源全部渲染，且无原始内部 ID 噪音。
	if len(allProviderSpecs) != len(websearch.ProviderIDs) {
		t.Fatalf("allProviderSpecs 数量应与 ProviderIDs 一致：got=%d want=%d", len(allProviderSpecs), len(websearch.ProviderIDs))
	}
	for i, id := range websearch.ProviderIDs {
		if allProviderSpecs[i].ID != id {
			t.Fatalf("allProviderSpecs[%d] 顺序漂移：got=%q want=%q", i, allProviderSpecs[i].ID, id)
		}
		if _, ok := tester.Find(allProviderSpecs[i].displayName()); !ok {
			t.Fatalf("网页搜索页缺少搜索源 %q，texts=%v", allProviderSpecs[i].displayName(), tester.Texts())
		}
	}

	// 2. 通过 FocusField 展开并聚焦 Tavily 密钥抽屉，按 Esc 真失焦。
	st.FocusField = "key-tavily"
	st.Notify()
	tester.Frame()
	if st.ExpandedKey != websearch.KeyTavily || !tavilyFocused() {
		t.Fatalf("设置 FocusField=key-tavily 后 Tavily 密钥抽屉应展开并聚焦：expanded=%q focused=%v", st.ExpandedKey, tavilyFocused())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.FocusField != "" || tavilyFocused() {
		t.Fatalf("密钥输入框按 Esc 应真失焦：focus=%q focused=%v", st.FocusField, tavilyFocused())
	}

	// 输入并保存 Tavily 密钥 -> 自动收起抽屉。
	st.DraftKeys[websearch.KeyTavily] = "tvly-secret-123456"
	st.Notify()
	tester.Frame()
	if err := tester.Click("保存 Tavily 密钥"); err != nil {
		t.Fatalf("点击保存 Tavily 密钥失败：%v", err)
	}
	tester.Frame()
	if st.ExpandedKey != "" {
		t.Fatalf("保存 Tavily 密钥后抽屉应收起，got=%q", st.ExpandedKey)
	}

	// 点击 Brave Search 的「配置密钥」展开抽屉并保存第二把 Key。
	if err := tester.Click("配置 Brave Search 密钥"); err != nil {
		t.Fatalf("点击配置 Brave Search 密钥失败：%v", err)
	}
	tester.Frame()
	if st.ExpandedKey != websearch.KeyBrave {
		t.Fatalf("点击后应展开 Brave 密钥抽屉，got=%q", st.ExpandedKey)
	}
	st.DraftKeys[websearch.KeyBrave] = "brv-secret-654321"
	st.Notify()
	tester.Frame()
	if err := tester.Click("保存 Brave Search 密钥"); err != nil {
		t.Fatalf("点击保存 Brave Search 密钥失败：%v", err)
	}
	tester.Frame()

	// 磁盘 search.json 绝不含明文密钥。
	rawDisk, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatalf("读取 search.json 失败：%v", err)
	}
	if strings.Contains(string(rawDisk), "tvly-secret-123456") || strings.Contains(string(rawDisk), "brv-secret-654321") {
		t.Fatalf("search.json 严禁包含明文 API Key：%s", string(rawDisk))
	}

	// 自动模式下配置 2 把 Key 必须高亮多 Key 歧义告警并提供一键选源入口。
	ambTitle := locales.SidxAmbiguousTitle()
	if _, ok := tester.Find(ambTitle); !ok {
		t.Fatalf("多 Key 自动模式应显示歧义提醒 Banner，texts=%v", tester.Texts())
	}

	clickBtn := func(name string) {
		t.Helper()
		info, ok := tester.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("找不到按钮 %q，access=%+v", name, tester.AccessAll())
		}
		tester.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	}

	// 3. 点击 Tavily 设为默认源 -> 歧义 Banner 消失，顶部显示「恢复自动」按钮。
	clickBtn("Tavily")
	tester.Frame()
	if st.View.Provider != websearch.ProviderTavily {
		t.Fatalf("点击后默认源应为 tavily，got=%q", st.View.Provider)
	}
	if _, ok := tester.Find(ambTitle); ok {
		t.Fatal("显式选定默认源后多 Key 歧义提醒应消失")
	}
	if _, ok := tester.Find("恢复自动"); !ok {
		t.Fatalf("固定搜索源后应显示「恢复自动」按钮，texts=%v", tester.Texts())
	}

	// 4. 再次点击已选中的 Tavily -> 取消选择回到自动模式 -> 歧义 Banner 恢复；再测试一键「使用 Tavily」与「恢复自动」。
	clickBtn("Tavily")
	tester.Frame()
	if st.View.Provider != "" {
		t.Fatalf("再次点击已选源应回到自动模式（空串），got=%q", st.View.Provider)
	}
	if _, ok := tester.Find(ambTitle); !ok {
		t.Fatalf("取消选源回到自动模式后应重新显示歧义提醒 Banner，texts=%v", tester.Texts())
	}
	clickBtn("使用 Tavily")
	tester.Frame()
	if st.View.Provider != websearch.ProviderTavily {
		t.Fatalf("点击「使用 Tavily」后应固定为 tavily，got=%q", st.View.Provider)
	}
	clickBtn("恢复自动")
	tester.Frame()
	if st.View.Provider != "" {
		t.Fatalf("点击「恢复自动」后应回到自动模式，got=%q", st.View.Provider)
	}

	// 5. 展开 Brave 密钥抽屉并点击清除 -> 弹出二次确认弹窗（先取消不删，再确认清除）-> 仅剩 1 把 Key，歧义 Banner 消失。
	clickBtn("管理 Brave Search 密钥")
	tester.Frame()
	clickBtn("清除 Brave Search 密钥")
	tester.Frame()
	if st.ConfirmClearKey != websearch.KeyBrave || !st.View.Keys[websearch.KeyBrave] {
		t.Fatalf("点击清除密钥应先弹出二次确认而非直接删除：confirm=%q hasKey=%v", st.ConfirmClearKey, st.View.Keys[websearch.KeyBrave])
	}
	clickBtn("取消")
	tester.Frame()
	if st.ConfirmClearKey != "" || !st.View.Keys[websearch.KeyBrave] {
		t.Fatalf("取消后应保留 Brave Search 密钥：confirm=%q hasKey=%v", st.ConfirmClearKey, st.View.Keys[websearch.KeyBrave])
	}

	clickBtn("清除 Brave Search 密钥")
	tester.Frame()
	clickBtn("清除")
	tester.Frame()
	if st.View.Keys[websearch.KeyBrave] {
		t.Fatal("二次确认清除后 Brave Search Key 状态应为 false")
	}
	if _, ok := tester.Find(ambTitle); ok {
		t.Fatal("清除后仅剩 1 把 Key 时不应再显示歧义提醒")
	}

	// 6. 选择未配置密钥的 Exa -> 自动展开其密钥抽屉、聚焦输入框并提示缺少密钥；收起抽屉后出现一键「填写密钥」。
	clickBtn("Exa")
	tester.Frame()
	if st.View.Provider != websearch.ProviderExa || st.ExpandedKey != websearch.KeyExa || st.FocusField != "key-exa" {
		t.Fatalf("选择未配置 Key 的搜索源应自动展开并聚焦其密钥框：provider=%q expanded=%q focus=%q", st.View.Provider, st.ExpandedKey, st.FocusField)
	}
	if _, ok := tester.Find(locales.SidxMissingKeyTitle("Exa")); !ok {
		t.Fatalf("固定无密钥搜索源时顶部应展示缺密钥提醒，texts=%v", tester.Texts())
	}
	if _, ok := tester.AccessByRole(ui.RoleButton, "填写密钥"); ok {
		t.Fatal("密钥抽屉已展开时不应重复显示「填写密钥」按钮")
	}
	clickBtn("配置 Exa 密钥")
	tester.Frame()
	if st.ExpandedKey != "" {
		t.Fatalf("点击收起后 Exa 抽屉应关闭，got=%q", st.ExpandedKey)
	}
	clickBtn("填写密钥")
	tester.Frame()
	if st.ExpandedKey != websearch.KeyExa || st.FocusField != "key-exa" {
		t.Fatalf("点击「填写密钥」应重新展开并聚焦 Exa 输入框：expanded=%q focus=%q", st.ExpandedKey, st.FocusField)
	}
	assertNoReactiveIssues(t, tester)
}

func TestIndexPageStatsTruncatedTrySearchMinTwoCharsOpenLineAndLSPProbe(t *testing.T) {
	ws := t.TempDir()
	goFile := filepath.Join(ws, "handler.go")
	src := "package demo\n\ntype HandleConfig struct{}\n\nfunc HandleRequest() {}\nfunc HelperAlpha() {}\n"
	if err := os.WriteFile(goFile, []byte(src), 0o600); err != nil {
		t.Fatalf("写入测试源码失败：%v", err)
	}

	indexer := symbols.NewIndexer(symbols.IndexerOptions{})
	queryCalls := 0
	var openedPath string
	var openedLine int
	var copiedText string
	var copiedToast string

	st := NewIndexState()
	host := IndexHost{
		Indexer:       indexer,
		WorkspaceRoot: ws,
		Reduced:       true,
		QuerySymbols: func(ctx context.Context, workspaceRoot string, opts symbols.QueryOptions) (symbols.SearchResult, error) {
			queryCalls++
			return symbols.QueryWorkspace(ctx, indexer, workspaceRoot, opts)
		},
		OnOpenFileAtLine: func(filePath string, line int) {
			openedPath = filePath
			openedLine = line
		},
		OnCopyTextWithToast: func(text, toastMsg string) {
			copiedText = text
			copiedToast = toastMsg
		},
		LSPLookPath: func(_ string, lang corelsp.Language, cand corelsp.ServerCandidate, _ []string) (string, bool) {
			if lang == corelsp.LangGo && cand.Name == "gopls" {
				return "/usr/local/bin/gopls", true
			}
			return "", false
		},
		LSPEnvFunc: func() []string { return nil },
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	searchFocused := func() bool {
		return st.SearchHandle.Valid() && ui.Untrack(st.SearchHandle.Focused)
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildIndexPage(st, host)
		BuildIndexOverlays(st, host)
	}, 920, 1180)

	tester.Frame()

	// 1. 点击「重建索引」构建索引并验证统计与语言占比图例。
	if err := tester.Click("重建索引"); err != nil {
		t.Fatalf("点击重建索引失败：%v", err)
	}
	tester.Frame()
	if !st.HasStats || st.Stats.FileCount != 1 || st.Stats.SymbolCount < 3 {
		t.Fatalf("重建索引统计异常：has=%v stats=%+v", st.HasStats, st.Stats)
	}
	if _, ok := tester.Find("3 (100.0%)"); !ok {
		t.Fatalf("语言占比图例应显示 3 (100.0%%)，texts=%v", tester.Texts())
	}

	// 2. 试搜输入框 FocusBind 按 Esc 真失焦。
	st.FocusField = "index-query"
	st.Notify()
	tester.Frame()
	if !searchFocused() {
		t.Fatal("设置 FocusField=index-query 后试搜框应获焦")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if st.FocusField != "" || searchFocused() {
		t.Fatalf("试搜框按 Esc 应真失焦：focus=%q focused=%v", st.FocusField, searchFocused())
	}

	// 3. 试搜 < 2 字符（"H"）：回车严格拦截，展示「请输入至少 2 个字符」，绝不触发 QuerySymbols！
	st.Query = "H"
	st.FocusField = "index-query"
	st.Notify()
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if queryCalls != 0 {
		t.Fatalf("查询不足 2 个字符严禁触发 QuerySymbols，got calls=%d", queryCalls)
	}
	if _, ok := tester.Find("请输入至少 2 个字符"); !ok {
		t.Fatalf("不足 2 字符应提示「请输入至少 2 个字符」，texts=%v", tester.Texts())
	}

	// 4. 试搜 ≥ 2 字符（"Handle"）：回车触发查询并渲染结果，点击结果行触发 OnOpenFileAtLine。
	st.Query = "Handle"
	st.FocusField = "index-query"
	st.Notify()
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if queryCalls != 1 {
		t.Fatalf("查询 >= 2 字符应触发 1 次 QuerySymbols，got=%d", queryCalls)
	}
	if _, ok := tester.Find("handler.go:5"); !ok {
		t.Fatalf("试搜结果应包含 handler.go:5，texts=%v", tester.Texts())
	}
	if err := tester.Click("HandleRequest handler.go:5"); err != nil {
		t.Fatalf("点击试搜结果行失败：%v", err)
	}
	if openedLine != 5 || !strings.HasSuffix(filepath.ToSlash(openedPath), "handler.go") {
		t.Fatalf("点击结果行回调路径/行号异常：path=%q line=%d", openedPath, openedLine)
	}

	// 5. 验证 LSP 方案 A 列表：汇总 1 / 5 已就绪、Go 复制路径、未安装项按需展开安装抽屉与一键复制命令。
	if _, ok := tester.Find("1 / 5 已就绪"); !ok {
		t.Fatalf("LSP 区块头应展示 1 / 5 已就绪，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("/usr/local/bin/gopls"); !ok {
		t.Fatalf("LSP 卡片应展示 gopls 可执行路径，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("TypeScript / JavaScript"); !ok {
		t.Fatalf("LSP 卡片应展示 TypeScript / JavaScript 探测项，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("npm install -g typescript-language-server typescript"); ok {
		t.Fatal("未展开安装指引抽屉前不应直接倾倒长安装命令")
	}

	// 点击 Go 复制路径按钮
	if err := tester.Click("复制路径 · Go"); err != nil {
		t.Fatalf("点击 Go 复制路径失败：%v", err)
	}
	tester.Frame()
	if copiedText != "/usr/local/bin/gopls" || copiedToast != locales.SidxCopyPathToast() {
		t.Fatalf("复制 Go 路径回调异常：text=%q toast=%q", copiedText, copiedToast)
	}

	// 点击展开 TS 安装指引并复制首选安装命令
	if err := tester.Click("安装指引 · TypeScript / JavaScript"); err != nil {
		t.Fatalf("点击展开 TS 安装指引失败：%v", err)
	}
	tester.Frame()
	const tsCmd = "npm install -g typescript-language-server typescript"
	if _, ok := tester.Find(tsCmd); !ok {
		t.Fatalf("展开 TS 安装指引后应展示结构化安装命令，texts=%v", tester.Texts())
	}
	if err := tester.Click("复制 · " + tsCmd); err != nil {
		t.Fatalf("点击复制 TS 安装命令失败：%v", err)
	}
	tester.Frame()
	if copiedText != tsCmd || copiedToast != locales.SidxCopyCmdToast() {
		t.Fatalf("复制 TS 命令回调异常：text=%q toast=%q", copiedText, copiedToast)
	}
	if _, ok := tester.Find("已复制"); !ok {
		t.Fatalf("复制后按钮应切为「已复制」状态，texts=%v", tester.Texts())
	}
	// 再次点击收起抽屉
	if err := tester.Click("安装指引 · TypeScript / JavaScript"); err != nil {
		t.Fatalf("点击收起 TS 安装指引失败：%v", err)
	}
	tester.Frame()
	if st.ExpandedLSP[corelsp.LangTypeScript] {
		t.Fatal("再次点击后 TS 安装抽屉应收起")
	}

	// 6. 验证 40,000 符号上限截断告警渲染。
	st.Stats.Truncated = true
	st.Notify()
	tester.Frame()
	if _, ok := tester.Find("已达 40,000 符号索引上限（已截断）"); !ok {
		t.Fatalf("Truncated=true 时应展示 40,000 符号截断告警，texts=%v", tester.Texts())
	}
	assertNoReactiveIssues(t, tester)
}

func TestIndexPageAsyncRebuildSearchGenerationCancelAndLSPProbe(t *testing.T) {
	ws := t.TempDir()
	uiQueue := make(chan func(), 32)
	drainOne := func() {
		select {
		case fn := <-uiQueue:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("等待异步 UI 回调超时")
		}
	}

	rebuildStarted := make(chan struct{}, 1)
	rebuildRelease := make(chan struct{})
	lspRelease := make(chan struct{})

	firstQueryStarted := make(chan struct{}, 1)
	firstQueryCanceled := make(chan struct{}, 1)
	secondQueryDone := make(chan struct{}, 1)

	st := NewIndexState()
	host := IndexHost{
		WorkspaceRoot: ws,
		Reduced:       true,
		Update: func(fn func()) {
			uiQueue <- fn
		},
		OnRebuildIndex: func(ctx context.Context, root string) (symbols.IndexStats, error) {
			rebuildStarted <- struct{}{}
			select {
			case <-rebuildRelease:
			case <-ctx.Done():
				return symbols.IndexStats{}, ctx.Err()
			}
			return symbols.IndexStats{
				WorkspaceRoot: root,
				FileCount:     4,
				SymbolCount:   19,
				ByLanguage:    map[string]int{"go": 19},
			}, nil
		},
		QuerySymbols: func(ctx context.Context, root string, opts symbols.QueryOptions) (symbols.SearchResult, error) {
			if opts.Query == "OldSlow" {
				firstQueryStarted <- struct{}{}
				<-ctx.Done()
				firstQueryCanceled <- struct{}{}
				return symbols.SearchResult{}, ctx.Err()
			}
			defer func() { secondQueryDone <- struct{}{} }()
			return symbols.SearchResult{
				TotalMatches: 1,
				Hits: []symbols.SearchHit{
					{Symbol: symbols.Symbol{Name: "FreshSymbol", Kind: symbols.KindFunc, Language: "go", File: "fresh.go", Line: 12}},
				},
			}, nil
		},
		ProbeLSP: func(workspaceRoot string) []LSPProbeStatus {
			<-lspRelease
			return []LSPProbeStatus{
				{Language: corelsp.LangGo, DisplayName: "Go", Found: true, ServerName: "gopls", BinaryPath: "/opt/bin/gopls"},
			}
		},
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(s.Background(p.Shell))
		BuildIndexPage(st, host)
	}, 920, 1080)

	// 1. 首帧异步触发 LSP 探测，绝不阻塞 UI 主线程。
	tester.Frame()
	if !st.LSPProbing {
		t.Fatal("配置 Host.Update 后 LSP 探测应以异步后台任务执行")
	}
	close(lspRelease)
	drainOne()
	tester.Frame()
	if st.LSPProbing || len(st.LSPStatuses) != 1 || st.LSPStatuses[0].BinaryPath != "/opt/bin/gopls" {
		t.Fatalf("异步 LSP 探测完成后应更新状态：probing=%v statuses=%+v", st.LSPProbing, st.LSPStatuses)
	}

	// 2. 点击「重建索引」立即进入 Rebuilding=true 且按钮显示「正在重建…」，不卡主线程。
	if err := tester.Click("重建索引"); err != nil {
		t.Fatalf("点击重建索引失败：%v", err)
	}
	<-rebuildStarted
	tester.Frame()
	if !st.Rebuilding {
		t.Fatal("异步重建期间 st.Rebuilding 应保持 true")
	}
	if _, ok := tester.Find("正在重建…"); !ok {
		t.Fatalf("异步重建期间按钮应显示「正在重建…」，texts=%v", tester.Texts())
	}
	close(rebuildRelease)
	drainOne()
	tester.Frame()
	if st.Rebuilding || !st.HasStats || st.Stats.SymbolCount != 19 {
		t.Fatalf("异步重建回主线程后应更新统计并结束 Rebuilding：rebuilding=%v stats=%+v", st.Rebuilding, st.Stats)
	}

	// 3. 试搜代际取消：发起慢搜索 OldSlow，再发起 FreshSymbol，旧查询 ctx 必须立即取消且结果以 FreshSymbol 为准。
	st.Query = "OldSlow"
	if err := RunInteractiveSearch(st, host, ws); err != nil {
		t.Fatalf("发起第 1 次异步试搜失败：%v", err)
	}
	<-firstQueryStarted
	st.Query = "FreshSymbol"
	if err := RunInteractiveSearch(st, host, ws); err != nil {
		t.Fatalf("发起第 2 次异步试搜失败：%v", err)
	}
	select {
	case <-firstQueryCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("新一代搜索发起后，上一代在途搜索 ctx 必须被取消")
	}
	<-secondQueryDone
	drainOne()
	tester.Frame()
	if st.Searching || !st.HasResult || st.LastQuery != "FreshSymbol" || len(st.Result.Hits) != 1 || st.Result.Hits[0].Symbol.Name != "FreshSymbol" {
		t.Fatalf("异步试搜结果异常：searching=%v last=%q res=%+v", st.Searching, st.LastQuery, st.Result)
	}
	assertNoReactiveIssues(t, tester)
}

func assertNoReactiveIssues(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if got := tester.Untracked(); len(got) != 0 {
		t.Fatalf("期望 Untracked() 为空，实际=%v", got)
	}
	if got := tester.OwnedWrites(); len(got) != 0 {
		t.Fatalf("期望 OwnedWrites() 为空，实际=%v", got)
	}
	if got := tester.StaticEffects(); len(got) != 0 {
		t.Fatalf("期望 StaticEffects() 为空，实际=%v", got)
	}
}
