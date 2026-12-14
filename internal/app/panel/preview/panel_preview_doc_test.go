// panel_preview_doc_test.go 验证磁盘与 MCP 内存办公文档预览、会话隔离、WebView 安全导航与 Leaf.Dispose 清理。
package preview

import (
	"archive/zip"
	"bytes"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func buildMinimalXLSXForPreview(t *testing.T) []byte {
	t.Helper()
	return buildCustomXLSXForPreview(t, "预算", "项目名", "2048")
}

func buildCustomXLSXForPreview(t *testing.T, sheetName, headerText, numText string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	entries := map[string]string{
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="` + sheetName + `" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<?xml version="1.0"?><sst><si><t>` + headerText + `</t></si></sst>`,
		"xl/worksheets/sheet1.xml":   `<?xml version="1.0"?><worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1"><v>` + numText + `</v></c></row></sheetData></worksheet>`,
	}
	for k, v := range entries {
		w, err := zw.Create(k)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOpenMemoryDocumentPreviewAndRenderDocGrid(t *testing.T) {
	a := &state.App{}
	h := &Host{}
	raw := buildMinimalXLSXForPreview(t)

	if err := OpenMemoryDocumentPreview(a, h, "sess-1", "doc-abc", "budget.xlsx", raw); err != nil {
		t.Fatalf("OpenMemoryDocumentPreview failed: %v", err)
	}
	ids := h.sortedTabIDs()
	if len(ids) != 1 {
		t.Fatalf("expected 1 open preview tab, count=%d", len(ids))
	}
	tabID := ids[0]
	st := h.tabState(tabID)
	if st == nil || st.Mode != ModeDocument || !st.Visible {
		t.Fatalf("expected visible ModeDocument state, got %+v", st)
	}

	// 同 docID 再次打开应复用既有标签，不重复创建。
	if err := OpenMemoryDocumentPreview(a, h, "sess-1", "doc-abc", "budget.xlsx", raw); err != nil {
		t.Fatalf("reopen memory doc failed: %v", err)
	}
	if len(h.tabs) != 1 {
		t.Fatalf("expected tab reuse, got %d tabs", len(h.tabs))
	}

	// 无头渲染整个预览面板，验证 docgrid 渲染出工作表名、单元格内容与只读内存文档标识。
	ref := statewf.PanelTabRef{ID: tabID, Kind: string(state.PanelPreview), Owner: st.Owner}
	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPreviewPane(a, h, ref)
		})
	}, 640, 400)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	for _, want := range []string{"budget.xlsx", "预算", "项目名", "2048"} {
		if !tester.HasText(want) {
			t.Fatalf("preview pane missing %q, texts=%q", want, tester.Texts())
		}
	}
	assertPreviewSignalHygiene(t, tester)
}

func assertPreviewSignalHygiene(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if got := tester.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tester.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tester.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func TestHandleDocWebViewNavigateSecurityPolicy(t *testing.T) {
	var opened []string
	openFn := func(raw string) error {
		opened = append(opened, raw)
		return nil
	}

	// 1. about:blank 允许初始加载，不阻止也不触发外部打开
	evBlank := &mygo.NavigateEvent{URL: "about:blank", UserInitiated: false}
	handleDocWebViewNavigate(evBlank, openFn)
	if evBlank.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("about:blank should pass through, prevented=%v opened=%v", evBlank.DefaultPrevented(), opened)
	}

	// 2. 非用户触发的自动跳转必须拦截且绝不打开外链
	evAuto := &mygo.NavigateEvent{URL: "https://example.com/auto", UserInitiated: false}
	handleDocWebViewNavigate(evAuto, openFn)
	if !evAuto.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("non-user navigation must be blocked without opening, prevented=%v opened=%v", evAuto.DefaultPrevented(), opened)
	}

	// 3. 危险协议即使由用户点击也必须拦截且不打开
	evDanger := &mygo.NavigateEvent{URL: "file:///etc/passwd", UserInitiated: true}
	handleDocWebViewNavigate(evDanger, openFn)
	if !evDanger.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("file:// scheme must be blocked, prevented=%v opened=%v", evDanger.DefaultPrevented(), opened)
	}

	// 4. 用户主动点击 https:// 应阻止 WebView 内部导航并交给 OpenURL
	evUser := &mygo.NavigateEvent{URL: "https://plume.dev/docs", UserInitiated: true}
	handleDocWebViewNavigate(evUser, openFn)
	if !evUser.DefaultPrevented() || len(opened) != 1 || opened[0] != "https://plume.dev/docs" {
		t.Fatalf("user https click should prevent nav and route to OpenURL, prevented=%v opened=%v", evUser.DefaultPrevented(), opened)
	}
}

