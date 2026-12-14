// panel_files_preview_regression_test.go 覆盖 P1-07 文件树与全量预览补齐的全部核心回归与安全边界。
package shell

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

func TestFilesPanelExtraRootCreateAndScopeSearch(t *testing.T) {
	h := newHarness(t)
	mainDir := t.TempDir()
	extraDir := t.TempDir()
	subA := filepath.Join(mainDir, "subA")
	subB := filepath.Join(mainDir, "subB")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subA, "needle.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subB, "needle.go"), []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := &panelfiles.TabState{RootPath: mainDir, ExtraRoots: []string{extraDir}}

	// 1. 支持向额外源目录新建文件与新建文件夹（BUG-7 回归）。
	st.CreatingFile = true
	st.CreatingDir = true
	st.CreateBaseDir = extraDir
	st.NewFileDraft = "nested/dir"
	panelfiles.CreateNewFileInFilesPanel(&h.app.App, &h.app.panels.files, st)
	if info, err := os.Stat(filepath.Join(extraDir, "nested", "dir")); err != nil || !info.IsDir() {
		t.Fatalf("应支持在额外源目录新建文件夹：err=%v", err)
	}

	st.CreatingFile = true
	st.CreatingDir = false
	st.CreateBaseDir = extraDir
	st.NewFileDraft = "nested/hello.txt"
	panelfiles.CreateNewFileInFilesPanel(&h.app.App, &h.app.panels.files, st)
	if _, err := os.Stat(filepath.Join(extraDir, "nested", "hello.txt")); err != nil {
		t.Fatalf("应支持在额外源目录新建文件：err=%v", err)
	}

	// 2. 拒绝向工作区外新建或把源根目录当作文件创建。
	outside := filepath.Join(t.TempDir(), "escape.txt")
	st.CreatingFile = true
	st.CreatingDir = false
	st.CreateBaseDir = mainDir
	st.NewFileDraft = outside
	panelfiles.CreateNewFileInFilesPanel(&h.app.App, &h.app.panels.files, st)
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("不应允许向所有源目录之外新建文件")
	}

	// 3. 范围搜索仅返回限定目录下的命中。
	st.SearchScope = subA
	st.Query = "needle"
	panelfiles.RunFilesSearch(&h.app.App, &h.app.panels.files, st)
	h.applyUntil("范围搜索完成", func() bool { return !st.Searching && len(st.SearchHits) > 0 })
	if len(st.SearchHits) != 1 || filepath.Dir(st.SearchHits[0].Path) != subA {
		t.Fatalf("范围搜索应仅返回 subA 下结果，got=%+v", st.SearchHits)
	}
}

