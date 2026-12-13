package terminal

import (
	"os"
	"path/filepath"
	"testing"

	mygoterm "github.com/egoist/mygo/plugins/terminal"

	"plume/internal/app/state"
)

func TestNoSessionTerminalFallbackHomeDisablesFileLinkHighlightAndOpen(t *testing.T) {
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		t.Skip("cannot resolve user home dir")
	}
	var gotOpts mygoterm.Options
	a := &state.App{
		Panels: state.PanelHostState{
			NewTerminal: func(opts mygoterm.Options) (*mygoterm.Terminal, error) {
				gotOpts = opts
				return nil, os.ErrInvalid
			},
		},
	}
	tab := &state.PanelTab{Id: 1, Kind: state.PanelTerminal}
	StartTerminal(a, nil, tab)

	if !tab.DirIsFallbackHome {
		t.Fatal("无活动会话回退默认家目录时应置位 DirIsFallbackHome")
	}
	if gotOpts.OpenLink != nil {
		t.Fatal("无活动会话回退默认家目录时不应设置 terminal.Options.OpenLink，避免把家目录路径画成可点击链接")
	}
	v := &view{App: a, host: &Host{}}
	if v.handleTerminalOpenLink(tab, filepath.Join(homeDir, ".zshrc")) {
		t.Fatal("无活动会话回退默认家目录时 handleTerminalOpenLink 不应打开家目录路径")
	}

	// 重启恢复场景：即使旧配置里曾把家目录落盘到无会话终端的 tab.Dir，重启后仍必须保持家目录链接守卫。
	restoredHomeTab := &state.PanelTab{Id: 3, Kind: state.PanelTerminal, Dir: homeDir}
	gotOpts = mygoterm.Options{}
	StartTerminal(a, nil, restoredHomeTab)
	if !restoredHomeTab.DirIsFallbackHome {
		t.Fatal("无活动会话且 Dir 等于家目录的重启恢复终端应补标 DirIsFallbackHome")
	}
	if gotOpts.OpenLink != nil {
		t.Fatal("无活动会话且 Dir 等于家目录的重启恢复终端不应开启 OpenLink")
	}

	// 有显式工作目录或活动会话时，应正常开启 OpenLink。
	workDir := t.TempDir()
	tabWithDir := &state.PanelTab{Id: 2, Kind: state.PanelTerminal, Dir: workDir}
	gotOpts = mygoterm.Options{}
	StartTerminal(a, nil, tabWithDir)
	if tabWithDir.DirIsFallbackHome {
		t.Fatal("显式工作目录的终端不应标记 DirIsFallbackHome")
	}
	if gotOpts.OpenLink == nil {
		t.Fatal("存在工作目录的本地终端应启用 OpenLink")
	}
}