func TestOpenMemoryDocumentPreviewSessionIsolationNoLeak(t *testing.T) {
	a := &state.App{CurrentID: "sess-active"}
	h := &Host{}
	raw := buildMinimalXLSXForPreview(t)

	// 1. 后台会话 sess-bg 打开内存文档：不激活当前前台，归属 sess-bg 且 Visible=false。
	if err := OpenMemoryDocumentPreview(a, h, "sess-bg", "doc-shared", "bg.xlsx", raw); err != nil {
		t.Fatalf("bg OpenMemoryDocumentPreview failed: %v", err)
	}
	ids := h.sortedTabIDs()
	if len(ids) != 1 {
		t.Fatalf("expected 1 background tab, got %d", len(ids))
	}
	bgID := ids[0]
	bgSt := h.tabState(bgID)
	if bgSt == nil || bgSt.Visible || docMemorySessionID(bgSt) != "sess-bg" {
		t.Fatalf("后台会话内存文档应保持非激活且归属 sess-bg：st=%+v", bgSt)
	}

	// 同会话同 docID 再次打开应复用该会话内的既有标签
	if err := OpenMemoryDocumentPreview(a, h, "sess-bg", "doc-shared", "bg.xlsx", raw); err != nil {
		t.Fatalf("reopen bg doc failed: %v", err)
	}
	if len(h.tabs) != 1 {
		t.Fatalf("同会话同 docID 应复用标签，got=%d", len(h.tabs))
	}

	// 2. 当前激活会话 sess-active 打开同名 doc-shared，独立新建激活标签而不串扰 sess-bg。
	if err := OpenMemoryDocumentPreview(a, h, "sess-active", "doc-shared", "active.xlsx", raw); err != nil {
		t.Fatalf("active OpenMemoryDocumentPreview failed: %v", err)
	}
	ids = h.sortedTabIDs()
	if len(ids) != 2 {
		t.Fatalf("两个会话打开同 docID 应各自持有独立标签，got=%d", len(ids))
	}
	activeSt := h.tabState(ids[1])
	if activeSt == nil || !activeSt.Visible || activeSt.DocMemoryName != "active.xlsx" || docMemorySessionID(activeSt) != "sess-active" {
		t.Fatalf("当前会话应独立打开激活态 active.xlsx，got=%+v", activeSt)
	}
	if bgSt.DocMemoryName != "bg.xlsx" {
		t.Fatalf("sess-bg 的标签不应被覆盖，got=%q", bgSt.DocMemoryName)
	}
}

