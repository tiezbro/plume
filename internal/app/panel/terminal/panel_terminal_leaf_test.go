// panel_terminal_leaf_test.go 覆盖终端叶子面板 statewf.LeafPanel 四方法生命周期、Owner 过户、Snapshot 脱敏与 Dispose 托管元数据清理。
package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	mygoterm "github.com/egoist/mygo/plugins/terminal"

	"plume/internal/app/state"
	stateprefs "plume/internal/app/state/prefs"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
)

func TestTerminalLeafLifecycleRestoreSnapshotSetVisibleDisposeAndOwnerUpdate(t *testing.T) {
	dir := t.TempDir()
	a := &state.App{}
	h := &Host{
		NewTerminal: func(opts mygoterm.Options) (*mygoterm.Terminal, error) {
			opts.Command = []string{"/bin/sh"}
			opts.Dir = dir
			opts.ShellIntegration = false
			return mygoterm.New(opts)
		},
	}
	leaf := NewLeaf(a, h)

	// 1. Restore 边界校验：非法 ref、不支持版本、畸形 JSON 必须拒绝且不污染私有表。
	if err := leaf.Restore(statewf.PanelTabRef{ID: 0, Kind: "terminal"}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("非法 tabID=0 的 Restore 应返回错误")
	}
	if err := leaf.Restore(statewf.PanelTabRef{ID: 1, Kind: ""}, statewf.PanelRestoreVersionV1, nil); err == nil {
		t.Fatal("空 Kind 的 Restore 应返回错误")
	}
	ref := statewf.PanelTabRef{
		ID:    7,
		Kind:  "terminal",
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "sess-a"},
	}
	if err := leaf.Restore(ref, 99, nil); err == nil {
		t.Fatal("不支持的 RestoreVersion 应返回错误")
	}
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, json.RawMessage(`{"dir":`)); err == nil {
		t.Fatal("非法 JSON RestoreBlob 应返回错误")
	}
	if h.tab(7) != nil {
		t.Fatal("失败的 Restore 不应残留 TabState")
	}

	// 2. 合法 v1 Restore 创建活 PTY，Snapshot 正确往返 dir 与 customTitle。
	blob := json.RawMessage(`{"dir":` + mustJSONQuote(t, dir) + `,"customTitle":"API Server"}`)
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, blob); err != nil {
		t.Fatalf("有效 v1 Restore 失败：%v", err)
	}
	st := h.tab(7)
	if st == nil || !HasLiveTerminal(h, 7) {
		t.Fatalf("Restore 后应建立活终端：st=%+v", st)
	}
	firstDone := st.Term.Done()
	if got := TabDisplayLabel(h, 7, locales.In("")); got != "API Server" {
		t.Fatalf("自定义标题应生效：got=%q", got)
	}
	st.Title = "node"
	if !NeedsCloseConfirm(a, h, 7) {
		t.Fatal("运行前台进程 node 时 NeedsCloseConfirm 应为 true")
	}
	if got := TabTooltip(h, 7); got != "node" {
		t.Fatalf("TabTooltip 应返回底层标题 node，got=%q", got)
	}
	if TabHandle(h, 7) == nil {
		t.Fatal("TabHandle 应返回非空元素指针")
	}

	snap, ok := leaf.Snapshot(7)
	if !ok {
		t.Fatal("Snapshot 应找到已恢复的终端标签")
	}
	if snap.Title != "API Server" || snap.RestoreVersion != statewf.PanelRestoreVersionV1 {
		t.Fatalf("Snapshot 元信息不符：%+v", snap)
	}
	var decoded terminalRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(snap.RestoreBlob, &decoded); err != nil {
		t.Fatalf("解码 Snapshot.RestoreBlob 失败：%v", err)
	}
	if decoded.Dir != dir || decoded.CustomTitle != "API Server" {
		t.Fatalf("Snapshot 载荷往返不符：%+v", decoded)
	}
	if _, ok := leaf.Snapshot(999); ok {
		t.Fatal("未知 tabID 的 Snapshot 应返回 false")
	}

	// 3. SetVisible(false/true)：隐藏清查找聚焦瞬态，但保持活 PTY 零中断。
	st.SearchFocusPending = true
	leaf.SetVisible(7, false)
	if st.Visible || st.SearchFocusPending {
		t.Fatalf("SetVisible(false) 应置 Visible=false 并清 SearchFocusPending：vis=%v focus=%v", st.Visible, st.SearchFocusPending)
	}
	select {
	case <-firstDone:
		t.Fatal("SetVisible(false) 严禁中断活 PTY")
	default:
	}
	if !HasLiveTerminal(h, 7) {
		t.Fatal("隐藏期间终端应保持存活")
	}
	leaf.SetVisible(7, true)
	if !st.Visible {
		t.Fatal("SetVisible(true) 应恢复 Visible=true")
	}

	// 4. 重复 Restore 同 ID 必须先停旧 PTY 再重启，无旧进程泄漏。
	if err := leaf.Restore(ref, statewf.PanelRestoreVersionV1, nil); err != nil {
		t.Fatalf("同 ID 重复 Restore 失败：%v", err)
	}
	select {
	case <-firstDone:
	case <-time.After(3 * time.Second):
		t.Fatal("同 ID 重复 Restore 未关闭旧 PTY")
	}
	secondDone := h.tab(7).Term.Done()

	// 5. UpdateTabOwner 支持草稿过户与跨窗切换。
	UpdateTabOwner(h, 7, statewf.PanelOwnerKey{
		WindowID:  state.PanelWindowID(3),
		SessionID: "sess-adopted",
	})
	if h.tab(7).Owner.SessionID != "sess-adopted" || !isPopoutOwner(h.tab(7).Owner) {
		t.Fatalf("UpdateTabOwner 未更新 Owner：%+v", h.tab(7).Owner)
	}

	// 6. Dispose 彻底关闭 PTY、删除表项且二次调用幂等。
	leaf.Dispose(7)
	select {
	case <-secondDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Dispose 应关闭底层 PTY")
	}
	if h.tab(7) != nil || HasLiveTerminal(h, 7) {
		t.Fatal("Dispose 后应从私有表移除该标签")
	}
	// 二次 Dispose 必须幂等不 panic。
	leaf.Dispose(7)
}

