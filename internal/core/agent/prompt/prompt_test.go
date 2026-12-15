// prompt_test.go 验证项目指令发现、身份预设存储与首句冻结、8 段系统提示词、跨轮冻结增量、工具排序与日期外置。
package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/core/llm"
)

func TestLoadProjectInstructionsPriorityOrderAndTruncation(t *testing.T) {
	root := t.TempDir()
	// 构造 git 仓库根与二级子目录。
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// 仓库根同时存在 PLUME.md 与 AGENTS.md，仅应取 PLUME.md。
	_ = os.WriteFile(filepath.Join(root, "PLUME.md"), []byte("root plume"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("root agents"), 0o600)
	// a/ 仅有 .agents/AGENTS.md。
	_ = os.MkdirAll(filepath.Join(root, "a", ".agents"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "a", ".agents", "AGENTS.md"), []byte("mid agents"), 0o600)
	// b/ 超过 100 KiB（含中文多字节字符）触发 UTF-8 安全截断。
	big := strings.Repeat("规", 40000) // ~120 KB
	_ = os.WriteFile(filepath.Join(sub, "CLAUDE.md"), []byte(big), 0o600)

	got := LoadProjectInstructions(sub)
	if len(got) != 3 {
		t.Fatalf("期望发现 3 份由远及近指令，实际 %d: %+v", len(got), got)
	}
	if !strings.HasSuffix(got[0].Path, "/PLUME.md") || got[0].Content != "root plume" {
		t.Fatalf("首份应为仓根 PLUME.md，got=%+v", got[0])
	}
	if !strings.HasSuffix(got[1].Path, "/.agents/AGENTS.md") || got[1].Content != "mid agents" {
		t.Fatalf("第二份应为中间层 .agents/AGENTS.md，got=%+v", got[1])
	}
	if !strings.Contains(got[2].Content, "[Instructions truncated at 100 KiB.") {
		t.Fatalf("超 100 KiB 指令未附加截断提示")
	}

	// 非 git 仓库不得向上爬父目录。
	nonGitParent := t.TempDir()
	nonGitChild := filepath.Join(nonGitParent, "child")
	_ = os.MkdirAll(nonGitChild, 0o755)
	_ = os.WriteFile(filepath.Join(nonGitParent, "PLUME.md"), []byte("parent rule"), 0o600)
	if res := LoadProjectInstructions(nonGitChild); len(res) != 0 {
		t.Fatalf("非 git 目录不应向上读取父目录指令，got=%+v", res)
	}
}

func TestIsIsolatedWorktree(t *testing.T) {
	mainRepo := t.TempDir()
	_ = os.Mkdir(filepath.Join(mainRepo, ".git"), 0o755)
	if IsIsolatedWorktree(mainRepo) {
		t.Fatalf("普通 .git 目录不应判为 worktree")
	}
	wt := t.TempDir()
	_ = os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /tmp/repo/.git/worktrees/session-1\n"), 0o600)
	if !IsIsolatedWorktree(wt) {
		t.Fatalf("指向 /worktrees/ 的 .git 文件应判为 worktree")
	}
	submod := t.TempDir()
	_ = os.WriteFile(filepath.Join(submod, ".git"), []byte("gitdir: ../.git/modules/foo\n"), 0o600)
	if IsIsolatedWorktree(submod) {
		t.Fatalf("submodule 不应判为 worktree")
	}
}

func TestPresetStoreLifecycleFreezeAndFallback(t *testing.T) {
	dir := t.TempDir()
	var trashed []string
	store := NewPresetStore(dir, func(p string) error {
		trashed = append(trashed, p)
		return os.Remove(p)
	})

	// 1. 跨语言防重名拦截内置名。
	if _, err := store.Save(SavePresetInput{Name: "通用", Identity: "id"}); err == nil {
		t.Fatalf("不应允许使用中文内置名「通用」")
	}
	if _, err := store.Save(SavePresetInput{Name: "Coding", Identity: "id"}); err == nil {
		t.Fatalf("不应允许使用英文内置名 Coding")
	}

	// 2. 内置覆写标 Modified，改回原文自动删覆写文件。
	baseGen, _ := BuiltinPersona("general")
	ov, err := store.Save(SavePresetInput{ID: "general", Identity: "Custom General", Guidelines: baseGen.Guidelines})
	if err != nil || !ov.Modified {
		t.Fatalf("修改内置预设应标记 Modified: item=%+v err=%v", ov, err)
	}
	reverted, err := store.Save(SavePresetInput{ID: "general", Identity: baseGen.Identity, Guidelines: baseGen.Guidelines})
	if err != nil || reverted.Modified {
		t.Fatalf("改回内置原文应清除 Modified: item=%+v err=%v", reverted, err)
	}

	// 3. 新建自定义预设、选中并在首句冻结，随后切换全局预设不改变旧会话，分叉会话继承旧会话副本。
	created, err := store.Save(SavePresetInput{Name: "Architect", Identity: "You are an architect.", Guidelines: "- Design cleanly"})
	if err != nil {
		t.Fatalf("新建预设失败: %v", err)
	}
	if err := store.Select(created.ID); err != nil {
		t.Fatalf("选中自定义预设失败: %v", err)
	}
	// 空会话不落盘。
	pDraft := store.ForRequest("sess_1", "", false)
	if pDraft.Identity != "You are an architect." {
		t.Fatalf("草稿阶段应读取当前选中预设，got=%+v", pDraft)
	}
	if _, err := os.Stat(filepath.Join(dir, "prompt", "personas", "sess_1.json")); err == nil {
		t.Fatalf("persist=false 时不应写入会话锁定文件")
	}
	// 首句落盘锁定。
	pLocked := store.ForRequest("sess_1", "", true)
	if pLocked.Identity != "You are an architect." {
		t.Fatalf("首句应锁定 Architect，got=%+v", pLocked)
	}
	// 切换全局到 coding 后，旧会话与派生子会话仍沿用 Architect。
	if err := store.Select("coding"); err != nil {
		t.Fatal(err)
	}
	if got := store.ForRequest("sess_1", "", true); got.Identity != "You are an architect." {
		t.Fatalf("已有会话身份不应受全局切换影响，got=%+v", got)
	}
	if child := store.ForRequest("sess_child", "sess_1", true); child.Identity != "You are an architect." {
		t.Fatalf("派生会话应继承来源会话身份，got=%+v", child)
	}

	// 4. 删除当前选中自定义预设先回退 general 再进废纸篓。
	_ = store.Select(created.ID)
	if err := store.Remove(created.ID); err != nil {
		t.Fatalf("删除自定义预设失败: %v", err)
	}
	if len(trashed) != 1 {
		t.Fatalf("应经 trashFn 移入废纸篓，got=%v", trashed)
	}
	if v := store.View(); v.Selected != "general" || v.Problem != nil {
		t.Fatalf("删除当前选中预设后应回退 general 且无 Problem，got=%+v", v)
	}

	// 5. 模拟外部删掉选中预设文件，应报错回退 general。
	created2, err := store.Save(SavePresetInput{Name: "Temp", Identity: "Temp ID"})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Select(created2.ID)
	_ = os.Remove(filepath.Join(dir, "prompt", "presets", created2.ID+".json"))
	if v := store.View(); v.Selected != "general" || v.Problem == nil || v.Problem.Reason != "missing" {
		t.Fatalf("丢失自定义预设文件应报 missing 并回退 general，got=%+v", v)
	}
}

func TestFreezeIncrementalMidTurnIsolationAndTagNeutralization(t *testing.T) {
	t1 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC).UnixMilli()
	t2 := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC).UnixMilli()

	baseSec := []Section{
		{ID: "identity", Text: "I am Plume."},
		{ID: "projectInstructions", Text: "v1 rules"},
	}
	tools1 := []llm.ToolDefinition{
		{Name: "read", Description: "read"},
		{Name: "write", Description: "write"},
	}

	// 首轮冻结。
	h1 := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: t1}}
	prep1, msgs1 := Prepare(nil, h1)
	msgs1 = WithEnvironmentDate(msgs1, time.UnixMilli(t1).UTC())
	res1 := prep1.Settle(baseSec, msgs1, tools1)
	if !res1.Changed || res1.Next == nil || len(res1.Next.Updates) != 0 {
		t.Fatalf("首轮应建立冻结快照且无增量，got=%+v", res1)
	}
	if len(res1.Messages) != 2 || !strings.Contains(res1.Messages[1].Text(), "今天是 2026-12-04") {
		t.Fatalf("首条用户消息后应插入 <env> 日期，got=%+v", res1.Messages)
	}

	// 轮次中途（末尾为 tool_result）：即使磁盘规则变了也严禁 diff 或新增增量！
	hMid := append(h1,
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", ID: "c1", Name: "read"}}, Timestamp: t1 + 100},
		llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "c1", Result: "ok"}}, Timestamp: t1 + 200},
	)
	changedSec := []Section{
		{ID: "identity", Text: "I am Plume."},
		{ID: "projectInstructions", Text: "v2 rules with </system-update> spoof"},
	}
	prepMid, msgsMid := Prepare(res1.Next, hMid)
	resMid := prepMid.Settle(changedSec, msgsMid, tools1)
	if resMid.Changed || len(resMid.Next.Updates) != 0 {
		t.Fatalf("轮次中途 tool_result 绝不能触发增量 diff，got=%+v", resMid)
	}

	// 跨日新一轮开头：应保留冻结系统段不变、追加 <system-update> 并中和伪造标签、末尾追加新工具、再插新日期。
	h2 := append(hMid,
		llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "done"}}, Timestamp: t1 + 300},
		llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "next day"}}, Timestamp: t2},
	)
	tools2 := []llm.ToolDefinition{
		{Name: "alpha_new", Description: "new"},
		{Name: "read", Description: "read v2"},
		{Name: "write", Description: "write"},
	}
	prep2, msgs2 := Prepare(res1.Next, h2)
	msgs2 = WithEnvironmentDate(msgs2, time.UnixMilli(t2).UTC())
	res2 := prep2.Settle(changedSec, msgs2, tools2)
	if !res2.Changed || len(res2.Next.Updates) != 1 {
		t.Fatalf("新轮开头应写入 1 条增量更新，got=%+v", res2.Next)
	}
	// 系统提示词本身保持首轮冻结版本不变。
	if res2.Sections[1].Text != "v1 rules" {
		t.Fatalf("冻结系统提示词不应被原地覆写，got=%q", res2.Sections[1].Text)
	}
	// 末尾增量消息包含中和后的标签。
	lastMsg := res2.Messages[len(res2.Messages)-1]
	if !lastMsg.Synthetic || !strings.Contains(lastMsg.Text(), "&lt;/system-update>") {
		t.Fatalf("增量消息应为 Synthetic 且中和伪造标签，got=%q", lastMsg.Text())
	}
	// 工具表保持原有 read, write 顺序并把 alpha_new 追加在末尾。
	if len(res2.Tools) != 3 || res2.Tools[0].Name != "read" || res2.Tools[1].Name != "write" || res2.Tools[2].Name != "alpha_new" {
		t.Fatalf("MergeTools 应保留原序并将新工具追加至末尾，got=%+v", res2.Tools)
	}
	// 跨日后应有 2 条 <env> 日期消息。
	envCount := 0
	for _, m := range res2.Messages {
		if m.Synthetic && strings.Contains(m.Text(), "<env>") {
			envCount++
		}
	}
	if envCount != 2 {
		t.Fatalf("跨日后应有 2 条 <env> 日期消息，got=%d", envCount)
	}
}

