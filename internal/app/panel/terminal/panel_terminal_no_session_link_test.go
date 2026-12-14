// panel_terminal_no_session_link_test.go 回归测试无活动会话回退默认家目录时禁用终端本地路径链接高亮与跳转。
package terminal

import (
	"os"
	"path/filepath"
	"testing"

	mygoterm "github.com/egoist/mygo/plugins/terminal"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
)

func TestNoSessionTerminalFallbackHomeDisablesFileLinkHighlightAndOpen(t *testing.T) {
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		t.Skip("cannot resolve user home dir")
	}
	var gotOpts mygoterm.Options
	a := &state.App{}
	h := &Host{
		NewTerminal: func(opts mygoterm.Options) (*mygoterm.Terminal, error) {
			gotOpts = opts
			return nil, os.ErrInvalid
		},
	}

	ref1 := statewf.PanelTabRef{ID: 1, Kind: "terminal"}
	StartTab(a, h, ref1, "")
	st1 := h.tab(1)
	if st1 == nil || !st1.DirIsFallbackHome {
		t.Fatal("无活动会话回退默认家目录时应置位 DirIsFallbackHome")
	}
	if gotOpts.OpenLink != nil {
		t.Fatal("无活动会话回退默认家目录时不应设置 terminal.Options.OpenLink，避免把家目录路径画成可点击链接")
	}
	if HandleTerminalOpenLink(a, h, 1, filepath.Join(homeDir, ".zshrc")) {
		t.Fatal("无活动会话回退默认家目录时 HandleTerminalOpenLink 不应打开家目录路径")
	}

	// 重启恢复场景：即使旧配置里曾把家目录落盘到无会话终端的 Dir，重启后仍必须保持家目录链接守卫。
	ref3 := statewf.PanelTabRef{ID: 3, Kind: "terminal"}
	gotOpts = mygoterm.Options{}
	StartTab(a, h, ref3, homeDir)
	st3 := h.tab(3)
	if st3 == nil || !st3.DirIsFallbackHome {
		t.Fatal("无活动会话且 Dir 等于家目录的重启恢复终端应补标 DirIsFallbackHome")
	}
	if gotOpts.OpenLink != nil {
		t.Fatal("无活动会话且 Dir 等于家目录的重启恢复终端不应开启 OpenLink")
	}

	// 有显式工作目录或活动会话时，应正常开启 OpenLink。
	workDir := t.TempDir()
	ref2 := statewf.PanelTabRef{ID: 2, Kind: "terminal"}
	gotOpts = mygoterm.Options{}
	StartTab(a, h, ref2, workDir)
	st2 := h.tab(2)
	if st2 == nil || st2.DirIsFallbackHome {
		t.Fatal("显式工作目录的终端不应标记 DirIsFallbackHome")
	}
	if gotOpts.OpenLink == nil {
		t.Fatal("存在工作目录的本地终端应启用 OpenLink")
	}
}
