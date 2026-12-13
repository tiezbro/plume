// panel_preview_header_test.go 验证预览顶栏路径面包屑边界、符号链接匹配与外部打开偏好路由。
package preview

import (
	"os"
	"path/filepath"
	"testing"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func TestPreviewHeaderCrumb(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "Users", "demo", "workspace")
	extra := filepath.Join(string(filepath.Separator), "Users", "demo", "assets")

	tests := []struct {
		name       string
		filePath   string
		roots      []string
		wantParent string
		wantBase   string
	}{
		{
			name:       "工作区根目录顶层文件展示根目录名",
			filePath:   filepath.Join(root, "wallpaper.jpg"),
			roots:      []string{root},
			wantParent: "workspace",
			wantBase:   "wallpaper.jpg",
		},
		{
			name:       "工作区嵌套子目录用斜杠间距连接",
			filePath:   filepath.Join(root, "internal", "app", "main.go"),
			roots:      []string{root},
			wantParent: "internal / app",
			wantBase:   "main.go",
		},
		{
			name:       "额外源文件夹内文件正确定位父目录",
			filePath:   filepath.Join(extra, "icons", "logo.svg"),
			roots:      []string{root, extra},
			wantParent: "icons",
			wantBase:   "logo.svg",
		},
		{
			name:       "工作区外本机文件展示上一级目录名",
			filePath:   filepath.Join(string(filepath.Separator), "tmp", "文件", "Mac笔记本壁纸.jpg"),
			roots:      []string{root},
			wantParent: "文件",
			wantBase:   "Mac笔记本壁纸.jpg",
		},
		{
			name:       "无工作区时仍展示上一级目录名",
			filePath:   filepath.Join(string(filepath.Separator), "var", "log", "app.log"),
			roots:      nil,
			wantParent: "log",
			wantBase:   "app.log",
		},
		{
			name:       "空路径安全返回空字符串",
			filePath:   "   ",
			roots:      []string{root},
			wantParent: "",
			wantBase:   "",
		},
		{
			name:       "文件恰好等于根目录时不重复输出相同父目录",
			filePath:   root,
			roots:      []string{root},
			wantParent: "",
			wantBase:   "workspace",
		},
		{
			name:       "系统根目录不出现重复斜杠",
			filePath:   string(filepath.Separator),
			roots:      []string{string(filepath.Separator)},
			wantParent: "",
			wantBase:   string(filepath.Separator),
		},
		{
			name:       "以双点开头的合法文件名不误判越界",
			filePath:   filepath.Join(root, "..notes.md"),
			roots:      []string{root},
			wantParent: "workspace",
			wantBase:   "..notes.md",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotParent, gotBase := previewHeaderCrumb(tc.filePath, tc.roots)
			if gotParent != tc.wantParent || gotBase != tc.wantBase {
				t.Fatalf("previewHeaderCrumb(%q) = (%q, %q), want (%q, %q)", tc.filePath, gotParent, gotBase, tc.wantParent, tc.wantBase)
			}
		})
	}
}

func TestPreviewHeaderCrumbResolvesSymlinkRoot(t *testing.T) {
	realDir := t.TempDir()
	sub := filepath.Join(realDir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(sub, "pic.png")
	if err := os.WriteFile(targetFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkParent := t.TempDir()
	linkRoot := filepath.Join(linkParent, "ws-link")
	if err := os.Symlink(realDir, linkRoot); err != nil {
		t.Skipf("当前环境不支持创建软链接：%v", err)
	}
	parent, base := previewHeaderCrumb(targetFile, []string{linkRoot})
	if parent != "sub" || base != "pic.png" {
		t.Fatalf("软链工作区下应正确算出子目录面包屑，got=(%q, %q)", parent, base)
	}
}

func TestPreviewShouldUseCodeEditorAndExternalOpen(t *testing.T) {
	if !previewShouldUseCodeEditor(state.PreviewCode) || !previewShouldUseCodeEditor(state.PreviewMarkdown) {
		t.Fatal("代码与 Markdown 预览应优先使用首选代码编辑器")
	}
	for _, mode := range []state.PreviewMode{state.PreviewImage, state.PreviewVideo, state.PreviewAudio, state.PreviewPDF, state.PreviewBinary} {
		if previewShouldUseCodeEditor(mode) {
			t.Fatalf("媒体/PDF/二进制模式 %v 不应交给代码编辑器打开", mode)
		}
	}

	var opened []string
	var revealed string
	app := &state.App{
		Host: state.HostBridgeState{
			RevealPathFn: func(path string) { revealed = path },
			OpenPathFn: func(path string) error {
				opened = append(opened, path)
				return nil
			},
		},
	}
	v := &view{App: app, host: &Host{}}
	m := locales.In("zh-Hans")

	// reveal 偏好或图片模式一律回落默认应用，避免把壁纸丢给代码编辑器。
	app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	if got := v.previewExternalOpenTooltip(m, state.PreviewCode); got != m.PreviewOpenDefault() {
		t.Fatalf("reveal 偏好下打开按钮 Tooltip 应为默认应用，got=%q", got)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	image, source := filepath.Join(dir, "a.jpg"), filepath.Join(dir, "b.go")
	for _, path := range []string{image, source} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	v.openPreviewExternally(&state.PreviewPanelState{Path: image, Mode: state.PreviewImage})
	v.openPreviewExternally(&state.PreviewPanelState{Path: source, Mode: state.PreviewCode})
	if len(opened) != 2 || opened[0] != image || opened[1] != source {
		t.Fatalf("默认打开钩子调用记录不符预期：%v", opened)
	}
	script := filepath.Join(dir, "task.sh")
	if err := os.WriteFile(script, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	v.openPreviewExternally(&state.PreviewPanelState{Path: script, Mode: state.PreviewCode})
	if len(opened) != 2 {
		t.Fatalf("脚本被传给默认应用：%v", opened)
	}
	if revealed != script {
		t.Fatalf("应在文件管理器定位脚本，实际为 %q", revealed)
	}
}

func TestPickPreviewFileFromTreeInPopoutSameFileDoesNotResetOrReload(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "same.go")
	if err := os.WriteFile(filePath, []byte("package same\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	st := &state.PreviewPanelState{
		Path:      filePath,
		RelPath:   "same.go",
		Mode:      state.PreviewCode,
		SizeBytes: info.Size(),
		ModTime:   info.ModTime(),
		Text:      "package same\n",
		LoadGen:   7,
	}
	tab := &state.PanelTab{Id: 1, Kind: state.PanelPreview, Preview: st}
	app := &state.App{}
	app.Panels.PanelWindows = []*state.PanelPopoutWindow{{Id: 1, Tab: tab}}
	v := &view{App: app, host: &Host{}}

	v.pickPreviewFileFromTree(tab, st, filePath)
	if st.Mode != state.PreviewCode {
		t.Fatalf("独立弹窗下拉树重复选中当前文件不应切回加载态，got mode=%v", st.Mode)
	}
	if st.LoadGen != 7 {
		t.Fatalf("独立弹窗下拉树重复选中当前未改动文件不应递增 LoadGen，got=%d want=7", st.LoadGen)
	}
	if st.ModTime.IsZero() {
		t.Fatal("独立弹窗下拉树重复选中当前文件不应清空 ModTime")
	}
}