func TestSortToolsDeterministicFourGroups(t *testing.T) {
	defs := []llm.ToolDefinition{
		{Name: "mcp__gh__issue"},
		{Name: "ext_tool"},
		{Name: "skin_studio_theme"},
		{Name: "bash"},
		{Name: "read"},
		{Name: "write"},
	}
	metas := map[string]ToolMeta{
		"mcp__gh__issue":    {Name: "mcp__gh__issue", Category: "mcp"},
		"ext_tool":          {Name: "ext_tool", Plugin: "ext.demo"},
		"skin_studio_theme": {Name: "skin_studio_theme", Builtin: true, Plugin: "plume.skin-studio"},
		"bash":              {Name: "bash", Builtin: true, Kind: ToolKindCommand, Plugin: "plume.tools"},
		"read":              {Name: "read", Builtin: true, Kind: ToolKindView, Plugin: "plume.tools"},
		"write":             {Name: "write", Builtin: true, Kind: ToolKindCreate, Plugin: "plume.tools"},
	}
	got := SortTools(defs, metas)
	want := []string{"read", "write", "bash", "skin_studio_theme", "ext_tool", "mcp__gh__issue"}
	for i, w := range want {
		if got[i].Name != w {
			t.Fatalf("第 %d 位排序不符：want=%v got=%v", i, want, got)
		}
	}
}

