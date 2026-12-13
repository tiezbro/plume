// editors_test.go 覆盖外部编辑器扫描、macOS .app 符号链接解析与编辑器图标解码。
package kit_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"plume/internal/app/state/kit"
)

func encodeEditorIconTestPNG(t *testing.T, size int, c color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败：%v", err)
	}
	return buf.Bytes()
}

func TestScanInstalledEditorsCapturesAppPath(t *testing.T) {
	installed := map[string]string{
		"visual studio code": "/Applications/Visual Studio Code.app",
		"xcode":              "/Applications/Xcode.app",
	}
	found := kit.ScanInstalledEditors(installed)
	byID := map[string]kit.DetectedEditor{}
	for _, ed := range found {
		byID[ed.ID] = ed
	}
	if ed, ok := byID["vscode"]; !ok || ed.AppPath != "/Applications/Visual Studio Code.app" {
		t.Fatalf("vscode AppPath 解析错误：ok=%v ed=%+v", ok, ed)
	}
	if ed, ok := byID["xcode"]; !ok || ed.AppPath != "/Applications/Xcode.app" {
		t.Fatalf("xcode AppPath 解析错误：ok=%v ed=%+v", ok, ed)
	}
}

func TestScanInstalledEditorsIncludesTerminalAndTextEditorTargets(t *testing.T) {
	installed := map[string]string{
		"ghostty":  "/Applications/Ghostty.app",
		"terminal": "/System/Applications/Utilities/Terminal.app",
		"textedit": "/System/Applications/TextEdit.app",
		"notepad":  `C:\Windows\System32\notepad.exe`,
	}
	found := kit.ScanInstalledEditors(installed)
	byID := map[string]kit.DetectedEditor{}
	for _, ed := range found {
		byID[ed.ID] = ed
	}
	if ed, ok := byID["ghostty"]; !ok || !ed.IsTerminal {
		t.Fatalf("应识别常见终端应用 Ghostty 并标记 IsTerminal=true：ok=%v ed=%+v", ok, ed)
	}
	if runtime.GOOS == "darwin" {
		if ed, ok := byID["terminal"]; !ok || !ed.IsTerminal {
			t.Fatalf("macOS 应识别系统 Terminal：ok=%v ed=%+v", ok, ed)
		}
		if _, ok := byID["textedit"]; !ok {
			t.Fatal("macOS 应识别系统 TextEdit")
		}
	}
	if runtime.GOOS == "windows" {
		if _, ok := byID["notepad"]; !ok {
			t.Fatal("Windows 应识别记事本 Notepad")
		}
	}
}

func TestInstalledEditorSnapshotsAreIndependent(t *testing.T) {
	installed := []kit.DetectedEditor{{ID: "zed"}, {ID: "vscode"}}
	t.Cleanup(kit.SetEditorsCacheForTest(installed))
	installed[0].ID = "changed"
	detected := kit.DetectInstalledEditors()
	detected[1].ID = "changed"
	cached, ready := kit.CachedInstalledEditors()
	if !ready || len(cached) != 2 || cached[0].ID != "zed" || cached[1].ID != "vscode" {
		t.Fatalf("外部修改污染编辑器缓存：ready=%t editors=%v", ready, cached)
	}
	cached[0].ID = "changed"
	if editor, ok := kit.PreferredEditorCachedFor(""); !ok || editor.ID != "zed" {
		t.Fatalf("缓存快照被写回：%+v", editor)
	}
}

func TestPreferredEditorSelection(t *testing.T) {
	t.Cleanup(kit.SetEditorsCacheForTest([]kit.DetectedEditor{{ID: "zed"}, {ID: "vscode"}}))
	for _, test := range []struct{ pref, want string }{
		{"", "zed"}, {" vscode ", "vscode"}, {"missing", "zed"}, {" reveal ", ""},
	} {
		for _, selectEditor := range []func(string) (kit.DetectedEditor, bool){kit.PreferredEditorFor, kit.PreferredEditorCachedFor} {
			editor, ok := selectEditor(test.pref)
			if editor.ID != test.want || ok != (test.want != "") {
				t.Fatalf("偏好 %q：got=(%q, %t) want=%q", test.pref, editor.ID, ok, test.want)
			}
		}
	}
	t.Cleanup(kit.SetEditorsCacheForTest(nil))
	if _, ok := kit.PreferredEditorFor("vscode"); ok {
		t.Fatal("空安装列表不应选中编辑器")
	}
}

func TestEnclosingMacAppBundleResolvesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("仅验证类 Unix 符号链接到 .app 包解析")
	}
	root := t.TempDir()
	binDir := filepath.Join(root, "Visual Studio Code.app", "Contents", "Resources", "app", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realBin := filepath.Join(binDir, "code")
	if err := os.WriteFile(realBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "code")
	if err := os.Symlink(realBin, linkPath); err != nil {
		t.Fatal(err)
	}
	got := kit.EnclosingMacAppBundle(linkPath)
	want, err := filepath.EvalSymlinks(filepath.Join(root, "Visual Studio Code.app"))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("kit.EnclosingMacAppBundle = %q, want %q", got, want)
	}
}

func TestHydrateEditorIconsDecodesMenuIconAndBitmap(t *testing.T) {
	validPNG := encodeEditorIconTestPNG(t, 32, color.NRGBA{R: 0x10, G: 0x90, B: 0xf0, A: 0xff})
	eds := []kit.DetectedEditor{
		{ID: "vscode", Name: "VS Code", AppPath: "/Applications/Visual Studio Code.app"},
		{ID: "xcode", Name: "Xcode", AppPath: "/Applications/Xcode.app"},
		{ID: "broken", Name: "Broken", AppPath: "/Applications/Broken.app"},
		{ID: "nopath", Name: "NoPath"},
	}

	var requested []string
	kit.HydrateEditorIcons(eds, func(path string, size int) ([]byte, error) {
		if size != kit.EditorIconPixels {
			t.Errorf("FileIcon size = %d, want %d", size, kit.EditorIconPixels)
		}
		requested = append(requested, path)
		switch path {
		case "/Applications/Visual Studio Code.app":
			return validPNG, nil
		case "/Applications/Xcode.app":
			return nil, errors.New("not found")
		default:
			return []byte("not-a-png"), nil
		}
	})

	if len(requested) != 3 {
		t.Fatalf("有 AppPath 的条目均应尝试加载图标，实际请求=%v", requested)
	}
	if eds[0].MenuIcon == nil || eds[0].Bitmap == nil {
		t.Fatalf("有效 PNG 应同时解码 MenuIcon 与 Bitmap：menu=%v bmp=%v", eds[0].MenuIcon, eds[0].Bitmap)
	}
	if eds[1].MenuIcon != nil || eds[1].Bitmap != nil {
		t.Fatalf("加载失败条目应降级为 nil 图标：%+v", eds[1])
	}
	if eds[2].MenuIcon != nil || eds[2].Bitmap != nil {
		t.Fatalf("损坏 PNG 应降级为 nil 图标：%+v", eds[2])
	}
	if eds[3].MenuIcon != nil || eds[3].Bitmap != nil {
		t.Fatalf("无 AppPath 条目不应生成图标：%+v", eds[3])
	}
}

func TestSelectPreferredEditorSkipsTerminalsAndPlainTextInAutoMode(t *testing.T) {
	onlyFallbackTargets := []kit.DetectedEditor{
		{ID: "terminal", Name: "Terminal", IsTerminal: true},
		{ID: "textedit", Name: "TextEdit", SkipAutoSelect: true},
		{ID: "notepad", Name: "Notepad", SkipAutoSelect: true},
	}
	t.Cleanup(kit.SetEditorsCacheForTest(onlyFallbackTargets))
	if ed, ok := kit.PreferredEditorFor(""); ok {
		t.Fatalf("自动模式不应选中终端或纯文本编辑器作为默认外部编辑器，got=%+v", ed)
	}
	if ed, ok := kit.PreferredEditorFor("missing-ide"); ok {
		t.Fatalf("原配置编辑器卸载后自动回退也不应劫持到终端或纯文本编辑器，got=%+v", ed)
	}
	if ed, ok := kit.PreferredEditorFor("terminal"); !ok || ed.ID != "terminal" {
		t.Fatalf("显式指定 terminal 时必须仍能命中：ok=%v ed=%+v", ok, ed)
	}
	if ed, ok := kit.PreferredEditorFor("textedit"); !ok || ed.ID != "textedit" {
		t.Fatalf("显式指定 textedit 时必须仍能命中：ok=%v ed=%+v", ok, ed)
	}

	mixed := append([]kit.DetectedEditor(nil), onlyFallbackTargets...)
	mixed = append(mixed, kit.DetectedEditor{ID: "vscode", Name: "VS Code"})
	kit.SetEditorsCacheForTest(mixed)
	if ed, ok := kit.PreferredEditorFor(""); !ok || ed.ID != "vscode" {
		t.Fatalf("存在代码编辑器时自动模式应跳过终端/纯文本并选中 vscode：ok=%v ed=%+v", ok, ed)
	}
}