func TestFilesPanelRenameCopyConflictAtomicRestoreAndDelete(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	srcFile := filepath.Join(root, "alpha.txt")
	dstDir := filepath.Join(root, "sub")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcFile, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &panelfiles.TabState{RootPath: root}

	// 打开预览标签，验证行内改名联动更新预览路径。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, srcFile)
	renamed := filepath.Join(root, "beta.txt")
	panelfiles.StartFilesRename(&h.app.App, &h.app.panels.files, st, srcFile)
	st.RenameDraft = "beta.txt"
	panelfiles.CommitFilesRename(&h.app.App, &h.app.panels.files, st)
	if _, err := os.Stat(renamed); err != nil {
		t.Fatalf("行内改名失败：%v", err)
	}
	foundRenamed := false
	for _, tab := range h.panelTabs() {
		if tab.Kind == string(state.PanelPreview) && filepath.Clean(h.panelTabTooltip(tab)) == filepath.Clean(renamed) {
			foundRenamed = true
		}
	}
	if !foundRenamed {
		t.Fatal("改名后应联动更新已打开预览标签的路径")
	}

	// 创建副本自动命名。
	panelfiles.DuplicateFilePaths(&h.app.App, &h.app.panels.files, st, []string{renamed})
	copy1 := filepath.Join(root, "beta copy.txt")
	if _, err := os.Stat(copy1); err != nil {
		t.Fatalf("应生成 beta copy.txt：%v", err)
	}
	panelfiles.DuplicateFilePaths(&h.app.App, &h.app.panels.files, st, []string{renamed})
	copy2 := filepath.Join(root, "beta copy 2.txt")
	if _, err := os.Stat(copy2); err != nil {
		t.Fatalf("应生成 beta copy 2.txt：%v", err)
	}

	// 根目录受保护且禁止将目录移入自身子目录。
	if workspace.IsProtectedRoot(st.AllRoots(), root) != true {
		t.Fatal("项目根目录应受保护")
	}
	if !workspace.IsSelfOrDescendant(root, dstDir) {
		t.Fatal("应识别把祖先目录移入子目录")
	}

	// 同名冲突弹确认框；确认替换覆写成功；失败时原子备份恢复原文件。
	conflictDst := filepath.Join(dstDir, "beta.txt")
	if err := os.WriteFile(conflictDst, []byte("old-target"), 0o644); err != nil {
		t.Fatal(err)
	}
	panelfiles.MoveOrCopyFilePaths(&h.app.App, &h.app.panels.files, st, []string{renamed}, dstDir, false, false)
	if h.app.MainWindow().Confirms.FileConflict == nil {
		t.Fatal("目标存在同名文件时应触发替换确认弹窗")
	}
	h.app.MainWindow().Confirms.FileConflict = nil
	panelfiles.MoveOrCopyFilePaths(&h.app.App, &h.app.panels.files, st, []string{renamed}, dstDir, false, true)
	gotBody, err := os.ReadFile(conflictDst)
	if err != nil || string(gotBody) != "v1" {
		t.Fatalf("确认替换后目标内容应为 v1，got=%q err=%v", gotBody, err)
	}

	// 验证 workspace.TransferWithAtomicBackup 失败恢复：用坏源（不存在）覆写已有目标，原目标必须保持完好。
	if err := workspace.TransferWithAtomicBackup(filepath.Join(root, "missing.txt"), conflictDst, false, true); err == nil {
		t.Fatal("复制不存在源应返回错误")
	}
	stillIntact, err := os.ReadFile(conflictDst)
	if err != nil || string(stillIntact) != "v1" {
		t.Fatalf("替换失败后应恢复原目标内容 v1，got=%q err=%v", stillIntact, err)
	}

	// 外部拖入复制到文件树。
	extFile := filepath.Join(t.TempDir(), "dropped.txt")
	if err := os.WriteFile(extFile, []byte("from-outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	st.SelectedPath = dstDir
	if !panelfiles.HandleFilesDropCopy(&h.app.App, &h.app.panels.files, st, []string{extFile}) {
		t.Fatal("外部拖入应复制文件进目标目录")
	}
	if _, err := os.Stat(filepath.Join(dstDir, "dropped.txt")); err != nil {
		t.Fatalf("未找到拖入复制后的文件：%v", err)
	}

	// 永久删除确认后删除磁盘文件并联动关闭已打开的预览标签。
	panelfiles.RequestPermanentDeleteFiles(&h.app.App, &h.app.panels.files, st, []string{renamed})
	if h.app.MainWindow().Confirms.FileDelete == nil {
		t.Fatal("永久删除应打开确认弹窗")
	}
	panelfiles.ConfirmPermanentDeleteFiles(&h.app.App, &h.app.panels.files)
	if _, err := os.Stat(renamed); !os.IsNotExist(err) {
		t.Fatalf("确认永久删除后文件应消失：err=%v", err)
	}
	for _, tab := range h.panelTabs() {
		if tab.Kind == string(state.PanelPreview) && filepath.Clean(h.panelTabTooltip(tab)) == filepath.Clean(renamed) {
			t.Fatal("永久删除文件后应自动关闭对应已打开预览标签")
		}
	}
}

func writeMinimalWAV(t *testing.T, path string) {
	t.Helper()
	// 16-bit mono 8000Hz，0.1 秒静音合法 WAV。
	const sampleRate = 8000
	const numSamples = 800
	dataSize := numSamples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], 1) // mono
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewSafePathDocumentMarkdownAudioAndPersistence(t *testing.T) {
	h := newHarness(t)
	wsRoot := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "readme.md")
	var longMD string
	longMD = "# Title\n\nSee `main.go`.\n\n"
	for i := 0; i < 80; i++ {
		longMD += "Line content for scrolling test.\n"
	}
	if err := os.WriteFile(outsideFile, []byte(longMD), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 允许工作区外本机文件，但拦截 UNC 网络共享与系统设备路径。
	if err := workspace.IsSafeLocalPreviewPath(outsideFile, []string{wsRoot}); err != nil {
		t.Fatalf("应允许只读预览工作区外本机普通文件：%v", err)
	}
	for _, blocked := range []string{`\\server\share\a.txt`, `//server/share/a.txt`, `/dev/null`, `/proc/self/environ`, `C:\tmp\CON.txt`} {
		if err := workspace.IsSafeLocalPreviewPath(blocked, []string{wsRoot}); err == nil {
			t.Fatalf("应拦截危险路径 %q", blocked)
		}
	}

	// 2. Markdown 文件预览使用文档专用选项，不注册对话文件签（CodeLink / LinkIcon 均为 nil）。
	m := locales.In("zh-Hans")
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, outsideFile)
	h.applyUntil("Markdown 预览加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeMarkdown
	})
	h.settle()
	mdTab, _ := h.activePanelTab()
	mdSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, mdTab.ID)
	if mdSnap.HasCodeLink || mdSnap.HasLinkIcon {
		t.Fatal("文件面板 Markdown 预览不得注册对话文件签（CodeLink/LinkIcon 应为 nil）")
	}

	// 3. 预览标签持久化并恢复滚动位置、Markdown 源码态与换行态。
	if err := h.tester.Click(m.PreviewMarkdownToggleLabel(m.PreviewMarkdownSource())); err != nil {
		t.Fatalf("点击切换 Markdown 源码模式失败：%v", err)
	}
	h.settle()
	if err := h.tester.Click(m.PreviewWrapLabel()); err != nil {
		t.Fatalf("点击关闭代码自动换行失败：%v", err)
	}
	h.settle()
	pr := h.panelRect()
	for range 8 {
		snap, _ := panelpreview.InspectTab(&h.app.panels.preview, mdTab.ID)
		if snap.ScrollY >= 148 {
			break
		}
		h.tester.Scroll(ui.Point{X: pr.X + pr.W*0.5, Y: pr.Y + pr.H*0.5}, 0, 120)
		h.tester.Frame()
	}
	h.settle()
	h.app.panelCtrl.PersistScope(h.app.CurrentID)
	saved := h.app.Prefs.PanelSessions[h.app.CurrentID]
	var savedBlob struct {
		FilePath   string  `json:"filePath"`
		ScrollY    float32 `json:"scrollY"`
		ShowSource bool    `json:"showSource"`
		Wrap       *bool   `json:"wrap"`
	}
	if len(saved.Tabs) != 1 || json.Unmarshal(saved.Tabs[0].RestoreBlob, &savedBlob) != nil ||
		!savedBlob.ShowSource || savedBlob.Wrap == nil || *savedBlob.Wrap || savedBlob.ScrollY < 140 {
		t.Fatalf("预览持久化应保存 showSource/wrap/scrollY，saved=%+v blob=%+v", saved.Tabs, savedBlob)
	}
	h.app.Prefs.PanelSessions["s-restore"] = saved
	h.app.CurrentID = "s-restore"
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-restore"})
	h.applyUntil("恢复预览加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeMarkdown
	})
	h.settle()
	restoredTab, _ := h.activePanelTab()
	restoredSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, restoredTab.ID)
	if !restoredSnap.ShowSource || restoredSnap.Wrap {
		t.Fatalf("恢复后 showSource/wrap 状态不符：showSource=%v wrap=%v", restoredSnap.ShowSource, restoredSnap.Wrap)
	}

	// 4. 纯音频预览走 mygo/audio 流式解码并在关闭标签时安全清理句柄。
	wavPath := filepath.Join(wsRoot, "tone.wav")
	writeMinimalWAV(t, wavPath)
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, wavPath)
	h.applyUntil("音频预览加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(wavPath) {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeAudio
	})
	audioTab, ok := h.activePanelTab()
	if !ok {
		t.Fatal("应存在激活音频预览标签")
	}
	audioSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, audioTab.ID)
	if !audioSnap.HasAudioPlayer {
		t.Fatal("合法 WAV 应成功打开 audio.Player")
	}
	panelframe.ForceClosePanelTab(&h.app.App, &h.app.panels.frame, audioTab.ID)
	h.settle()
	if afterAudio, exists := panelpreview.InspectTab(&h.app.panels.preview, audioTab.ID); exists || afterAudio.HasAudioPlayer || afterAudio.HasAudioFile {
		t.Fatalf("关闭音频预览标签后应释放并清空 audioPlayer 与 audioFile：exists=%v snap=%+v", exists, afterAudio)
	}
	_ = ui.KeyEnter
}