func TestTerminalLeafSnapshotOmitsFallbackHomeAndDisposeCleansExecutorMetadata(t *testing.T) {
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		t.Skip("cannot resolve user home dir")
	}

	a := &state.App{}
	h := &Host{
		NewTerminal: func(opts mygoterm.Options) (*mygoterm.Terminal, error) {
			return nil, os.ErrInvalid
		},
	}
	leaf := NewLeaf(a, h)

	// 1. 无会话空 blob 回退默认家目录时，Snapshot 必须把 dir 置空，避免把家目录落盘。
	draftRef := statewf.PanelTabRef{ID: 11, Kind: "terminal"}
	if err := leaf.Restore(draftRef, 0, nil); err != nil {
		t.Fatalf("空 blob Restore 失败：%v", err)
	}
	st := h.tab(11)
	if st == nil || !st.DirIsFallbackHome {
		t.Fatalf("空会话空目录应标记 DirIsFallbackHome：%+v", st)
	}
	snap, ok := leaf.Snapshot(11)
	if !ok {
		t.Fatal("Snapshot 应命中标签 11")
	}
	var decoded terminalRestoreBlobV1
	if err := stateprefs.DecodePanelRestoreBlob(snap.RestoreBlob, &decoded); err != nil {
		t.Fatalf("解码 Snapshot 失败：%v", err)
	}
	if decoded.Dir != "" {
		t.Fatalf("fallback home 不应写入 Snapshot.RestoreBlob.dir，got=%q", decoded.Dir)
	}
	leaf.Dispose(11)

	// 2. Dispose 同步清理 Executor 中关联的托管元数据并触发退出回调。
	frame := newFakePanelFrame(func() string { return a.CurrentID })
	a.CurrentID = "s1"
	execHost := frame.bindHost(&Host{})
	execLeaf := NewLeaf(a, execHost)
	exec := NewExecutorWithOptions(a, ExecutorOptions{
		Host:          execHost,
		PollInterval:  10 * time.Millisecond,
		DetectDialect: func() bgjobs.TerminalShellDialect { return bgjobs.TerminalShellPOSIX },
		CreateTerm: func(dir string, extraEnv map[string]string) (ptyTerm, error) {
			return newFakePTYTerm(dir, extraEnv), nil
		},
	})
	exitFired := 0
	res, err := exec.RunFromUIWithExit(context.Background(), bgjobs.TerminalRunOptions{
		SessionID: "s1",
		CWD:       t.TempDir(),
		Command:   "echo hi",
		Tag:       "dev",
	}, func(string, int) {
		exitFired++
	})
	if err != nil {
		t.Fatalf("RunFromUIWithExit 失败：%v", err)
	}
	panelID := frame.session("s1").tabIDs[0]
	execLeaf.Dispose(panelID)
	if exitFired != 1 {
		t.Fatalf("Leaf.Dispose 应清理关联托管元数据并触发 1 次退出回调，got=%d", exitFired)
	}
	if err := exec.StopTab("s1", res.TabID); !errors.Is(err, ErrTabNotFound) {
		t.Fatalf("Dispose 清理后 StopTab 应返回 ErrTabNotFound，got=%v", err)
	}
}

func mustJSONQuote(t *testing.T, v string) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
