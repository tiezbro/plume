// composer_commands_test.go 提供命令文件测试辅助函数，并验证斜杠命令触发边界、键盘导航、内置命令校验与实时模板展开。
package shell

import (
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

func writeTestCommandFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return full
}

func TestComposerCommandTriggerBoundariesAndMenuRanking(t *testing.T) {
	// 1. 触发词与边界校验。
	if got := chatcomposer.ParseComposerTrigger("`/cl", -1); got.Kind != state.TriggerNone {
		t.Fatalf("反引号内的 / 不应触发补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("看看 `foo $my", -1); got.Kind != state.TriggerNone {
		t.Fatalf("未闭合反引号内的 $ 不应触发补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("看看 `foo` $my", -1); got.Kind != state.TriggerDollar || got.Query != "my" {
		t.Fatalf("闭合反引号后的 $ 应正常触发：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("/clear", 3); got.Kind != state.TriggerNone {
		t.Fatalf("光标紧贴后续非空白字符时不应触发补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("/cl foo", 3); got.Kind != state.TriggerSlash || got.Query != "cl" {
		t.Fatalf("光标后为空白时应正常触发 / 补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("/a/b", -1); got.Kind != state.TriggerNone {
		t.Fatalf("含路径斜杠时不应触发命令补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("/中文", -1); got.Kind != state.TriggerNone {
		t.Fatalf("含中文字符时不应触发命令补全：got=%+v", got)
	}
	if got := chatcomposer.ParseComposerTrigger("/git:commit-v2_a", -1); got.Kind != state.TriggerSlash || got.Query != "git:commit-v2_a" {
		t.Fatalf("合法命名空间命令词应触发 / 补全：got=%+v", got)
	}

	// 条件空格插入校验。
	if next, cur := chatcomposer.ApplyCompletionInsert("/rev", 0, 4, "/review"); next != "/review " || cur != len([]rune("/review ")) {
		t.Fatalf("末尾插入应补空格：next=%q cur=%d", next, cur)
	}
	if next, cur := chatcomposer.ApplyCompletionInsert("/rev foo", 0, 4, "/review"); next != "/review foo" || cur != len([]rune("/review")) {
		t.Fatalf("后方已有空格时不应重复加空格：next=%q cur=%d", next, cur)
	}

	// 2. 四种来源标签 + 5 档相关性排序 + 空匹配不弹框 + 打开 / 强制现读磁盘。
	claudeHome := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	workDir := t.TempDir()
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)

	writeTestCommandFile(t, filepath.Join(workDir, ".plume", "commands"), "rev.md", "---\ndescription: 精确匹配\n---\nExact\n")
	writeTestCommandFile(t, filepath.Join(h.app.DataDir, "commands"), "review.md", "---\ndescription: 前缀匹配\nargument-hint: <file>\n---\nPrefix\n")
	writeTestCommandFile(t, filepath.Join(workDir, ".claude", "commands"), "git/revise.md", "---\ndescription: 分段前缀\n---\nSegPrefix\n")
	writeTestCommandFile(t, filepath.Join(claudeHome, "commands"), "myrev.md", "---\ndescription: 名称包含\n---\nContains\n")
	writeTestCommandFile(t, filepath.Join(workDir, ".plume", "commands"), "audit.md", "---\ndescription: 执行 rev 复核\n---\nDescMatch\n")

	h.tester.Frame()
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatal(err)
	}
	h.tester.Type("/")
	h.tester.Frame()
	h.applyUntil("加载四来源命令", func() bool { return !h.app.Composer.Ac.ExtCacheLoading && len(h.app.Composer.Ac.Commands) == 5 })
	h.tester.Frame()

	m := locales.In("zh")
	if !h.app.Composer.Ac.Open {
		t.Fatalf("输入 / 应弹出命令菜单")
	}
	for _, want := range []string{"/clear", "/commands", m.CmdSourceProject(), m.CmdSourcePersonal(), m.CmdSourceClaudeProject(), m.CmdSourceClaudePersonal()} {
		if !h.tester.HasText(want) {
			t.Fatalf("命令菜单应展示 %q，画面上是 %q", want, h.tester.Texts())
		}
	}
	if h.tester.HasText(m.CmdGroupCustom()) {
		t.Fatalf("极简命令菜单不应再渲染冗余分组标题 %q", m.CmdGroupCustom())
	}

	// 验证 5 档相关性排序：rev (0) > review (1) > git:revise (2) > myrev (3) > audit (4)。
	h.tester.Type("rev")
	h.tester.Frame()
	gotTitles := make([]string, len(h.app.Composer.Ac.Items))
	for i, it := range h.app.Composer.Ac.Items {
		gotTitles[i] = it.Title
	}
	wantTitles := []string{"/rev", "/review", "/git:revise", "/myrev", "/audit"}
	if strings.Join(gotTitles, ",") != strings.Join(wantTitles, ",") {
		t.Fatalf("5 档排序顺序错误：got=%v want=%v", gotTitles, wantTitles)
	}
	if h.tester.HasText(m.CmdGroupCustom()) {
		t.Fatalf("有筛选词时不应渲染分组标题 %q", m.CmdGroupCustom())
	}

	// 无匹配时不弹空菜单。
	h.tester.Type("zzzznotfound")
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatalf("无匹配命令时不应弹出空菜单：items=%+v", h.app.Composer.Ac.Items)
	}

	// 8s TTL 内在磁盘新建命令，清空并重新敲 / 应立即强制刷新。
	writeTestCommandFile(t, filepath.Join(workDir, ".plume", "commands"), "fresh-now.md", "---\ndescription: 新建命令\n---\nFresh\n")
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()
	h.tester.Type("/")
	h.tester.Frame()
	h.applyUntil("重开 / 立即现读新命令", func() bool {
		if h.app.Composer.Ac.ExtCacheLoading {
			return false
		}
		for _, c := range h.app.Composer.Ac.Commands {
			if c.Name == "fresh-now" {
				return true
			}
		}
		return false
	})
}

func TestComposerCommandKeyboardTabEnterEscapeAndArgHint(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	workDir := t.TempDir()
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)

	writeTestCommandFile(t, filepath.Join(workDir, ".plume", "commands"), "review.md", "---\ndescription: 审查文件\nargument-hint: <file>\n---\n审查目标：$1\n")
	writeTestCommandFile(t, filepath.Join(workDir, ".plume", "commands"), "git/commit.md", "---\ndescription: 生成提交\n---\n生成提交信息\n")

	chatcomposer.EnsureLocalExtensionsLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("预加载命令", func() bool { return !h.app.Composer.Ac.ExtCacheLoading && len(h.app.Composer.Ac.Commands) == 2 })

	// 1. Tab 仅补全填词（含条件空格），Escape 关闭菜单。
	h.tester.Frame()
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatal(err)
	}
	h.tester.Type("/rev")
	h.tester.Frame()
	if !h.app.Composer.Ac.Open {
		t.Fatal("输入 /rev 应打开补全菜单")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if h.app.Composer.Ac.Open {
		t.Fatal("按 Escape 应关闭补全菜单")
	}

	// 重新输入 /rev 按 Tab 补全成 "/review "，且输入框内不再渲染多余灰色参数提示行（需求 #007）。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()
	h.tester.Type("/rev")
	h.tester.Frame()
	h.tester.Key(0, ui.KeyTab)
	h.tester.Frame()
	if h.app.Composer.Input != "/review " {
		t.Fatalf("Tab 应补全为 \"/review \"，实际 %q", h.app.Composer.Input)
	}
	if h.tester.HasText("/review <file>") {
		t.Fatalf("需求 #007 移除输入框内冗余参数提示行后，不应再渲染 /review <file>，画面上是 %q", h.tester.Texts())
	}
	if name, hint, ok := chatcomposer.ActiveCommandArgHint(&h.app.App, &h.app.chat.composer, locales.In("zh")); !ok || name != "review" || hint != "<file>" {
		t.Fatalf("纯逻辑 ActiveCommandArgHint 应仍可解析 /review <file>：ok=%v name=%q hint=%q", ok, name, hint)
	}

	// 输入参数后，ActiveCommandArgHint 立即清空。
	h.tester.Type("main.go")
	h.tester.Frame()
	if _, _, ok := chatcomposer.ActiveCommandArgHint(&h.app.App, &h.app.chat.composer, locales.In("zh")); ok {
		t.Fatalf("输入参数后 ActiveCommandArgHint 应清空")
	}

	// 2. 未打全（/rev）按 Enter 仅补全为 "/review " 不发送。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()
	h.tester.Type("/rev")
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()
	if h.app.Composer.Input != "/review " || h.app.CurrentView() != nil {
		t.Fatalf("未打全按 Enter 应仅补全不发送：input=%q view=%v", h.app.Composer.Input, h.app.CurrentView())
	}

	// 3. 打全唯一末段 /commit（命中 git:commit）按 Enter 直接提交展开。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()
	h.tester.Type("/commit")
	h.tester.Frame()
	if !h.app.Composer.Ac.Open || len(h.app.Composer.Ac.Items) == 0 || h.app.Composer.Ac.Items[0].Title != "/git:commit" {
		t.Fatalf("输入 /commit 应高亮 /git:commit：open=%v items=%+v", h.app.Composer.Ac.Open, h.app.Composer.Ac.Items)
	}
	h.tester.Key(0, ui.KeyEnter)
	go func() {
		h.model.next <- "完成"
		close(h.model.next)
	}()
	h.applyUntil("唯一末段 /commit 直接提交并展开", func() bool {
		v := h.app.CurrentView()
		return v != nil && len(v.Messages) >= 2 && v.Messages[0].Text == "生成提交信息" && v.Messages[1].Done
	})
}

func TestComposerBuiltinClearAndCommandsValidation(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	// 故意不连 Magpie（无模型），验证内置命令不受模型缺失阻塞。
	s1 := seedTestSession(t, h, "已有会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}, Timestamp: time.Now().UnixMilli() - 2000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
	h.settle()

	m := locales.In("zh")

	// 1. /clear 带参数：弹 warning Toast，保留输入且不切换会话。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatal(err)
	}
	h.tester.Type("/clear extra")
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEnter)
	if h.app.CurrentID != s1.ID || h.app.Composer.Input != "/clear extra" {
		t.Fatalf("/clear 带参数应保留输入与当前会话：id=%q input=%q", h.app.CurrentID, h.app.Composer.Input)
	}
	if !h.tester.HasText(m.CmdNoArgs()) {
		t.Fatalf("/clear 带参数应渲染警告 Toast %q，画面上是 %q", m.CmdNoArgs(), h.tester.Texts())
	}
	// 同时直接核对 Toast 语义类型为 warning。
	h.app.PendingToasts = nil
	h.app.turns.SendFromComposer("/clear extra")
	if len(h.app.PendingToasts) == 0 || h.app.PendingToasts[0].Type != "warning" || h.app.PendingToasts[0].Title != m.CmdNoArgs() {
		t.Fatalf("/clear 带参数应产生 warning Toast：toasts=%+v", h.app.PendingToasts)
	}
	h.app.PendingToasts = nil

	// 2. /clear 带附件：未打全 /cl 按 Enter 先补全为 "/clear "，再按 Enter 执行校验弹 warning Toast 并保留输入与附件。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.app.Composer.Attachments = []state.PendingAttachment{{Id: "att-1", Name: "a.txt", TextBody: "abc"}}
	h.notifyAll()
	h.tester.Frame()
	h.tester.Type("/cl")
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()
	if h.app.CurrentID != s1.ID || h.app.Composer.Input != "/clear " || len(h.app.Composer.Attachments) != 1 {
		t.Fatalf("未打全 /cl 按 Enter 应仅补全为 \"/clear \"：id=%q input=%q atts=%d", h.app.CurrentID, h.app.Composer.Input, len(h.app.Composer.Attachments))
	}
	h.tester.Key(0, ui.KeyEnter)
	h.tester.Frame()
	if h.app.CurrentID != s1.ID || h.app.Composer.Input != "/clear " || len(h.app.Composer.Attachments) != 1 {
		t.Fatalf("/clear 带附件应保留输入与附件且不切会话：id=%q input=%q atts=%d", h.app.CurrentID, h.app.Composer.Input, len(h.app.Composer.Attachments))
	}
	if !h.tester.HasText(m.CmdNoFiles()) {
		t.Fatalf("/clear 带附件应渲染警告 Toast %q，画面上是 %q", m.CmdNoFiles(), h.tester.Texts())
	}
	h.app.PendingToasts = nil
	h.app.turns.SendFromComposer("/clear")
	if len(h.app.PendingToasts) == 0 || h.app.PendingToasts[0].Type != "warning" || h.app.PendingToasts[0].Title != m.CmdNoFiles() {
		t.Fatalf("/clear 带附件应产生 warning Toast：toasts=%+v", h.app.PendingToasts)
	}
	h.app.PendingToasts = nil
	h.app.Composer.Attachments = nil

	// 3. /commands 带参数：弹 error Toast，保留输入且不打开设置页。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()
	h.tester.Type("/commands extra")
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEnter)
	if h.app.Settings.SettingsOpen || h.app.Composer.Input != "/commands extra" {
		t.Fatalf("/commands 带参数不应打开设置页并应保留输入：open=%v input=%q", h.app.Settings.SettingsOpen, h.app.Composer.Input)
	}
	h.app.PendingToasts = nil
	h.app.turns.SendFromComposer("/commands extra")
	if len(h.app.PendingToasts) == 0 || h.app.PendingToasts[0].Type != "error" || h.app.PendingToasts[0].Title != m.CmdNoArgs() {
		t.Fatalf("/commands 带参数应产生 error Toast：toasts=%+v", h.app.PendingToasts)
	}
	h.app.PendingToasts = nil

	// 4. /commands 无参数（无模型也可执行）：清空输入框并打开设置页 commands 章节。
	h.app.Composer.PendingDraft = ""
	h.app.Composer.PendingDraftSet = true
	h.app.Composer.Input = ""
	h.notifyAll()
	h.tester.Frame()
	h.tester.Type("/commands")
	h.tester.Frame()
	h.tester.Key(0, ui.KeyEnter)
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SettingsSectionID("commands") || h.app.Composer.Input != "" {
		t.Fatalf("/commands 应清空输入并打开 commands 设置页：open=%v sec=%q input=%q", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection, h.app.Composer.Input)
	}
}

func expandCommandText(t *testing.T, a *state.App, raw string) string {
	t.Helper()
	snap, needsIO := chatcomposer.CaptureComposerExpandSnapshot(a, raw)
	if !needsIO {
		t.Fatalf("%q 应触发命令文件现读", raw)
	}
	res := chatcomposer.ExpandComposerTextWithSnapshot(raw, snap)
	if res.ErrMsg != "" {
		t.Fatalf("展开 %q 失败：%s", raw, res.ErrMsg)
	}
	return res.Text
}

func TestComposerFreshExpandPlaceholdersConflictAndUnreadable(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	workDir := t.TempDir()
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)

	// 1. 先预热空缓存，随后在磁盘新建多个命令，验证发送时现读生效。
	chatcomposer.EnsureLocalExtensionsLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("预热空命令缓存", func() bool { return !h.app.Composer.Ac.ExtCacheLoading && !h.app.Composer.Ac.ExtCacheAt.IsZero() })

	cmdDir := filepath.Join(workDir, ".plume", "commands")
	writeTestCommandFile(t, cmdDir, "tpl.md", "---\ndescription: 占位符测试\n---\nA=$1 B=$2 ALL=$ARGUMENTS AT=$@\n")
	writeTestCommandFile(t, cmdDir, "append.md", "请分析下面的内容")
	writeTestCommandFile(t, cmdDir, "git/commit.md", "git 提交模板：$ARGUMENTS")

	// 单遍防重替换：$1 包含 "$2" 字面量不被二次替换。
	gotTpl := expandCommandText(t, &h.app.App, `/tpl "$2" second`)
	if gotTpl != "A=$2 B=second ALL=\"$2\" second AT=\"$2\" second" {
		t.Fatalf("单遍占位符替换结果不符：got=%q", gotTpl)
	}

	// 无占位符模板末尾追加参数。
	gotAppend := expandCommandText(t, &h.app.App, "/append 这段改动")
	if gotAppend != "请分析下面的内容\n\n这段改动" {
		t.Fatalf("无占位符模板应末尾追加参数：got=%q", gotAppend)
	}

	// 唯一末段 /commit 命中 git:commit。
	gotUnique := expandCommandText(t, &h.app.App, "/commit 修复竞态")
	if gotUnique != "git 提交模板：修复竞态" {
		t.Fatalf("唯一末段 /commit 应展开 git:commit：got=%q", gotUnique)
	}

	// 双末段冲突（新增 svn/commit.md）原文照发。
	writeTestCommandFile(t, cmdDir, "svn/commit.md", "svn 提交模板：$ARGUMENTS")
	gotConflict := expandCommandText(t, &h.app.App, "/commit 修复竞态")
	if gotConflict != "/commit 修复竞态" {
		t.Fatalf("双末段冲突应原文照发：got=%q", gotConflict)
	}

	// 2. 不可读命令文件：通过 sendFromComposer 异步现读报错并恢复保留用户输入、附件与引文。
	if os.Geteuid() != 0 {
		brokenPath := writeTestCommandFile(t, cmdDir, "broken.md", "secret")
		if err := os.Chmod(brokenPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(brokenPath, 0o600) })

		h.app.Composer.Input = "/broken arg"
		h.app.Composer.Attachments = []state.PendingAttachment{{Id: "att-1", Name: "x.txt", TextBody: "hi"}}
		h.app.Composer.Quotes = []state.DraftQuote{{Id: "q-1", Text: "引文"}}
		h.app.PendingToasts = nil
		h.app.turns.SendFromComposer("/broken arg")
		var gotToast ui.Toast
		h.applyUntil("等待不可读命令报错并恢复草稿", func() bool {
			if !h.app.Composer.Ac.Expanding && len(h.app.PendingToasts) > 0 {
				gotToast = h.app.PendingToasts[0]
				return true
			}
			return false
		})
		if gotToast.Type != "error" || gotToast.Title == "" {
			t.Fatalf("不可读命令应弹 error Toast：got=%+v", gotToast)
		}
		if h.app.Composer.Input != "/broken arg" || len(h.app.Composer.Attachments) != 1 || len(h.app.Composer.Quotes) != 1 {
			t.Fatalf("不可读命令失败后应完整恢复用户输入/附件/引文：input=%q atts=%d quotes=%d", h.app.Composer.Input, len(h.app.Composer.Attachments), len(h.app.Composer.Quotes))
		}
	}
}