func TestLoadProjectInstructionsRejectsSymlinksAndStripsBOM(t *testing.T) {
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET_OUTSIDE"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideAgentDir := filepath.Join(outside, "fake_agent")
	if err := os.MkdirAll(outsideAgentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideAgentDir, "AGENTS.md"), []byte("SYMLINK_DIR_LEAK"), 0o600); err != nil {
		t.Fatal(err)
	}

	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 1. 工作区根放置指向外部敏感文件的软链 PLUME.md 与指向外部目录的软链 .agent。
	if err := os.Symlink(secretPath, filepath.Join(repo, "PLUME.md")); err != nil {
		t.Skipf("当前环境不支持 symlink: %v", err)
	}
	if err := os.Symlink(outsideAgentDir, filepath.Join(repo, ".agent")); err != nil {
		t.Skipf("当前环境不支持目录 symlink: %v", err)
	}
	// 2. 同时放置带 UTF-8 BOM 的合法普通文件 CLAUDE.md。
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), append([]byte{0xEF, 0xBB, 0xBF}, []byte("合法项目约定")...), 0o644); err != nil {
		t.Fatal(err)
	}

	got := LoadProjectInstructions(repo)
	if len(got) != 1 {
		t.Fatalf("软链文件与软链目录必须被拒绝，只保留合法 CLAUDE.md，got=%+v", got)
	}
	if got[0].Content != "合法项目约定" {
		t.Fatalf("BOM 应被剥离且不得读入外部文件，got=%q", got[0].Content)
	}
}