func TestLoadDiskDocumentPreviewZeroRaceWithCurrentID(t *testing.T) {
	dir := t.TempDir()
	xlsxPath := filepath.Join(dir, "sheet.xlsx")
	if err := os.WriteFile(xlsxPath, buildMinimalXLSXForPreview(t), 0o600); err != nil {
		t.Fatal(err)
	}
	uiQueue := make(chan func(), 16)
	a := &state.App{
		RT:        &state.Runtime{},
		CurrentID: "sess-doc-owner",
		Sessions:  []session.Summary{{ID: "sess-doc-owner", CWD: dir}},
	}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	h := &Host{NotifyPopoutWindows: func() {}}

	st := &TabState{
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-doc-owner"},
		Path:  xlsxPath,
	}
	h.setTabState(7, st)
	v := newView(a, h)
	v.loadFilePreview(st)

	// 加载飞行期间主线程切换 CurrentID，验证后台 loadDiskDocumentPreview 零 Data Race 且保留原所属会话。
	a.CurrentID = "sess-other"
	deadline := time.After(5 * time.Second)
	for st.Loading {
		select {
		case fn := <-uiQueue:
			fn()
		case <-deadline:
			t.Fatal("等待磁盘文档异步加载超时")
		}
	}
	if st.Mode != ModeDocument {
		t.Fatalf("磁盘 xlsx 应加载为 ModeDocument，got mode=%v err=%q", st.Mode, st.ErrText)
	}
	if gotSID := docMemorySessionID(st); gotSID != "sess-doc-owner" {
		t.Fatalf("异步加载应保留启动时捕获的所属会话 sess-doc-owner，got=%q", gotSID)
	}
}

func TestSameMemoryDocIDAcrossSessionsAndDisposeTabDocState(t *testing.T) {
	a := &state.App{CurrentID: "sess-a"}
	h := &Host{}
	rawA := buildCustomXLSXForPreview(t, "表A", "甲会话指标", "101")
	rawB := buildCustomXLSXForPreview(t, "表B", "乙会话指标", "202")

	// 1. 会话 A 与会话 B 先后打开相同 docID（"doc-dup"），必须按会话隔离新建独立标签与 TabState.Doc。
	if err := OpenMemoryDocumentPreview(a, h, "sess-a", "doc-dup", "report-a.xlsx", rawA); err != nil {
		t.Fatalf("sess-a open failed: %v", err)
	}
	a.CurrentID = "sess-b"
	if err := OpenMemoryDocumentPreview(a, h, "sess-b", "doc-dup", "report-b.xlsx", rawB); err != nil {
		t.Fatalf("sess-b open failed: %v", err)
	}
	ids := h.sortedTabIDs()
	if len(ids) != 2 {
		t.Fatalf("不同会话打开相同内存文档 ID 应隔离为 2 个独立标签，got=%d", len(ids))
	}
	idA, idB := ids[0], ids[1]
	stA, stB := h.tabState(idA), h.tabState(idB)
	if idA == idB || docMemorySessionID(stA) != "sess-a" || docMemorySessionID(stB) != "sess-b" {
		t.Fatalf("tabID 或归属会话隔离异常：tabA=(%d,%q) tabB=(%d,%q)",
			idA, docMemorySessionID(stA), idB, docMemorySessionID(stB))
	}
	if stA.Doc == nil || stB.Doc == nil || stA.Doc == stB.Doc {
		t.Fatalf("不同标签应独立保存各自的 TabState.Doc：stA=%+v stB=%+v", stA.Doc, stB.Doc)
	}

	// 2. Leaf.Dispose 判空安全且精确回收目标 tabID，不影响另一会话标签的渲染数据。
	leaf := NewLeaf(a, h)
	leaf.Dispose(9999)
	leaf.Dispose(idA)
	if h.tabState(idA) != nil || stA.Doc != nil || stA.DocMemoryBytes != nil {
		t.Fatalf("Dispose(%d) 后应清理并移除 tabA：stA=%+v", idA, stA)
	}
	if h.tabState(idB) == nil || stB.Doc == nil || stB.Doc.Preview == nil {
		t.Fatal("Dispose(idA) 不应误删 tabB 的文档预览状态")
	}

	refB := statewf.PanelTabRef{ID: idB, Kind: string(state.PanelPreview), Owner: stB.Owner}
	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPreviewPane(a, h, refB)
		})
	}, 640, 400)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	for _, want := range []string{"report-b.xlsx", "表B", "乙会话指标", "202"} {
		if !tester.HasText(want) {
			t.Fatalf("tabB 预览应完整保留乙会话表格内容 %q，texts=%q", want, tester.Texts())
		}
	}
	assertPreviewSignalHygiene(t, tester)
}