func TestFileTreeCaseOnlyRenameAllowed(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	orig := filepath.Join(root, "readme.txt")
	if err := os.WriteFile(orig, []byte("case-test"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &panelfiles.TabState{RootPath: root}
	panelfiles.StartFilesRename(&h.app.App, &h.app.panels.files, st, orig)
	st.RenameDraft = "README.txt"
	panelfiles.CommitFilesRename(&h.app.App, &h.app.panels.files, st)
	if st.RenamingPath != "" {
		t.Fatalf("纯大小写重命名不应被误判冲突而卡在编辑态，renamingPath=%q", st.RenamingPath)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "README.txt" {
		t.Fatalf("重命名后磁盘文件名应为 README.txt，entries=%v err=%v", entries, err)
	}
}

func TestFileTreeDragDownwardIntoSubdirWorks(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	topFile := filepath.Join(root, "a_top.txt")
	subDir := filepath.Join(root, "z_sub")
	if err := os.WriteFile(topFile, []byte("drag-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st := &panelfiles.TabState{RootPath: root, DragActivePath: topFile, DragSourcePaths: []string{topFile}}
	rows := []panelfiles.FlatFileRow{
		{Key: "node:" + topFile, Kind: panelfiles.FlatFileNode, Node: &panelfiles.FileTreeNode{Path: topFile, Name: "a_top.txt", IsDir: false}},
		{Key: "node:" + subDir, Kind: panelfiles.FlatFileNode, Node: &panelfiles.FileTreeNode{Path: subDir, Name: "z_sub", IsDir: true}},
	}
	frameRects := map[string]ui.Rect{
		topFile: {X: 10, Y: 40, W: 220, H: 26},
		subDir:  {X: 10, Y: 68, W: 220, H: 26},
	}

	// 1. 向下拖到位于起点下方的 z_sub 目录，完整 frameRects 必须命中 z_sub。
	panelfiles.FinalizeFileTreeDrag(&h.app.App, &h.app.panels.files, st, rows, frameRects, panelfiles.FileTreeDragSample{
		ActiveRendered: true, Held: true, PtrX: 80, PtrY: 80,
	})
	if st.DragHoverDir != subDir {
		t.Fatalf("向下拖拽到下方目录应命中 %q，实际=%q", subDir, st.DragHoverDir)
	}

	// 2. 水平拖出文件面板边界，应立即清空 dragHoverDir。
	panelfiles.FinalizeFileTreeDrag(&h.app.App, &h.app.panels.files, st, rows, frameRects, panelfiles.FileTreeDragSample{
		ActiveRendered: true, Held: true, PtrX: 400, PtrY: 80,
	})
	if st.DragHoverDir != "" {
		t.Fatalf("拖出面板边界后 dragHoverDir 应清空，实际=%q", st.DragHoverDir)
	}

	// 3. 重新对准 z_sub 并松手，应实际将文件移入 z_sub 且清空拖拽态。
	panelfiles.FinalizeFileTreeDrag(&h.app.App, &h.app.panels.files, st, rows, frameRects, panelfiles.FileTreeDragSample{
		ActiveRendered: true, Held: true, PtrX: 80, PtrY: 80,
	})
	panelfiles.FinalizeFileTreeDrag(&h.app.App, &h.app.panels.files, st, rows, frameRects, panelfiles.FileTreeDragSample{
		ActiveRendered: true, Held: false, Ended: true,
	})
	if st.DragActivePath != "" || st.DragHoverDir != "" {
		t.Fatalf("松手后拖拽态应彻底清空：active=%q hover=%q", st.DragActivePath, st.DragHoverDir)
	}
	if _, err := os.Stat(filepath.Join(subDir, "a_top.txt")); err != nil {
		t.Fatalf("向下拖拽松手后文件应已移入 z_sub：%v", err)
	}
}

func TestPreviewLargeFilesAndFallbackCategories(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()

	// 1. > 4 MiB 大日志默认以开头窗口打开，显示顶部横幅，支持点击「查看末尾」与「加载完整文件」。
	bigLog := filepath.Join(dir, "runtime.log")
	var sb strings.Builder
	sb.WriteString("LOG-HEAD-START\n")
	line := "2026-12-04 INFO 模拟高吞吐服务运行日志记录内容。\n"
	for sb.Len() < panelpreview.MaxPreviewFileBytes+128*1024 {
		sb.WriteString(line)
	}
	sb.WriteString("LOG-TAIL-FINAL\n")
	if err := os.WriteFile(bigLog, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, bigLog)
	h.applyUntil("大日志首段预览加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && snap.TextTruncated
	})
	h.settle()
	logTab, _ := h.activePanelTab()
	logSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, logTab.ID)
	if logSnap.TextSlice != panelpreview.SliceHead || !strings.Contains(logSnap.Text, "LOG-HEAD-START") {
		t.Fatalf("大日志默认应加载开头片段，slice=%v", logSnap.TextSlice)
	}
	if !h.tester.HasText(locales.PreviewLargeTextShowTail()) || !h.tester.HasText(locales.PreviewLargeTextLoadFull()) {
		t.Fatalf("大日志横幅应显示「查看末尾」和「加载完整文件」，画面上是 %q", h.tester.Texts())
	}

	if err := h.tester.Click(locales.PreviewLargeTextShowTail()); err != nil {
		t.Fatalf("点击「查看末尾」失败：%v", err)
	}
	h.applyUntil("大日志尾段预览加载完", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, logTab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && snap.TextSlice == panelpreview.SliceTail
	})
	h.settle()
	logSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, logTab.ID)
	if !strings.Contains(logSnap.Text, "LOG-TAIL-FINAL") || !h.tester.HasText(locales.PreviewLargeTextShowHead()) {
		t.Fatalf("切换末尾模式后应展示末尾内容和「查看开头」，画面上是 %q", h.tester.Texts())
	}

	// 追加新日志后点击顶栏「刷新文件预览」，应继续保持在末尾模式并立即可见新增尾部行。
	fAppend, err := os.OpenFile(bigLog, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fAppend.WriteString("LOG-TAIL-REFRESHED\n"); err != nil {
		_ = fAppend.Close()
		t.Fatal(err)
	}
	_ = fAppend.Close()
	if err := h.tester.Click(locales.PreviewReloadLabel()); err != nil {
		t.Fatalf("点击顶栏刷新按钮失败：%v", err)
	}
	h.applyUntil("末尾模式刷新加载完", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, logTab.ID)
		return ok && snap.Mode == panelpreview.ModeCode &&
			snap.TextSlice == panelpreview.SliceTail && strings.Contains(snap.Text, "LOG-TAIL-REFRESHED")
	})
	h.settle()

	if err := h.tester.Click(locales.PreviewLargeTextLoadFull()); err != nil {
		t.Fatalf("点击「加载完整文件」失败：%v", err)
	}
	h.applyUntil("大日志完整加载完成", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, logTab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && !snap.TextTruncated
	})
	h.settle()
	logSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, logTab.ID)
	if !strings.Contains(logSnap.Text, "LOG-HEAD-START") || !strings.Contains(logSnap.Text, "LOG-TAIL-REFRESHED") {
		t.Fatal("完整加载后应同时包含文件开头与最新末尾")
	}

	// 2. > 4 MiB 大 Markdown 无论截断态还是点击「加载完整文件」都走源码模式，避免卡死 Markdown 全量富文本渲染。
	bigMD := filepath.Join(dir, "huge.md")
	if err := os.WriteFile(bigMD, []byte("# Huge\n"+sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, bigMD)
	h.applyUntil("大 Markdown 源码窗口加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && snap.TextTruncated
	})
	h.settle()
	mdBigTab, _ := h.activePanelTab()
	if err := h.tester.Click(locales.PreviewLargeTextLoadFull()); err != nil {
		t.Fatalf("点击大 Markdown「加载完整文件」失败：%v", err)
	}
	h.applyUntil("大 Markdown 全量源码加载完", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, mdBigTab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && !snap.TextTruncated
	})
	h.settle()
	mdBigSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, mdBigTab.ID)
	if mdBigSnap.Mode != panelpreview.ModeCode {
		t.Fatalf("超过 4 MiB 的 Markdown 完整加载后仍应保持 ModeCode 源码模式，实际=%v", mdBigSnap.Mode)
	}

	// 3. 高分辨率大图降采样渲染，保留原图尺寸并显示「已缩放预览」。
	bigImg := filepath.Join(dir, "wallpaper.png")
	rawImg := image.NewRGBA(image.Rect(0, 0, 3200, 1600))
	rawImg.SetRGBA(0, 0, color.RGBA{R: 30, G: 144, B: 255, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, rawImg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigImg, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, bigImg)
	h.applyUntil("高分大图降采样加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeImage
	})
	h.settle()
	imgTab, _ := h.activePanelTab()
	imgSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, imgTab.ID)
	if !imgSnap.ImgScaled || imgSnap.ImgW != 3200 || imgSnap.ImgH != 1600 || !imgSnap.HasBitmap || imgSnap.BitmapW > 2400 || imgSnap.BitmapH > 2400 {
		t.Fatalf("高分大图应降采样到 ≤2400 并保留原图尺寸 3200x1600，got scaled=%v orig=%dx%d bmp=%dx%d",
			imgSnap.ImgScaled, imgSnap.ImgW, imgSnap.ImgH, imgSnap.BitmapW, imgSnap.BitmapH)
	}
	if !h.tester.HasText(locales.PreviewImageScaledMeta(3200, 1600)) {
		t.Fatalf("高分大图底部应显示原图尺寸与已缩放标注，画面上是 %q", h.tester.Texts())
	}

	// 4. 损坏 JPG 显示图片解码失败提示，不误报「不支持文本内嵌预览」。
	brokenJPG := filepath.Join(dir, "broken.jpg")
	if err := os.WriteFile(brokenJPG, []byte("not-a-jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, brokenJPG)
	h.applyUntil("损坏图片进入回退态", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeBinary
	})
	h.settle()
	brokenTab, _ := h.activePanelTab()
	brokenSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, brokenTab.ID)
	if brokenSnap.FallbackReason != panelpreview.FallbackImageDecodeFailed {
		t.Fatalf("损坏图片应设置 FallbackReason=FallbackImageDecodeFailed，实际=%v", brokenSnap.FallbackReason)
	}
	if !h.tester.HasText("无法解码此图片") || h.tester.HasText("不支持文本内嵌预览") {
		t.Fatalf("损坏图片不应误报文本内嵌预览提示，画面上是 %q", h.tester.Texts())
	}

	// 5. 真二进制文件准确显示二进制提示。
	binFile := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binFile, []byte{0x00, 0x01, 0x02, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, binFile)
	h.applyUntil("二进制文件进入回退态", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeBinary
	})
	h.settle()
	binTab, _ := h.activePanelTab()
	binSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, binTab.ID)
	if binSnap.FallbackReason != panelpreview.FallbackBinary || !h.tester.HasText("二进制文件") {
		t.Fatalf("二进制文件应准确归类并展示二进制提示，reason=%v texts=%q", binSnap.FallbackReason, h.tester.Texts())
	}
}