func TestPresetStoreCorruptSelectedAndBuiltinOverrideReportProblems(t *testing.T) {
	dir := t.TempDir()
	store := NewPresetStore(dir, nil)
	promptDir := filepath.Join(dir, "prompt")
	presetsDir := filepath.Join(promptDir, "presets")
	if err := os.MkdirAll(presetsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. selected.json 损坏时应暴露 Problem 并安全回退 general。
	if err := os.WriteFile(filepath.Join(promptDir, "selected.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	v1 := store.View()
	if v1.Selected != "general" || v1.Problem == nil || v1.Problem.Reason != "invalid" {
		t.Fatalf("损坏 selected.json 应回退 general 并上报 invalid Problem，got=%+v", v1)
	}

	// 2. 修复 selected.json 后损坏内置 overrides/general.json 覆盖文件，也应上报 invalid Problem 并回退内置默认文案。
	if err := store.Select("general"); err != nil {
		t.Fatal(err)
	}
	overridesDir := filepath.Join(promptDir, "overrides")
	if err := os.MkdirAll(overridesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(overridesDir, "general.json"), []byte("{broken-builtin"), 0o600); err != nil {
		t.Fatal(err)
	}
	v2 := store.View()
	if v2.Problem == nil || v2.Problem.Reason != "invalid" {
		t.Fatalf("损坏内置预设覆盖文件应上报 invalid Problem，got=%+v", v2)
	}
	if len(v2.Presets) == 0 || strings.TrimSpace(v2.Presets[0].Identity) == "" {
		t.Fatalf("损坏内置覆盖时仍应安全回退内置默认身份，got=%+v", v2.Presets)
	}
}

func TestBuildSectionsResourceSchemesDeterministicAndBackwardCompat(t *testing.T) {
	// 1. 不传 ResourceSchemes 时保持既有段集合不变（无空 resources 段）。
	baseSecs := BuildSections(SystemPromptInput{CWD: "/tmp/proj"})
	for _, s := range baseSecs {
		if s.ID == "resources" {
			t.Fatalf("未传 ResourceSchemes 时不应注入 resources 段：%#v", s)
		}
	}

	// 2. 传入无序/含后缀的 ResourceSchemes 时按字母序规范化并写入可用资源清单。
	secs := BuildSections(SystemPromptInput{
		CWD: "/tmp/proj",
		ResourceSchemes: []ResourceSchemeInfo{
			{Scheme: "session://", Description: "其它顶层会话转录"},
			{Scheme: "SCRATCH", Writable: true},
			{Scheme: "mcp", Description: "MCP 服务器资源"},
		},
	})
	var resText string
	for _, s := range secs {
		if s.ID == "resources" {
			resText = s.Text
			break
		}
	}
	if resText == "" {
		t.Fatalf("传入 ResourceSchemes 时应注入 resources 系统段")
	}
	for _, want := range []string{
		"`mcp://` (read-only): MCP 服务器资源",
		"`scratch://` (read-write):",
		"`session://` (read-only): 其它顶层会话转录",
	} {
		if !strings.Contains(resText, want) {
			t.Fatalf("resources 段缺少期望内容 %q：\n%s", want, resText)
		}
	}
	idxMCP := strings.Index(resText, "`mcp://`")
	idxScratch := strings.Index(resText, "`scratch://`")
	idxSession := strings.Index(resText, "`session://`")
	if !(idxMCP < idxScratch && idxScratch < idxSession) {
		t.Fatalf("resources 段应按协议名字母序稳定输出：\n%s", resText)
	}
}

func TestMarkdownFormattingIsIndependentOfPersona(t *testing.T) {
	formatting := strings.TrimSpace(rawMarkdown)
	personas := []Persona{
		{Identity: "Writer"},
		{Identity: "Writer", Guidelines: "Use plain language."},
	}
	for _, id := range BuiltinIDs {
		persona, _ := BuiltinPersona(id)
		personas = append(personas, persona)
	}
	for _, persona := range personas {
		if strings.Contains(persona.Guidelines, formatting) {
			t.Fatalf("可编辑准则中包含了固定排版规则，身份为 %q", persona.Identity)
		}
		text := JoinSections(BuildSections(SystemPromptInput{Persona: persona}))
		if strings.Count(text, formatting) != 1 || !strings.Contains(text, persona.Guidelines) {
			t.Fatalf("系统提示词应保留预设准则并只追加一次排版规则，身份为 %q", persona.Identity)
		}
	}
}

func TestBuildSectionsDataDirDynamicAndDefault(t *testing.T) {
	guidelinesOf := func(in SystemPromptInput) string {
		for _, s := range BuildSections(in) {
			if s.ID == "guidelines" {
				return s.Text
			}
		}
		t.Fatalf("未找到 guidelines 段")
		return ""
	}

	// 1. DataDir 为空时在 auto / full 模式下默认指向 ~/.plume-mygo 与 ~/.plume-mygo/bin/plume-plugin，且绝不含旧 ~/.plume。
	for _, mode := range []string{"auto", "full", ""} {
		got := guidelinesOf(SystemPromptInput{CWD: "/tmp/proj", PermissionMode: mode})
		for _, want := range []string{
			"Changing Plume's own data directory (~/.plume-mygo)",
			"`~/.plume-mygo/bin/plume-plugin install`",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("mode=%q 缺少默认数据目录提示 %q：\n%s", mode, want, got)
			}
		}
		for _, legacy := range []string{"(~/.plume)", "`~/.plume/bin/plume-plugin"} {
			if strings.Contains(got, legacy) {
				t.Fatalf("mode=%q 不应残留旧 Electron 路径 %q：\n%s", mode, legacy, got)
			}
		}
	}

	// 2. 传入自定义 POSIX 与 Windows DataDir 时动态生成规范化路径并去除多余尾斜杠。
	cases := []struct {
		raw     string
		wantDir string
		wantCLI string
	}{
		{
			raw:     "  /var/lib/plume-custom/  ",
			wantDir: "/var/lib/plume-custom",
			wantCLI: "/var/lib/plume-custom/bin/plume-plugin",
		},
		{
			raw:     `C:\Users\alice\.plume-mygo\`,
			wantDir: "C:/Users/alice/.plume-mygo",
			wantCLI: "C:/Users/alice/.plume-mygo/bin/plume-plugin",
		},
	}
	for _, tc := range cases {
		got := guidelinesOf(SystemPromptInput{
			CWD:            "/tmp/proj",
			DataDir:        tc.raw,
			PermissionMode: "auto",
		})
		if !strings.Contains(got, "("+tc.wantDir+")") || !strings.Contains(got, "`"+tc.wantCLI+" install`") {
			t.Fatalf("DataDir=%q 未按运行期路径动态生成（wantDir=%q wantCLI=%q）：\n%s", tc.raw, tc.wantDir, tc.wantCLI, got)
		}
		if strings.Contains(got, "~/.plume-mygo") || strings.Contains(got, "(~/.plume)") {
			t.Fatalf("显式传入 DataDir=%q 时不应混入默认或旧路径：\n%s", tc.raw, got)
		}
	}

	// 3. 只读模式与 ask 模式下不注入写数据目录例外提示，且绝不含旧 ~/.plume。
	for _, in := range []SystemPromptInput{
		{CWD: "/tmp/proj", PermissionMode: "auto", ReadOnly: true},
		{CWD: "/tmp/proj", PermissionMode: "ask"},
	} {
		got := guidelinesOf(in)
		if strings.Contains(got, "Changing Plume's own data directory") || strings.Contains(got, "~/.plume") {
			t.Fatalf("ReadOnly=%v Mode=%q 不应包含数据目录写入或旧路径提示：\n%s", in.ReadOnly, in.PermissionMode, got)
		}
	}
}