func TestPDFWebViewUntrustedOptionsAndNavigatePolicy(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "spec doc.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 验证 ensurePDFWebView 必须显式配置 PageOptions{Untrusted: true}
	var gotOpts mygo.WebViewOptions
	factoryCalled := false
	a := &state.App{CurrentID: "sess-pdf"}
	st := &TabState{
		Path: pdfPath,
		NewWebView: func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
			factoryCalled = true
			gotOpts = opts
			return nil, errors.New("headless stub")
		},
	}
	newView(a, nil).ensurePDFWebView(st)
	if !factoryCalled || !gotOpts.Page.Untrusted {
		t.Fatalf("ensurePDFWebView 必须传入 PageOptions{Untrusted: true}，called=%v opts=%+v", factoryCalled, gotOpts)
	}

	// 2. 验证 handlePDFWebViewNavigate 导航白名单策略
	var opened []string
	openFn := func(raw string) error {
		opened = append(opened, raw)
		return nil
	}

	targetURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(pdfPath), Fragment: "page=2"}).String()
	evSelf := &mygo.NavigateEvent{URL: targetURL, UserInitiated: false}
	handlePDFWebViewNavigate(evSelf, pdfPath, openFn)
	if evSelf.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("目标本地 PDF 自身及页内锚点应放行，prevented=%v opened=%v", evSelf.DefaultPrevented(), opened)
	}

	localhostURL := (&url.URL{Scheme: "file", Host: "localhost", Path: filepath.ToSlash(pdfPath), Fragment: "page=3"}).String()
	evLocalhost := &mygo.NavigateEvent{URL: localhostURL, UserInitiated: false}
	handlePDFWebViewNavigate(evLocalhost, pdfPath, openFn)
	if evLocalhost.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("file://localhost 同路径应放行，prevented=%v opened=%v", evLocalhost.DefaultPrevented(), opened)
	}

	// [R2-L1-05] 带非空远端 Host 的 file:// URL（Windows SMB UNC 绕过）即使 Path 与本地 PDF 相同也必须拦截。
	remoteHostURL := (&url.URL{Scheme: "file", Host: "attacker-smb.example", Path: filepath.ToSlash(pdfPath)}).String()
	evRemoteFile := &mygo.NavigateEvent{URL: remoteHostURL, UserInitiated: true}
	handlePDFWebViewNavigate(evRemoteFile, pdfPath, openFn)
	if !evRemoteFile.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("带远端 Host 的 file://%s 必须被拦截且绝不打开，prevented=%v opened=%v", "attacker-smb.example", evRemoteFile.DefaultPrevented(), opened)
	}

	evOtherFile := &mygo.NavigateEvent{URL: "file:///etc/passwd", UserInitiated: true}
	handlePDFWebViewNavigate(evOtherFile, pdfPath, openFn)
	if !evOtherFile.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("非目标本地 file:// 路径必须被拦截，prevented=%v opened=%v", evOtherFile.DefaultPrevented(), opened)
	}

	evAutoExt := &mygo.NavigateEvent{URL: "https://attacker.example/phish", UserInitiated: false}
	handlePDFWebViewNavigate(evAutoExt, pdfPath, openFn)
	if !evAutoExt.DefaultPrevented() || len(opened) != 0 {
		t.Fatalf("非用户点击的外链跳转必须被拦截且不打开，prevented=%v opened=%v", evAutoExt.DefaultPrevented(), opened)
	}

	evUserHTTP := &mygo.NavigateEvent{URL: "https://plume.dev/spec", UserInitiated: true}
	handlePDFWebViewNavigate(evUserHTTP, pdfPath, openFn)
	if !evUserHTTP.DefaultPrevented() || len(opened) != 1 || opened[0] != "https://plume.dev/spec" {
		t.Fatalf("用户点击 https 链接应阻止内嵌跳转并交由 OpenURL，prevented=%v opened=%v", evUserHTTP.DefaultPrevented(), opened)
	}
}
