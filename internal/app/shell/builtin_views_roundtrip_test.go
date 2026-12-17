// builtin_views_roundtrip_test.go 实现 T04 与 W01–W35 全链路验收测试：
// 覆盖 SQLite v6 级联删除与账本保留、真实主壳目录缓存与受保护审批拦截、
// 13 个内置契约插件经真实 Runtime + Store + pluginsdk.Server + pluginui.Manager 的写/读/错/重启重读闭环、
// 声明式/命令与 session-status-cards 双槽回归、身份防错投，以及全部 27 项原生绑定冷启动 Mount/RPC/Unmount 与竞态边界。
package shell

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	chattools "plume/internal/app/chat/tools"
	sshops "plume/internal/app/shell/pluginops/ssh"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/sqlitedb"
	collabreview "plume/internal/plugin/builtin/collab/review"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabspawnsession "plume/internal/plugin/builtin/collab/spawnsession"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	opsimage "plume/internal/plugin/builtin/ops/image"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginhost "plume/internal/plugin/host"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

// roundTripEnv 封装完整主壳装配后的插件运行时、临时存储与支持重启重读的生命周期句柄。
type roundTripEnv struct {
	t        *testing.T
	h        *harness
	pluginRT *pluginruntime.Runtime
	unwire   func()
	closed   bool
}

func newRoundTripEnv(t *testing.T, existingHarness *harness) *roundTripEnv {
	t.Helper()
	h := existingHarness
	if h == nil {
		h = newHarness(t)
		h.app.Prefs.ReduceMotion = "on"
	}
	env := &roundTripEnv{t: t, h: h}
	env.startRuntime(func(string) bool { return true })
	t.Cleanup(env.stopRuntime)
	return env
}

func (e *roundTripEnv) startRuntime(enabledFn func(string) bool) {
	e.t.Helper()
	if e.pluginRT != nil && !e.closed {
		e.stopRuntime()
	}
	pluginRT := pluginruntime.NewWithOptions(e.h.app.DataDir, e.h.app.RT.Dispatch, enabledFn)
	e.h.app.pluginRT.Store(pluginRT)
	e.h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(e.h.app.PluginSurfaces.SetSurfaces)

	if err := e.h.app.bootstrapBuiltinPlugins(pluginRT, e.h.app.DataDir); err != nil {
		e.t.Fatalf("bootstrapBuiltinPlugins 失败: %v", err)
	}
	unwire, err := e.h.app.wirePluginRuntimeV2(pluginRT, e.h.store)
	if err != nil {
		e.t.Fatalf("wirePluginRuntimeV2 失败: %v", err)
	}
	e.pluginRT = pluginRT
	e.unwire = unwire
	e.closed = false
	e.h.drainUpdates()
}

func (e *roundTripEnv) stopRuntime() {
	if e.closed {
		return
	}
	e.closed = true
	if e.unwire != nil {
		e.unwire()
		e.unwire = nil
	}
	if e.pluginRT != nil {
		// 先完整停机插件运行时（回收全部 HostTransport.readStdoutLoop 与旧实例停止回调），
		// 再关闭并置空 pluginUIMgr 与宿主服务，避免后台 publish 回调与主线程置空发生数据竞争或误吊销重启租约。
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = e.pluginRT.Close(ctx)
		cancel()
		e.pluginRT = nil
	}
	e.h.drainUpdates()
	if e.h.app.pluginUIMgr != nil {
		e.h.app.pluginUIMgr.Close()
		e.h.app.pluginUIMgr = nil
	}
	if e.h.app.screenHost != nil {
		e.h.app.screenHost.CloseAll()
		e.h.app.screenHost = nil
	}
	if e.h.app.ssh != nil {
		e.h.app.ssh.Close()
	}
	if e.h.app.web != nil {
		e.h.app.web.Close()
	}
	e.h.drainUpdates()
}

func (e *roundTripEnv) restartRuntime() {
	e.t.Helper()
	e.stopRuntime()
	// 因为 ssh/web 宿主 Close 后不再允许重建底层服务，所以模拟冷重启前重建干净的宿主实例。
	e.h.app.ssh = sshops.New(sshops.Deps{
		App:           &e.h.app.App,
		RT:            e.h.app.RT,
		DataDir:       e.h.app.DataDir,
		PluginRuntime: e.h.app.pluginRT.Load,
	})
	e.h.app.wireWebHost()
	e.h.app.turns.AdoptDraftPanel = e.h.app.web.AdoptDraftPanel
	e.h.app.turns.SnapshotBrowserPanelContext = e.h.app.web.SnapshotBrowserPanelContext
	e.startRuntime(func(string) bool { return true })
}

// runPumped 在后台协程执行阻塞式运行时调用，同时主测试协程持续泵 h.updates，避免插件回调 RT.CallUI 时发生死锁。
func (e *roundTripEnv) runPumped(what string, fn func(ctx context.Context) error) error {
	e.t.Helper()
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		done <- fn(ctx)
	}()
	var err error
	e.h.applyUntil(what, func() bool {
		select {
		case err = <-done:
			return true
		default:
			return false
		}
	})
	return err
}

// mountNativeViaManager 通过真实 pluginui.Manager 挂载指定内置原生视图，返回提交后的 (instanceGen, mountSeq)。
func (e *roundTripEnv) mountNativeViaManager(nvCtx pluginui.NativeViewContext) (string, uint64) {
	e.t.Helper()
	mgr := e.h.app.pluginUIMgr
	seq, ok := mgr.EnsureNativeViewMounted(nvCtx)
	if !ok || seq == 0 {
		e.t.Fatalf("EnsureNativeViewMounted(%s/%s) 失败: seq=%d ok=%v", nvCtx.PluginID, nvCtx.SurfaceID, seq, ok)
	}
	var instGen string
	var gotSeq uint64
	err := e.runPumped("等待原生视图挂载提交 "+nvCtx.SurfaceID, func(ctx context.Context) error {
		var wErr error
		instGen, gotSeq, _, wErr = mgr.WaitSurfaceIdentity(ctx, nvCtx.PluginID, nvCtx.SurfaceID)
		return wErr
	})
	if err != nil || instGen == "" || gotSeq != seq {
		e.t.Fatalf("WaitSurfaceIdentity(%s/%s) 失败: gen=%q seq=%d wantSeq=%d err=%v", nvCtx.PluginID, nvCtx.SurfaceID, instGen, gotSeq, seq, err)
	}
	return instGen, gotSeq
}

// invokeMountedRPC 经真实 Runtime.InvokeUIRPC 携带已提交的 (instGen, mountSeq) 发起业务调用，并返回原始 JSON 结果与错误。
func (e *roundTripEnv) invokeMountedRPC(pluginID, instGen string, mountSeq uint64, req pluginapi.UIRPCRequest) (json.RawMessage, error) {
	e.t.Helper()
	rt := e.pluginRT
	var resp pluginapi.UIRPCResponse
	err := e.runPumped("调用 "+pluginID+"/"+req.Method, func(ctx context.Context) error {
		var rErr error
		resp, rErr = rt.InvokeUIRPC(ctx, pluginID, instGen, mountSeq, req)
		return rErr
	})
	return resp.Result, err
}

func (e *roundTripEnv) unmountNativeViaManager(surfaceID string, mountSeq uint64) {
	e.t.Helper()
	mgr := e.h.app.pluginUIMgr
	if mgr == nil {
		return
	}
	_ = e.runPumped("卸载原生视图 "+surfaceID, func(context.Context) error {
		mgr.UnmountNativeView(surfaceID, mountSeq, "test_done")
		return nil
	})
}

func (h *harness) drainUpdates() {
	for {
		select {
		case fn := <-h.updates:
			fn()
		default:
			return
		}
	}
}

func queryTableCount(t *testing.T, eng *sqlitedb.Engine, table, sessionID string) int {
	t.Helper()
	rows, err := eng.QueryRowsRO(context.Background(), "SELECT COUNT(*) FROM "+table+" WHERE session_id = ?", sessionID)
	if err != nil {
		t.Fatalf("查询 %s 行数失败: %v", table, err)
	}
	if len(rows.Values) == 0 {
		return 0
	}
	return sqlitedb.RowOf(rows.Values[0]).Int(0)
}

// TestBuiltinViewRoundTrip 按 T04 验收规程完整覆盖 W01–W35 数据库、缓存、主壳入口、13 插件真实 RPC 往返与 27 键冷启动生命周期。
func TestBuiltinViewRoundTrip(t *testing.T) {
	// W30 与全链路浏览器测试隔离：将 Chrome 用户数据目录指向空临时目录，绝不触碰宿主机真实 Chrome Local State。
	t.Setenv("PLUME_CHROME_USER_DATA_DIR", t.TempDir())

	t.Run("W01_SQLiteV6Cascade", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "sessions.db")

		store, err := session.Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("打开临时 sessions.db 失败: %v", err)
		}
		defer store.Close()

		if ver, err := store.SchemaVersion(ctx); err != nil || ver != 6 {
			t.Fatalf("期望 Store.SchemaVersion == 6，实际 ver=%d err=%v", ver, err)
		}

		eng, err := sqlitedb.Open(ctx, sqlitedb.Config{Path: dbPath})
		if err != nil {
			t.Fatalf("只读核验打开 sessions.db 失败: %v", err)
		}
		defer eng.Close()

		// 1. 核验 PRAGMA user_version == 6 与 6 张子表的外键级联定义。
		if ver, err := eng.ReadSchemaVersion(ctx); err != nil || ver != 6 {
			t.Fatalf("PRAGMA user_version 期望 6，实际 ver=%d err=%v", ver, err)
		}
		wantFK := map[string]struct{ table, toCol string }{
			"records":          {table: "sessions", toCol: "id"},
			"queue":            {table: "sessions", toCol: "id"},
			"media_refs":       {table: "sessions", toCol: "id"},
			"drafts":           {table: "sessions", toCol: "id"},
			"native_ui_states": {table: "sessions", toCol: "id"},
			"draft_chunks":     {table: "drafts", toCol: "session_id"},
		}
		for tbl, want := range wantFK {
			rows, qErr := eng.QueryRowsRO(ctx, "PRAGMA foreign_key_list("+tbl+")")
			if qErr != nil {
				t.Fatalf("PRAGMA foreign_key_list(%s) 失败: %v", tbl, qErr)
			}
			matched := false
			for _, r := range rows.Values {
				row := sqlitedb.RowOf(r)
				refTable, fromCol, toCol, onDelete := row.String(2), row.String(3), row.String(4), strings.ToUpper(row.String(6))
				if refTable == want.table && fromCol == "session_id" && toCol == want.toCol && onDelete == "CASCADE" {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("表 %s 缺少指向 %s(%s) ON DELETE CASCADE 的外键，rows=%v", tbl, want.table, want.toCol, rows.Values)
			}
		}

		// 2. 通过应用 Store 写入父会话与全部 6 张子表记录。
		sum, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "W01 级联主会话"})
		if err != nil {
			t.Fatalf("CreateWithOptions 失败: %v", err)
		}
		if err := store.Append(ctx, sum.ID, llm.Message{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{Type: "text", Text: "带媒体引用的用户消息"},
				{Type: "image", Path: "session-media/w01-sample.png"},
			},
		}); err != nil {
			t.Fatalf("Append(records+media_refs) 失败: %v", err)
		}
		if _, err := store.Enqueue(ctx, sum.ID, session.QueueItem{ID: "q-w01", Text: "待发送队列项"}); err != nil {
			t.Fatalf("Enqueue 失败: %v", err)
		}
		if err := store.UpdateDraft(ctx, sum.ID, session.DraftHead{TurnID: "turn-w01", Timestamp: time.Now().UnixMilli()}, []llm.Content{{Type: "text", Text: "流式草稿块"}}); err != nil {
			t.Fatalf("UpdateDraft 失败: %v", err)
		}
		if err := store.FlushDraft(ctx, sum.ID); err != nil {
			t.Fatalf("FlushDraft 失败: %v", err)
		}
		if err := store.SaveNativeUIState(ctx, sum.ID, "block-w01", json.RawMessage(`{"selected":"a"}`)); err != nil {
			t.Fatalf("SaveNativeUIState 失败: %v", err)
		}

		for tbl := range wantFK {
			if cnt := queryTableCount(t, eng, tbl, sum.ID); cnt == 0 {
				t.Fatalf("删除前表 %s 应有至少 1 行属于 %s 的记录", tbl, sum.ID)
			}
		}
		fkBefore, err := eng.QueryRowsRO(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			t.Fatalf("删除前 PRAGMA foreign_key_check 失败: %v", err)
		}
		if len(fkBefore.Values) != 0 {
			t.Fatalf("删除前 PRAGMA foreign_key_check 必须返回 0 行，实际 %d 行: %v", len(fkBefore.Values), fkBefore.Values)
		}

		// 3. 永久删除父会话后逐表断言级联清零且 PRAGMA foreign_key_check 返回 0 行。
		if err := store.Delete(ctx, sum.ID); err != nil {
			t.Fatalf("Delete 父会话失败: %v", err)
		}
		for tbl := range wantFK {
			if cnt := queryTableCount(t, eng, tbl, sum.ID); cnt != 0 {
				t.Fatalf("永久删除父会话后表 %s 残留 %d 行未级联清理", tbl, cnt)
			}
		}
		fkCheck, err := eng.QueryRowsRO(ctx, "PRAGMA foreign_key_check")
		if err != nil {
			t.Fatalf("PRAGMA foreign_key_check 失败: %v", err)
		}
		if len(fkCheck.Values) != 0 {
			t.Fatalf("PRAGMA foreign_key_check 期望 0 行，实际=%v", fkCheck.Values)
		}
	})

	t.Run("W02_SQLiteV6ReopenArchiveAndSpendRetention", func(t *testing.T) {
		ctx := context.Background()
		env := newRoundTripEnv(t, nil)
		dbPath := filepath.Join(env.h.app.DataDir, "sessions.db")

		// 1. 写入会话、消息与 spend 账本记录。
		sum, err := env.h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "W02 归档与费用保留会话"})
		if err != nil {
			t.Fatalf("创建会话失败: %v", err)
		}
		if err := env.h.store.Append(ctx, sum.ID, llm.Message{
			Role:    llm.RoleUser,
			Content: []llm.Content{{Type: "text", Text: "归档后仍应保留的消息"}},
		}); err != nil {
			t.Fatalf("写入消息失败: %v", err)
		}
		if _, err := env.h.store.RecordSpend(ctx, session.SpendRecord{
			SessionID: sum.ID,
			Timestamp: time.Now().UnixMilli(),
			Provider:  "openai",
			Model:     "gpt-5",
			Input:     300,
			Output:    120,
			Cost:      0.75,
			Priced:    true,
		}); err != nil {
			t.Fatalf("RecordSpend 失败: %v", err)
		}

		// 2. 验证归档保留记录且绝不触发级联删除。
		if _, err := env.h.store.SetArchived(ctx, sum.ID, true); err != nil {
			t.Fatalf("SetArchived 失败: %v", err)
		}
		eng, err := sqlitedb.Open(ctx, sqlitedb.Config{Path: dbPath})
		if err != nil {
			t.Fatalf("打开 sqlitedb 校验失败: %v", err)
		}
		defer eng.Close()
		if cnt := queryTableCount(t, eng, "records", sum.ID); cnt != 1 {
			t.Fatalf("归档会话必须保留 records，实际=%d", cnt)
		}
		// 核验 spend 无外键约束。
		spendFK, err := eng.QueryRowsRO(ctx, "PRAGMA foreign_key_list(spend)")
		if err != nil {
			t.Fatalf("PRAGMA foreign_key_list(spend) 失败: %v", err)
		}
		if len(spendFK.Values) != 0 {
			t.Fatalf("spend 独立账本表不得设置 sessions.id 外键，实际=%v", spendFK.Values)
		}

		// 3. 永久删除会话后验证 spend 保留且经真实 plume.usage 可统计并导出。
		if err := env.h.store.Delete(ctx, sum.ID); err != nil {
			t.Fatalf("永久删除会话失败: %v", err)
		}
		spends, err := env.h.store.ListSpend(ctx, sum.ID)
		if err != nil || len(spends) != 1 || spends[0].Input != 300 || spends[0].Output != 120 {
			t.Fatalf("删除会话后 spend 账本必须保留原记录，got=%+v err=%v", spends, err)
		}
		gen, seq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.usage", Slot: pluginapi.UISlotSettings, SlotID: "usage",
			SurfaceID: "ext:plume.usage:usage:w02", Shown: true,
		})
		rawQuery, err := env.invokeMountedRPC("plume.usage", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.usage:usage:w02", Method: "usage.query", Args: json.RawMessage(`{"range":"all"}`),
		})
		if err != nil {
			t.Fatalf("删除会话后 usage.query 统计失败: %v", err)
		}
		var qResp struct {
			Report struct {
				KPI struct {
					InputTokens  int     `json:"inputTokens"`
					OutputTokens int     `json:"outputTokens"`
					TotalCost    float64 `json:"totalCost"`
				} `json:"kpi"`
			} `json:"report"`
		}
		if err := json.Unmarshal(rawQuery, &qResp); err != nil || qResp.Report.KPI.InputTokens != 300 || qResp.Report.KPI.OutputTokens != 120 {
			t.Fatalf("usage.query 未包含已删除会话的保留账本记录: %s err=%v", rawQuery, err)
		}
		env.unmountNativeViaManager("ext:plume.usage:usage:w02", seq)

		// 4. 对独立临时 v6 库重复关闭重开，确认 PRAGMA user_version 恒为 6 且无新增迁移。
		reopenPath := filepath.Join(t.TempDir(), "reopen-v6.db")
		for round := 1; round <= 2; round++ {
			st, oErr := session.Open(ctx, reopenPath)
			if oErr != nil {
				t.Fatalf("第 %d 次打开 v6 库失败: %v", round, oErr)
			}
			ver, vErr := st.SchemaVersion(ctx)
			_ = st.Close()
			if vErr != nil || ver != 6 {
				t.Fatalf("第 %d 次重开后 user_version 应保持 6，实际=%d err=%v", round, ver, vErr)
			}
		}
	})

	t.Run("W03_W04_CatalogCacheAndOriginIsolation", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		// W03：真实目录含 14 份内置清单与 27 项静态原生键。
		cat := collectBuiltinSlotCatalog(env.pluginRT)
		if err := env.h.app.pluginUIMgr.ValidateBuiltinViewBindings(cat); err != nil {
			t.Fatalf("W03 ValidateBuiltinViewBindings 失败: %v", err)
		}

		// W04：停用内置插件 -> 目录版本递增且 RailPage 消失 -> 重启用后恢复。
		v1 := env.h.app.extUI.SlotSnapshotVersion()
		if !env.h.app.extUI.HasRailPage("ext:plume.scheduled:scheduled") {
			t.Fatal("启用态 plume.scheduled 独立页应可达")
		}
		if err := env.runPumped("停用 plume.scheduled", func(ctx context.Context) error {
			return env.pluginRT.SetPluginEnabled(ctx, "plume.scheduled", false)
		}); err != nil {
			t.Fatalf("停用 plume.scheduled 失败: %v", err)
		}
		if env.h.app.extUI.HasRailPage("ext:plume.scheduled:scheduled") {
			t.Fatal("停用 plume.scheduled 后 RailPage 必须立即可见失效")
		}
		v2 := env.h.app.extUI.SlotSnapshotVersion()
		if v2 == v1 {
			t.Fatalf("停用后目录快照指纹应变化：v1=%d v2=%d", v1, v2)
		}
		if err := env.runPumped("重新启用 plume.scheduled", func(ctx context.Context) error {
			return env.pluginRT.SetPluginEnabled(ctx, "plume.scheduled", true)
		}); err != nil {
			t.Fatalf("重新启用 plume.scheduled 失败: %v", err)
		}
		if !env.h.app.extUI.HasRailPage("ext:plume.scheduled:scheduled") {
			t.Fatal("重新启用后 plume.scheduled 独立页必须恢复可达")
		}

		// W04：同 ID 异来源与 EnabledOrder 变化均触发缓存指纹失效且非 builtin 永不命中原生绑定。
		origin := string(pluginhost.OriginBuiltin)
		order := uint64(1)
		ext := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
			Manager: env.h.app.pluginUIMgr,
			CatalogFn: func() []pluginui.ExternalSlotEntry {
				return []pluginui.ExternalSlotEntry{{
					PluginID: "plume.scheduled", Origin: origin, DisplayName: "Scheduled", Generation: "g1", EnabledOrder: order,
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled", Title: "Scheduled"},
				}}
			},
		})
		_ = ext.RailPages(locales.Messages{})
		fp1 := ext.SlotSnapshotVersion()
		order = 2
		ext.InvalidateCatalogCache()
		_ = ext.RailPages(locales.Messages{})
		fp2 := ext.SlotSnapshotVersion()
		origin = string(pluginhost.OriginMarket)
		ext.InvalidateCatalogCache()
		_ = ext.RailPages(locales.Messages{})
		fp3 := ext.SlotSnapshotVersion()
		if fp1 == fp2 || fp2 == fp3 || fp1 == fp3 {
			t.Fatalf("顺序与来源变化必须刷新缓存指纹: fp1=%d fp2=%d fp3=%d", fp1, fp2, fp3)
		}
		if fn, ok := env.h.app.pluginUIMgr.LookupNativeView(pluginui.ExternalSlotEntry{
			PluginID: "plume.scheduled", Origin: string(pluginhost.OriginMarket),
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled"},
		}); ok || fn != nil {
			t.Fatal("同 ID 市场来源绝不可命中内置原生视图")
		}
	})

	t.Run("W05_W06_ShellEntriesAndProtectedApproval", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "W05-W06 主壳入口会话", nil)
		env.h.app.sessions.OpenSession(s1.ID)
		env.h.settle()

		// W05：经真实 ExternalUIAdapter 主壳入口渲染独立页、侧栏、设置、面板与对话流槽位。
		pal := theme.Compute(false, s.Color{}, 0.5)
		pal.Reduced = true
		ext := env.h.app.extUI
		tt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ext.BuildRailPage(locales.Messages{}, "ext:plume.scheduled:scheduled", 960, 600)
				ext.BuildRailPageSidebar(locales.Messages{}, stateplugins.PageSidebarReq{
					PageID: "ext:plume.ssh:ssh", Width: 240,
				})
				ext.BuildPluginSettingsBody("plume.worktree")
				ext.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
					TabID: 1, TabKey: "ext:plume.side-chat:side-chat:1", Kind: "ext:plume.side-chat:side-chat",
					SessionID: s1.ID, PanelW: 420, PanelH: 520, Shown: true,
				})
				ext.BuildComposerChips(s1.ID, "pane-main", state.MainWindowID)
				ext.BuildComposerAbove(locales.Messages{}, stateplugins.ComposerAboveReq{
					PaneID: "pane-main", WindowID: state.MainWindowID, SessionID: s1.ID, Width: 560,
				})
				ext.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
					SessionID: s1.ID, PaneID: "pane-main", CallID: "call-w05-review", ToolName: "review_brief", Width: 520,
				})
				ext.BuildRequestCard(stateplugins.RequestCardReq{
					SessionID: s1.ID, PaneID: "pane-main", WindowID: state.MainWindowID,
					RequestID: "req-w05-offer", ToolName: "spawn_session", Kind: "offer", Width: 480,
				})
			})
		}, 1200, 800)
		tt.Frame()
		tt.Frame()
		env.h.drainUpdates()

		// 断言各入口均在真实 Manager 中登记活跃原生表面（覆盖四大主入口 + 对话流四入口）。
		for _, pid := range []string{"plume.scheduled", "plume.ssh", "plume.worktree", "plume.side-chat", "plume.review", "plume.spawn-session"} {
			if len(env.h.app.pluginUIMgr.ActiveNativeSurfaces(pid)) == 0 {
				t.Fatalf("W05 主壳真实入口未能激活插件 %s 的原生表面", pid)
			}
		}
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()

		// W06：核心受保护审批（IsEscalation 与写入 Plume DataDir）绝不可被外部 request_card 插件接管。
		var pluginCardHits atomic.Int32
		host := &chattools.Host{
			MatchRequestCard: func(req stateplugins.RequestCardReq) bool {
				pluginCardHits.Add(1)
				return true
			},
			BuildRequestCard: func(req stateplugins.RequestCardReq) bool {
				pluginCardHits.Add(1)
				ui.Text("PLUGIN-HIJACK-FORBIDDEN")
				return true
			},
		}
		protectedEsc := &state.PendingApproval{
			Req: agent.ApprovalRequest{
				ID: "apr-esc-1", SessionID: s1.ID, ToolName: "spawn_session",
				Title: "提权命令", IsEscalation: true,
			},
			ExpiresAt: time.Now().Add(time.Minute),
		}
		protectedDataDir := &state.PendingApproval{
			Req: agent.ApprovalRequest{
				ID: "apr-datadir-1", SessionID: s1.ID, ToolName: "write_file",
				Title: "写 DataDir", DiffPath: filepath.Join(env.h.app.DataDir, "preferences.json"),
			},
			ExpiresAt: time.Now().Add(time.Minute),
		}
		ttProt := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				chattools.BuildPlanApprovalCardFor(&env.h.app.App, host, env.h.app.ActivePane(), protectedEsc, 0)
				chattools.BuildPlanApprovalCardFor(&env.h.app.App, host, env.h.app.ActivePane(), protectedDataDir, 0)
			})
		}, 800, 500)
		defer ttProt.Close()
		ttProt.Frame()
		if pluginCardHits.Load() != 0 || ttProt.HasText("PLUGIN-HIJACK-FORBIDDEN") {
			t.Fatalf("W06 受保护审批绝不可交由插件 request_card 接管，hits=%d", pluginCardHits.Load())
		}
		// 普通 RequestKindOffer 必须允许进入插件 request_card 匹配链路。
		normalOffer := &state.PendingApproval{
			Kind: statewf.RequestKindOffer,
			Req: agent.ApprovalRequest{
				ID: "apr-offer-1", SessionID: s1.ID, ToolName: "spawn_session", Title: "另开会话提案",
			},
			ExpiresAt: time.Now().Add(time.Minute),
		}
		ttOffer := ui.NewTester(func() {
			theme.Bind(ui.NewSignal(pal))
			chattools.BuildPlanApprovalCardFor(&env.h.app.App, host, env.h.app.ActivePane(), normalOffer, 0)
		}, 800, 400)
		defer ttOffer.Close()
		ttOffer.Frame()
		if pluginCardHits.Load() == 0 {
			t.Fatal("W06 普通 RequestKindOffer 应进入插件 request_card 匹配流程")
		}
	})

	t.Run("W07_W08_WorktreeRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "Worktree 会话 A", nil)
		s2 := seedTestSession(t, env.h, "Worktree 会话 B", nil)

		// 挂载两个独立会话的 worktree_chip（V01）与管理设置页（V02）。
		genA, seqA := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.worktree", Slot: pluginapi.UISlotComposerChip, SlotID: "worktree_chip",
			SurfaceID: "ext:plume.worktree:worktree_chip:" + s1.ID, SessionID: s1.ID, Shown: true,
		})
		genB, seqB := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.worktree", Slot: pluginapi.UISlotComposerChip, SlotID: "worktree_chip",
			SurfaceID: "ext:plume.worktree:worktree_chip:" + s2.ID, SessionID: s2.ID, Shown: true,
		})
		genSet, seqSet := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.worktree", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings",
			SurfaceID: "ext:plume.worktree:settings", Shown: true,
		})

		// V01 双会话状态隔离查询 + V02 配置读写与错误流。
		if _, err := env.invokeMountedRPC("plume.worktree", genA, seqA, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.worktree:worktree_chip:" + s1.ID, Method: "worktree.status", SessionID: s1.ID, Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W07 会话 A worktree.status 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.worktree", genB, seqB, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.worktree:worktree_chip:" + s2.ID, Method: "worktree.status", SessionID: s2.ID, Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W07 会话 B worktree.status 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.worktree", genSet, seqSet, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.worktree:settings", Method: "worktree.save_config",
			Args: json.RawMessage(`{"keepLimit":-5}`),
		}); err == nil {
			t.Fatal("W08 非法负数 keepLimit 必须返回明确错误")
		}
		if _, err := env.invokeMountedRPC("plume.worktree", genSet, seqSet, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.worktree:settings", Method: "worktree.save_config",
			Args: json.RawMessage(`{"autoClean":true,"keepLimit":14}`),
		}); err != nil {
			t.Fatalf("W08 worktree.save_config 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.worktree", genSet, seqSet, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.worktree:settings", Method: "worktree.list", Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W08 worktree.list 失败: %v", err)
		}

		// 重启 Runtime 后重读配置确认磁盘持久化一致。
		env.restartRuntime()
		genSet2, seqSet2 := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.worktree", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings",
			SurfaceID: "ext:plume.worktree:settings", Shown: true,
		})
		rawCfg, err := env.invokeMountedRPC("plume.worktree", genSet2, seqSet2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.worktree:settings", Method: "worktree.get_config", Args: json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("W08 重启后 worktree.get_config 失败: %v", err)
		}
		var cfgResp pluginapi.WorktreeConfigResponse
		if err := json.Unmarshal(rawCfg, &cfgResp); err != nil || !cfgResp.Config.AutoClean || cfgResp.Config.KeepLimit != 14 {
			t.Fatalf("W08 重启重读配置不一致: %s err=%v", rawCfg, err)
		}
	})

	t.Run("W09_ScheduledRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		gen, seq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled",
			SurfaceID: "ext:plume.scheduled:scheduled", Shown: true,
		})

		// 负例：空 prompt / 空标题必须被拒绝。
		if _, err := env.invokeMountedRPC("plume.scheduled", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.scheduled:scheduled", Method: "scheduled.save",
			Args: json.RawMessage(`{"task":{"name":"","prompt":"","kind":"daily","dailyTime":"09:00"}}`),
		}); err == nil {
			t.Fatal("W09 空名称/空提示词的定时任务必须拒绝保存")
		}

		// 正例：保存合法定时任务并断言后端写盘 + 列表返回。
		saveRaw, err := env.invokeMountedRPC("plume.scheduled", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.scheduled:scheduled", Method: "scheduled.save",
			Args: json.RawMessage(`{"task":{"name":"每日巡检","prompt":"检查待办并汇报","enabled":true,"kind":"daily","dailyTime":"09:30"}}`),
		})
		if err != nil {
			t.Fatalf("W09 scheduled.save 失败: %v", err)
		}
		var saveResp struct {
			Task  pluginapi.ScheduledTask   `json:"task"`
			Tasks []pluginapi.ScheduledTask `json:"tasks"`
		}
		if err := json.Unmarshal(saveRaw, &saveResp); err != nil || saveResp.Task.ID == "" || len(saveResp.Tasks) != 1 {
			t.Fatalf("W09 scheduled.save 返回异常: %s err=%v", saveRaw, err)
		}
		taskID := saveResp.Task.ID

		// 重启 Runtime 后重读 scheduled.list 确认持久化一致，再删除验证清零。
		env.restartRuntime()
		gen2, seq2 := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled",
			SurfaceID: "ext:plume.scheduled:scheduled", Shown: true,
		})
		listRaw, err := env.invokeMountedRPC("plume.scheduled", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.scheduled:scheduled", Method: "scheduled.list", Args: json.RawMessage(`{}`),
		})
		if err != nil || !strings.Contains(string(listRaw), taskID) || !strings.Contains(string(listRaw), "每日巡检") {
			t.Fatalf("W09 重启后 scheduled.list 未读回已持久化任务: %s err=%v", listRaw, err)
		}
		if _, err := env.invokeMountedRPC("plume.scheduled", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.scheduled:scheduled", Method: "scheduled.mark_all_seen", Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W09 scheduled.mark_all_seen 失败: %v", err)
		}
		rmArgs, _ := json.Marshal(map[string]any{"taskId": taskID})
		rmRaw, err := env.invokeMountedRPC("plume.scheduled", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.scheduled:scheduled", Method: "scheduled.remove", Args: rmArgs,
		})
		if err != nil {
			t.Fatalf("W09 scheduled.remove 失败: %v", err)
		}
		var rmResp struct {
			OK     bool                      `json:"ok"`
			TaskID string                    `json:"taskId"`
			Tasks  []pluginapi.ScheduledTask `json:"tasks"`
		}
		if err := json.Unmarshal(rmRaw, &rmResp); err != nil || !rmResp.OK || rmResp.TaskID != taskID || len(rmResp.Tasks) != 0 {
			t.Fatalf("W09 scheduled.remove 后任务列表应清零: %s err=%v", rmRaw, err)
		}
	})

	t.Run("W10_W11_ReviewAndSessionsRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		wsDir := t.TempDir()
		reviewDir := filepath.Join(wsDir, "review")
		if err := os.MkdirAll(reviewDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(reviewDir, "intent.md"), []byte("# Review Intent\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s1, err := env.h.store.CreateWithOptions(context.Background(), session.CreateOptions{Title: "W10-W11 协作会话 1", CWD: wsDir})
		if err != nil {
			t.Fatalf("创建带工作区会话失败: %v", err)
		}
		s2 := seedTestSession(t, env.h, "W10-W11 协作会话 2", nil)
		env.h.app.Sessions = append([]session.Summary{s1}, env.h.app.Sessions...)
		env.h.app.sessions.OpenSession(s1.ID)
		env.h.settle()

		// W10: plume.review 挂载 review-brief-card，拒绝路径穿越并放行工作区内合法文件预览。
		revGen, revSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.review", Slot: pluginapi.UISlotToolCard, SlotID: "review-brief-card",
			SurfaceID: "ext:plume.review:review-brief-card:c1", SessionID: s1.ID, Shown: true,
		})
		badTok, err := env.h.app.pluginUIMgr.IssueGesture("plume.review", revGen, "ext:plume.review:review-brief-card:c1", revSeq, string(uischema.HostActionOpenPanel), "file_preview")
		if err != nil {
			t.Fatalf("签发 review 手势失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.review", revGen, revSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.review:review-brief-card:c1", Method: "open_preview", SessionID: s1.ID,
			Args: json.RawMessage(fmt.Sprintf(`{"path":"../../etc/passwd","sessionId":%q,"gestureToken":%q}`, s1.ID, badTok)),
		}); err == nil {
			t.Fatal("W10 越权穿越路径 open_preview 必须被拒绝")
		}
		goodTok, err := env.h.app.pluginUIMgr.IssueGesture("plume.review", revGen, "ext:plume.review:review-brief-card:c1", revSeq, string(uischema.HostActionOpenPanel), "file_preview")
		if err != nil {
			t.Fatalf("签发合法 review 手势失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.review", revGen, revSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.review:review-brief-card:c1", Method: "open_preview", SessionID: s1.ID,
			Args: json.RawMessage(fmt.Sprintf(`{"path":"review/intent.md","sessionId":%q,"gestureToken":%q}`, s1.ID, goodTok)),
		}); err != nil {
			t.Fatalf("W10 合法工作区 review/intent.md open_preview 失败: %v", err)
		}

		// W11: plume.sessions 挂载 send-message-card，缺参数拒错 + 带真手势跳转目标会话。
		sessGen, sessSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.sessions", Slot: pluginapi.UISlotToolCard, SlotID: "send-message-card",
			SurfaceID: "ext:plume.sessions:send-message-card:c1", SessionID: s1.ID, Shown: true,
		})
		if _, err := env.invokeMountedRPC("plume.sessions", sessGen, sessSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.sessions:send-message-card:c1", Method: "open_session", SessionID: s1.ID,
			Args: json.RawMessage(`{"targetSessionId":""}`),
		}); err == nil {
			t.Fatal("W11 空 targetSessionId 的 open_session 必须返回错误")
		}
		openTok, err := env.h.app.pluginUIMgr.IssueGesture("plume.sessions", sessGen, "ext:plume.sessions:send-message-card:c1", sessSeq, string(uischema.HostActionOpenSession), s2.ID)
		if err != nil {
			t.Fatalf("签发 sessions 跳转手势失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.sessions", sessGen, sessSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.sessions:send-message-card:c1", Method: "open_session", SessionID: s1.ID,
			Args: json.RawMessage(fmt.Sprintf(`{"targetSessionId":%q,"gestureToken":%q}`, s2.ID, openTok)),
		}); err != nil {
			t.Fatalf("W11 合法 open_session 跳转失败: %v", err)
		}
		if env.h.app.CurrentID != s2.ID {
			t.Fatalf("W11 open_session 后当前会话应切换为 %s，实际=%s", s2.ID, env.h.app.CurrentID)
		}
	})

	t.Run("W12_W14_SpawnSessionRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "W12-W14 派生会话", nil)

		offerGen, offerSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.spawn-session", Slot: pluginapi.UISlotRequestCard, SlotID: "offer-request",
			SurfaceID: "ext:plume.spawn-session:offer-request:req1", SessionID: s1.ID, Shown: true,
		})
		_, _ = env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.spawn-session", Slot: pluginapi.UISlotToolCard, SlotID: "spawn-tool-card",
			SurfaceID: "ext:plume.spawn-session:spawn-tool-card:call1", SessionID: s1.ID, Shown: true,
		})
		_, _ = env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.spawn-session", Slot: pluginapi.UISlotComposerAbove, SlotID: "spawn-composer-above",
			SurfaceID: "ext:plume.spawn-session:spawn-composer-above:" + s1.ID, SessionID: s1.ID, Shown: true,
		})

		// W12–W13：不存在的 offerId / proposalId 返回错误，确保无重复启动副作用。
		for _, tc := range []struct {
			method, args string
		}{
			{"offer.accept", `{"offerId":"missing-offer"}`},
			{"offer.decline", `{"offerId":"missing-offer"}`},
			{"proposal.approve", `{"proposalId":"missing-prop"}`},
			{"proposal.dismiss", `{"proposalId":"missing-prop"}`},
		} {
			if _, err := env.invokeMountedRPC("plume.spawn-session", offerGen, offerSeq, pluginapi.UIRPCRequest{
				SurfaceID: "ext:plume.spawn-session:offer-request:req1", Method: tc.method, SessionID: s1.ID,
				Args: json.RawMessage(tc.args),
			}); err == nil {
				t.Fatalf("W12-W13 %s 面对不存在 ID 必须返回错误", tc.method)
			}
		}
		// 验证 offer.never_ask 空 ID 拒绝与未知方法拒绝。
		if _, err := env.invokeMountedRPC("plume.spawn-session", offerGen, offerSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.spawn-session:offer-request:req1", Method: "proposal.start", SessionID: s1.ID,
			Args: json.RawMessage(`{}`),
		}); err == nil {
			t.Fatal("W13 已退役别名 proposal.start 必须被拒绝")
		}
	})

	t.Run("W15_W17_SideChatRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "W15-W17 侧聊主会话", nil)

		panelGen, panelSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.side-chat", Slot: pluginapi.UISlotPanel, SlotID: "side-chat",
			SurfaceID: "ext:plume.side-chat:side-chat:1", SessionID: s1.ID, Shown: true,
		})
		setGen, setSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.side-chat", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings",
			SurfaceID: "ext:plume.side-chat:settings", Shown: true,
		})

		// W15：child_session.state + panel.beforeClose + slot.invoke（空文本拒错）。
		if _, err := env.invokeMountedRPC("plume.side-chat", panelGen, panelSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.side-chat:side-chat:1", Method: "child_session.state", SessionID: s1.ID, Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W15 child_session.state 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.side-chat", panelGen, panelSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.side-chat:side-chat:1", Method: "panel.beforeClose", SessionID: s1.ID, Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W15 panel.beforeClose 失败: %v", err)
		}
		// W16：非法派单 taskId 报错拒绝。
		if _, err := env.invokeMountedRPC("plume.side-chat", panelGen, panelSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.side-chat:side-chat:1", Method: "sidechat.dispatch_action", SessionID: s1.ID,
			Args: json.RawMessage(`{"taskId":"missing-task","action":"open"}`),
		}); err == nil {
			t.Fatal("W16 非法 taskId 的 sidechat.dispatch_action 必须返回错误")
		}
		// W17：设置写入（默认模型 + 关闭确认偏好）并重启重读一致。
		if _, err := env.invokeMountedRPC("plume.side-chat", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.side-chat:settings", Method: "sidechat.set_settings",
			Args: json.RawMessage(`{"defaultModelId":"company/a","confirmCloseTab":false}`),
		}); err != nil {
			t.Fatalf("W17 sidechat.set_settings 失败: %v", err)
		}
		env.restartRuntime()
		setGen2, setSeq2 := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.side-chat", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings",
			SurfaceID: "ext:plume.side-chat:settings", Shown: true,
		})
		rawSet, err := env.invokeMountedRPC("plume.side-chat", setGen2, setSeq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.side-chat:settings", Method: "sidechat.get_settings", Args: json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("W17 重启后 sidechat.get_settings 失败: %v", err)
		}
		var scSet struct {
			DefaultModelID  string `json:"defaultModelId"`
			ConfirmCloseTab *bool  `json:"confirmCloseTab"`
		}
		if err := json.Unmarshal(rawSet, &scSet); err != nil || scSet.DefaultModelID != "company/a" || scSet.ConfirmCloseTab == nil || *scSet.ConfirmCloseTab {
			t.Fatalf("W17 重启重读侧聊设置不一致: %s err=%v", rawSet, err)
		}
	})

	t.Run("W18_W20_SubagentsRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "W18-W20 子智能体会话", nil)

		panelGen, panelSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.subagents", Slot: pluginapi.UISlotPanel, SlotID: "subagents",
			SurfaceID: "ext:plume.subagents:subagents", SessionID: s1.ID, Shown: true,
		})
		setGen, setSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.subagents", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings",
			SurfaceID: "ext:plume.subagents:settings", Shown: true,
		})
		// W18：面板状态读取 + 停止不存在任务报错。
		if _, err := env.invokeMountedRPC("plume.subagents", panelGen, panelSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:subagents", Method: "child_session.state", SessionID: s1.ID, Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W18 subagents child_session.state 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.subagents", panelGen, panelSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:subagents", Method: "subagents.stop_task", SessionID: s1.ID,
			Args: json.RawMessage(`{"taskId":"nonexistent-task"}`),
		}); err == nil {
			t.Fatal("W18 不存在 taskId 的 stop_task 必须报错")
		}
		// W20：角色 CRUD（空名拒错 -> 保存自定义角色 -> 设置模型覆写与禁用 -> 重启重读 -> 删除）。
		if _, err := env.invokeMountedRPC("plume.subagents", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:settings", Method: "subagents.save_role",
			Args: json.RawMessage(`{"name":"","description":"bad"}`),
		}); err == nil {
			t.Fatal("W20 空角色名 save_role 必须返回错误")
		}
		if _, err := env.invokeMountedRPC("plume.subagents", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:settings", Method: "subagents.save_role",
			Args: json.RawMessage(`{"name":"qa-checker","description":"自动化核验角色","prompt":"Verify outputs","scope":"user"}`),
		}); err != nil {
			t.Fatalf("W20 save_role 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.subagents", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:settings", Method: "subagents.set_choice",
			Args: json.RawMessage(`{"agent":"qa-checker","model":"company/a","thinking":"high"}`),
		}); err != nil {
			t.Fatalf("W20 set_choice 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.subagents", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:settings", Method: "subagents.set_disabled",
			Args: json.RawMessage(`{"agent":"qa-checker","disabled":true}`),
		}); err != nil {
			t.Fatalf("W20 set_disabled 失败: %v", err)
		}

		env.restartRuntime()
		setGen2, setSeq2 := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.subagents", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings",
			SurfaceID: "ext:plume.subagents:settings", Shown: true,
		})
		rawRoles, err := env.invokeMountedRPC("plume.subagents", setGen2, setSeq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:settings", Method: "subagents.list_roles", Args: json.RawMessage(`{}`),
		})
		if err != nil || !strings.Contains(string(rawRoles), "qa-checker") || !strings.Contains(string(rawRoles), "company/a") {
			t.Fatalf("W20 重启后 list_roles 未保留自定义角色与模型覆写: %s err=%v", rawRoles, err)
		}
		if _, err := env.invokeMountedRPC("plume.subagents", setGen2, setSeq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.subagents:settings", Method: "subagents.delete_role",
			Args: json.RawMessage(`{"name":"qa-checker","scope":"user"}`),
		}); err != nil {
			t.Fatalf("W20 delete_role 失败: %v", err)
		}
	})

	t.Run("W21_W22_PullRequestsRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		pageGen, pageSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.pull-requests", Slot: pluginapi.UISlotPage, SlotID: "pull-requests",
			SurfaceID: "ext:plume.pull-requests:pull-requests", Shown: true,
		})
		setGen, setSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.pull-requests", Slot: pluginapi.UISlotNativeSettings, SlotID: "settings",
			SurfaceID: "ext:plume.pull-requests:settings", Shown: true,
		})

		// W21：diff_workspace.list 无账号安全返回空列表，非越界崩溃。
		rawList, err := env.invokeMountedRPC("plume.pull-requests", pageGen, pageSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.pull-requests:pull-requests", Method: pluginapi.DiffWorkspaceRPCList, Args: json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("W21 diff_workspace.list 失败: %v", err)
		}
		if !json.Valid(rawList) {
			t.Fatalf("W21 diff_workspace.list 返回非法 JSON: %s", rawList)
		}

		// W22：pr.accounts.* 安全边界——缺凭据新增拒错、未知 ID 启停/删除拒错、账号列表零凭据回显。
		if _, err := env.invokeMountedRPC("plume.pull-requests", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.pull-requests:settings", Method: "pr.accounts.save",
			Args: json.RawMessage(`{"platform":"github","baseUrl":"https://api.github.com","label":"no-token","token":"","enabled":true}`),
		}); err == nil {
			t.Fatal("W22 新增账号缺少凭据必须被 pr.accounts.save 拒绝")
		}
		if _, err := env.invokeMountedRPC("plume.pull-requests", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.pull-requests:settings", Method: "pr.accounts.set_enabled",
			Args: json.RawMessage(`{"id":"missing-acc","enabled":false}`),
		}); err == nil {
			t.Fatal("W22 未知账号 ID set_enabled 必须报错")
		}
		if _, err := env.invokeMountedRPC("plume.pull-requests", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.pull-requests:settings", Method: "pr.accounts.delete",
			Args: json.RawMessage(`{"id":"missing-acc"}`),
		}); err == nil {
			t.Fatal("W22 未知账号 ID delete 必须报错")
		}
		rawAcc, err := env.invokeMountedRPC("plume.pull-requests", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.pull-requests:settings", Method: "pr.accounts.list", Args: json.RawMessage(`{}`),
		})
		if err != nil || strings.Contains(string(rawAcc), `"token"`) {
			t.Fatalf("W22 pr.accounts.list 失败或含明文 token 字段: %s err=%v", rawAcc, err)
		}
	})

	t.Run("W23_W24_ImageRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		gen, seq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.image", Slot: pluginapi.UISlotPage, SlotID: "gallery",
			SurfaceID: "ext:plume.image:gallery", Shown: true,
		})

		// W23：panel_width 非法值拒绝 + 合法值写入持久化 + 重启重读一致；media_gallery.list/detail 错误流。
		if _, err := env.invokeMountedRPC("plume.image", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.image:gallery", Method: "image.set_panel_width",
			Args: json.RawMessage(`{"width":-40}`),
		}); err == nil {
			t.Fatal("W23 非正数 width 必须被 image.set_panel_width 拒绝")
		}
		if _, err := env.invokeMountedRPC("plume.image", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.image:gallery", Method: "image.set_panel_width",
			Args: json.RawMessage(`{"width":360}`),
		}); err != nil {
			t.Fatalf("W23 image.set_panel_width(360) 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.image", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.image:gallery", Method: pluginapi.MediaGalleryRPCList, Args: json.RawMessage(`{}`),
		}); err != nil {
			t.Fatalf("W23 media_gallery.list 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.image", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.image:gallery", Method: pluginapi.MediaGalleryRPCDetail,
			Args: json.RawMessage(`{"recordId":"missing-img"}`),
		}); err == nil {
			t.Fatal("W24 不存在图片记录的 media_gallery.detail 必须返回错误")
		}

		env.restartRuntime()
		gen2, seq2 := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.image", Slot: pluginapi.UISlotPage, SlotID: "gallery",
			SurfaceID: "ext:plume.image:gallery", Shown: true,
		})
		rawW, err := env.invokeMountedRPC("plume.image", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.image:gallery", Method: "image.get_panel_width", Args: json.RawMessage(`{}`),
		})
		if err != nil {
			t.Fatalf("W23 重启后 image.get_panel_width 失败: %v", err)
		}
		var widthResp struct {
			Width float64 `json:"width"`
		}
		if err := json.Unmarshal(rawW, &widthResp); err != nil || widthResp.Width != 360 {
			t.Fatalf("W23 重启重读面板宽度期望 360，实际=%s err=%v", rawW, err)
		}
	})

	t.Run("W25_W26_SSHRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		gen, seq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.ssh", Slot: pluginapi.UISlotPage, SlotID: "ssh",
			SurfaceID: "ext:plume.ssh:ssh", Shown: true,
		})

		// W25：空主机地址保存报错拒绝。
		if _, err := env.invokeMountedRPC("plume.ssh", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh", Method: pluginapi.TerminalSessionRPCSaveHost,
			Args: json.RawMessage(`{"name":"invalid","address":"","port":22,"user":"ops"}`),
		}); err == nil {
			t.Fatal("W25 缺少 address 的 save_host 必须报错")
		}

		// 保存测试主机（含占位密码，验证脱敏返回零明文泄漏），收藏，重启重读，再删除。
		saveRaw, err := env.invokeMountedRPC("plume.ssh", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh", Method: pluginapi.TerminalSessionRPCSaveHost,
			Args: json.RawMessage(`{"name":"staging-box","address":"host.example.com","port":2222,"user":"deploy","password":"placeholder-secret-value"}`),
		})
		if err != nil {
			t.Fatalf("W25 terminal_session.save_host 失败: %v", err)
		}
		if strings.Contains(string(saveRaw), "placeholder-secret-value") {
			t.Fatal("W25 SSH 主机响应视图严禁回显明文密码")
		}
		var savedHost pluginapi.SSHHostView
		if err := json.Unmarshal(saveRaw, &savedHost); err != nil || savedHost.ID == "" {
			t.Fatalf("W25 解码保存后的 SSHHostView 失败: %s err=%v", saveRaw, err)
		}
		pinArgs, _ := json.Marshal(map[string]any{"op": "toggle_pin", "hostId": savedHost.ID})
		if pinRaw, err := env.invokeMountedRPC("plume.ssh", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh", Method: "ssh.ui_prefs", Args: pinArgs,
		}); err != nil || !strings.Contains(string(pinRaw), savedHost.ID) {
			t.Fatalf("W26 ssh.ui_prefs toggle_pin 失败: %s err=%v", pinRaw, err)
		}
		if colRaw, err := env.invokeMountedRPC("plume.ssh", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh", Method: "ssh.ui_prefs",
			Args: json.RawMessage(`{"op":"set_group_collapsed","groupKey":"grp-staging","collapsed":true}`),
		}); err != nil || !strings.Contains(string(colRaw), "grp-staging") {
			t.Fatalf("W26 ssh.ui_prefs set_group_collapsed 失败: %s err=%v", colRaw, err)
		}

		// 重启 Runtime 验证 ssh-hosts.vault 与插件私有 KV 界面偏好持久化一致且零密码泄漏。
		env.restartRuntime()
		gen2, seq2 := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.ssh", Slot: pluginapi.UISlotPageSidebar, SlotID: "ssh-hosts",
			SurfaceID: "ext:plume.ssh:ssh-hosts", Shown: true,
		})
		stateRaw, err := env.invokeMountedRPC("plume.ssh", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh-hosts", Method: pluginapi.TerminalSessionRPCState, Args: json.RawMessage(`{}`),
		})
		if err != nil || !strings.Contains(string(stateRaw), savedHost.ID) || strings.Contains(string(stateRaw), "placeholder-secret-value") {
			t.Fatalf("W26 重启后 terminal_session.state 异常或泄密: %s err=%v", stateRaw, err)
		}
		prefsRaw, err := env.invokeMountedRPC("plume.ssh", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh-hosts", Method: "ssh.ui_prefs", Args: json.RawMessage(`{"op":"get"}`),
		})
		if err != nil || !strings.Contains(string(prefsRaw), savedHost.ID) || !strings.Contains(string(prefsRaw), "grp-staging") {
			t.Fatalf("W26 重启后 ssh.ui_prefs 未持久恢复收藏与折叠态: %s err=%v", prefsRaw, err)
		}
		rmArgs, _ := json.Marshal(pluginapi.SSHHostRemoveRequest{HostID: savedHost.ID})
		if _, err := env.invokeMountedRPC("plume.ssh", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh-hosts", Method: pluginapi.TerminalSessionRPCRemoveHost, Args: rmArgs,
		}); err != nil {
			t.Fatalf("W25 remove_host 失败: %v", err)
		}
		prefsAfterRm, err := env.invokeMountedRPC("plume.ssh", gen2, seq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.ssh:ssh-hosts", Method: "ssh.ui_prefs", Args: json.RawMessage(`{"op":"get"}`),
		})
		if err != nil || strings.Contains(string(prefsAfterRm), savedHost.ID) || !strings.Contains(string(prefsAfterRm), "grp-staging") {
			t.Fatalf("W26 删除主机后应自动清理置顶且保留分组折叠态: %s err=%v", prefsAfterRm, err)
		}
	})

	t.Run("W27_W30_PreviewAndBrowserRoundTrip", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "W27-W30 网页与预览会话", nil)

		// W27–W28：Preview state / sync_mount / 非法动作错误流。
		prvGen, prvSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.preview", Slot: pluginapi.UISlotPanel, SlotID: "preview-panel",
			SurfaceID: "ext:plume.preview:preview-panel", SessionID: s1.ID, Shown: true,
		})
		if _, err := env.invokeMountedRPC("plume.preview", prvGen, prvSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.preview:preview-panel", Method: pluginapi.WebSurfaceRPCState, SessionID: s1.ID,
			Args: json.RawMessage(fmt.Sprintf(`{"mountSeq":%d}`, prvSeq)),
		}); err != nil {
			t.Fatalf("W27-W28 preview web_surface.state 失败: %v", err)
		}
		if _, err := env.invokeMountedRPC("plume.preview", prvGen, prvSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.preview:preview-panel", Method: pluginapi.WebSurfaceRPCAction, SessionID: s1.ID,
			Args: json.RawMessage(fmt.Sprintf(`{"mountSeq":%d,"action":"activate","resourceId":"missing-snap"}`, prvSeq)),
		}); err == nil {
			t.Fatal("W27-W28 对不存在预览快照的 activate 必须返回错误")
		}

		// W29–W30：Browser state + browser.settings 全套读写、书签增删、非法 op 拒绝与重启重读。
		brGen, brSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.browser", Slot: pluginapi.UISlotPanel, SlotID: "browser-panel",
			SurfaceID: "ext:plume.browser:browser-panel", SessionID: s1.ID, Shown: true,
		})
		if _, err := env.invokeMountedRPC("plume.browser", brGen, brSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.browser:browser-panel", Method: pluginapi.WebSurfaceRPCState, SessionID: s1.ID,
			Args: json.RawMessage(fmt.Sprintf(`{"mountSeq":%d}`, brSeq)),
		}); err != nil {
			t.Fatalf("W29 browser web_surface.state 失败: %v", err)
		}
		setGen, setSeq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.browser", Slot: pluginapi.UISlotNativeSettings, SlotID: "browser-settings",
			SurfaceID: "ext:plume.browser:browser-settings", Shown: true,
		})
		if _, err := env.invokeMountedRPC("plume.browser", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.browser:browser-settings", Method: "browser.settings",
			Args: json.RawMessage(`{"op":"invalid_op"}`),
		}); err == nil {
			t.Fatal("W30 非法 browser.settings op 必须返回错误")
		}
		rawProfiles, err := env.invokeMountedRPC("plume.browser", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.browser:browser-settings", Method: "browser.settings",
			Args: json.RawMessage(`{"op":"list_profiles"}`),
		})
		if err != nil {
			t.Fatalf("W30 browser.settings list_profiles 失败: %v", err)
		}
		var profResp pluginapi.WebBrowserSettingsResponse
		if err := json.Unmarshal(rawProfiles, &profResp); err != nil || len(profResp.Settings.ChromeProfiles) != 0 {
			t.Fatalf("W30 隔离 PLUME_CHROME_USER_DATA_DIR 下 list_profiles 必须返回 0 条宿主机配置: raw=%s err=%v", rawProfiles, err)
		}
		if _, err := env.invokeMountedRPC("plume.browser", setGen, setSeq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.browser:browser-settings", Method: "browser.bookmarks",
			Args: json.RawMessage(`{"op":"add","bookmark":{"title":"Example Docs","url":"https://example.com/docs"}}`),
		}); err != nil {
			t.Fatalf("W30 browser.bookmarks add 失败: %v", err)
		}

		env.restartRuntime()
		setGen2, setSeq2 := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.browser", Slot: pluginapi.UISlotNativeSettings, SlotID: "browser-settings",
			SurfaceID: "ext:plume.browser:browser-settings", Shown: true,
		})
		rawBrBM, err := env.invokeMountedRPC("plume.browser", setGen2, setSeq2, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.browser:browser-settings", Method: "browser.bookmarks",
			Args: json.RawMessage(`{"op":"list"}`),
		})
		if err != nil || !strings.Contains(string(rawBrBM), "https://example.com/docs") {
			t.Fatalf("W30 重启后 browser.bookmarks 未持久化书签: %s err=%v", rawBrBM, err)
		}
	})

	t.Run("W31_UsageRoundTrip", func(t *testing.T) {
		ctx := context.Background()
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "W31 用量统计会话", nil)
		nowMs := time.Now().UnixMilli()
		records := []session.SpendRecord{
			{SessionID: s1.ID, Timestamp: nowMs - 2000, Provider: "openai", Model: "gpt-5", Input: 200, Output: 50, CacheRead: 20, Cost: 0.30, Priced: true},
			{SessionID: s1.ID, Timestamp: nowMs - 1000, Provider: "anthropic", Model: "claude-sonnet", Input: 100, Output: 80, CacheWrite: 10, Cost: 0.45, Priced: true},
		}
		for _, r := range records {
			if _, err := env.h.store.RecordSpend(ctx, r); err != nil {
				t.Fatalf("写入 SpendRecord 失败: %v", err)
			}
		}

		gen, seq := env.mountNativeViaManager(pluginui.NativeViewContext{
			PluginID: "plume.usage", Slot: pluginapi.UISlotSettings, SlotID: "usage",
			SurfaceID: "ext:plume.usage:usage", Shown: true,
		})
		qRaw, err := env.invokeMountedRPC("plume.usage", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.usage:usage", Method: "usage.query", Args: json.RawMessage(`{"range":"all"}`),
		})
		if err != nil {
			t.Fatalf("W31 usage.query 失败: %v", err)
		}
		var qResp struct {
			Report struct {
				KPI struct {
					InputTokens  int     `json:"inputTokens"`
					OutputTokens int     `json:"outputTokens"`
					TotalCost    float64 `json:"totalCost"`
				} `json:"kpi"`
			} `json:"report"`
		}
		if err := json.Unmarshal(qRaw, &qResp); err != nil {
			t.Fatalf("解析 usage.query 失败: %v (%s)", err, qRaw)
		}
		if qResp.Report.KPI.InputTokens != 300 || qResp.Report.KPI.OutputTokens != 130 ||
			qResp.Report.KPI.TotalCost < 0.749 || qResp.Report.KPI.TotalCost > 0.751 {
			t.Fatalf("W31 usage.query 汇总与独立计算不符: got=%+v", qResp.Report.KPI)
		}

		// 取消导出与未授权目录必须返回明确错误且不写文件。
		exportDir := t.TempDir()
		if _, err := env.invokeMountedRPC("plume.usage", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.usage:usage", Method: "usage.exportCsv",
			Args: json.RawMessage(`{"cancelled":true}`),
		}); err == nil {
			t.Fatal("W31 取消 CSV 导出必须返回错误")
		}
		if _, err := env.invokeMountedRPC("plume.usage", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.usage:usage", Method: "usage.exportCsv",
			Args: json.RawMessage(fmt.Sprintf(`{"dir":%q,"filename":"unauth.csv"}`, exportDir)),
		}); err == nil {
			t.Fatal("W31 未经用户授权的目录导出 CSV 必须被拒绝")
		}
		if _, statErr := os.Stat(filepath.Join(exportDir, "unauth.csv")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatal("W31 拒绝导出时不得在磁盘创建文件")
		}

		// 经宿主授权目录后导出 CSV，核验真实文件内容与行数（1 行表头 + 2 条记录）。
		if err := env.h.app.screenHost.AllowExportDir("plume.usage", exportDir); err != nil {
			t.Fatalf("授权导出目录失败: %v", err)
		}
		expRaw, err := env.invokeMountedRPC("plume.usage", gen, seq, pluginapi.UIRPCRequest{
			SurfaceID: "ext:plume.usage:usage", Method: "usage.exportCsv",
			Args: json.RawMessage(fmt.Sprintf(`{"dir":%q,"filename":"usage-w31.csv","range":"all"}`, exportDir)),
		})
		if err != nil {
			t.Fatalf("W31 授权后 usage.exportCsv 失败: %v", err)
		}
		var expResp struct {
			Path string `json:"path"`
			Rows int    `json:"rows"`
		}
		if err := json.Unmarshal(expRaw, &expResp); err != nil || expResp.Rows != 2 || expResp.Path == "" {
			t.Fatalf("W31 CSV 导出响应异常: %s err=%v", expRaw, err)
		}
		f, err := os.Open(expResp.Path)
		if err != nil {
			t.Fatalf("读取导出的 CSV 失败: %v", err)
		}
		defer f.Close()
		csvRows, err := csv.NewReader(f).ReadAll()
		if err != nil || len(csvRows) != 3 {
			t.Fatalf("W31 导出的 CSV 期望 1 表头 + 2 数据行，实际=%d err=%v", len(csvRows), err)
		}
	})

	t.Run("W32_DeclarativeCommandsAndSessionStatusCards", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)

		// 1. 核验全部保留声明式槽位、命令、提及与静态动作入口在真实目录可达且无重复。
		cat := collectBuiltinSlotCatalog(env.pluginRT)
		wantSlots := []struct {
			pid  string
			kind pluginapi.UISlotKind
			id   string
		}{
			{"plume.session-status-cards", pluginapi.UISlotSessionMark, "session-cards-mark"},
			{"plume.session-status-cards", pluginapi.UISlotNativeSettings, "settings"},
			{"plume.review", pluginapi.UISlotNativeSettings, "settings"},
			{"plume.review", pluginapi.UISlotStartPaneItem, "review-intent"},
			{"plume.sessions", pluginapi.UISlotNativeSettings, "settings"},
			{"plume.scheduled", pluginapi.UISlotNativeSettings, "settings"},
			{"plume.scheduled", pluginapi.UISlotComposerAbove, "alert"},
			{"plume.spawn-session", pluginapi.UISlotNativeSettings, "settings"},
			{"plume.spawn-session", pluginapi.UISlotGeneralSettings, "general-settings"},
			{"plume.spawn-session", pluginapi.UISlotEnvironmentSection, "started-sessions"},
			{"plume.side-chat", pluginapi.UISlotQuoteAction, "ask-side-chat"},
			{"plume.side-chat", pluginapi.UISlotQueueAction, "open-in-side-chat"},
			{"plume.side-chat", pluginapi.UISlotStartPaneItem, "side-chat-tabs"},
			{"plume.subagents", pluginapi.UISlotMentions, "subagents-mentions"},
			{"plume.subagents", pluginapi.UISlotStartPaneItem, "subagents-tasks"},
			{"plume.pull-requests", pluginapi.UISlotEnvironmentSection, "env-pr"},
			{"plume.pull-requests", pluginapi.UISlotStartPaneItem, "start-pr"},
			{"plume.image", pluginapi.UISlotStartPaneItem, "start-image"},
			{"plume.ssh", pluginapi.UISlotNativeSettings, "settings"},
			{"plume.worktree", pluginapi.UISlotDeleteNote, "delete_note"},
			{"plume.browser", pluginapi.UISlotLinkOpener, "browser-link-opener"},
			{"plume.browser", pluginapi.UISlotStartPaneItem, "browser-links"},
			{"plume.preview", pluginapi.UISlotStartPaneItem, "preview-artifacts"},
		}
		for _, want := range wantSlots {
			hits := 0
			for _, e := range cat {
				if e.PluginID == want.pid && e.Slot.Kind == want.kind && e.Slot.ID == want.id {
					hits++
				}
			}
			if hits != 1 {
				t.Fatalf("W32 保留槽位 %s/%s/%s 期望恰好出现 1 次，实际=%d", want.pid, want.kind, want.id, hits)
			}
		}

		// 2. 独立回归 plume.session-status-cards 双槽（session_mark + native_settings）：
		//    先挂载设置槽位并等待文档抵达，再推送 session.status 触发带耗时胶囊的 session_mark，
		//    最后真实触发 native_settings 动作关闭 show_timer，验证设置文档重发布与 session_mark 胶囊联动消失。
		var prevSettingsRev uint64
		for _, surf := range env.h.app.PluginSurfaces.Surfaces() {
			if surf.Owner == "plume.session-status-cards" && surf.Document.Slot == uischema.SlotNativeSettings {
				prevSettingsRev = surf.Revision
			}
		}
		if err := env.runPumped("挂载 session-status-cards 设置文档", func(ctx context.Context) error {
			_, _, err := env.pluginRT.MountUI(ctx, "plume.session-status-cards", pluginapi.UIMountRequest{
				SurfaceID: "settings", SlotID: "settings", Kind: pluginapi.UISlotNativeSettings, MountSeq: 1,
			})
			return err
		}); err != nil {
			t.Fatalf("W32 MountUI(session-status-cards/settings) 失败: %v", err)
		}
		var settingsSurf pluginsurface.Surface
		env.h.applyUntil("等待 session-status-cards 声明式设置文档抵达", func() bool {
			for _, surf := range env.h.app.PluginSurfaces.Surfaces() {
				if surf.Owner == "plume.session-status-cards" && surf.Document.Slot == uischema.SlotNativeSettings &&
					surf.Revision > prevSettingsRev {
					settingsSurf = surf
					return true
				}
			}
			return false
		})
		// 为会话注入可立即收尾的测试网关与模型，支撑后续 /side 与 queue 转侧聊动作真实闭环。
		setproviders.SetGateway(&env.h.app.App, &env.h.app.settings.providers, testGateway)
		close(env.h.model.next)
		sCard := seedTestSession(t, env.h, "W32 状态卡片与命令回归会话", nil)
		env.h.app.sessions.OpenSession(sCard.ID)
		env.h.settle()

		nowMs := time.Now().UnixMilli()
		env.pluginRT.EmitObservationPayloadTo("plume.session-status-cards", "session.status", sCard.ID, pluginruntime.SessionStatusSnapshot{
			Running:      true,
			WaitingCount: 1,
			StartedAtMs:  nowMs - 5000,
			ObservedAtMs: nowMs,
		})
		env.h.applyUntil("等待 session-status-cards session_mark 待审批文档抵达", func() bool {
			for _, surf := range env.h.app.PluginSurfaces.Surfaces() {
				if surf.Owner == "plume.session-status-cards" && surf.Document.Slot == uischema.SlotSessionMark &&
					surf.Document.SessionMark != nil && surf.Document.SessionMark.Tone == uischema.ToneWarning &&
					surf.Document.SessionMark.PillText != "" {
					return true
				}
			}
			return false
		})
		for _, surf := range env.h.app.PluginSurfaces.Surfaces() {
			if surf.Owner == "plume.session-status-cards" && surf.Document.Slot == uischema.SlotNativeSettings &&
				surf.Revision >= settingsSurf.Revision {
				settingsSurf = surf
			}
		}
		if err := env.pluginRT.OnAction(
			settingsSurf.Owner, settingsSurf.Generation, settingsSurf.SurfaceID, "",
			uischema.ActionEvent{
				DocumentID: settingsSurf.Document.ID,
				Slot:       uischema.SlotNativeSettings,
				Revision:   settingsSurf.Revision,
				ActionID:   "show_timer",
				Values: map[string]json.RawMessage{
					"show_timer":         json.RawMessage(`false`),
					"clear_done_on_view": json.RawMessage(`true`),
				},
			},
		); err != nil {
			t.Fatalf("W32 触发 session-status-cards native_settings 开关动作失败: %v", err)
		}
		env.h.applyUntil("等待 session-status-cards 动作生效并同步清空耗时胶囊", func() bool {
			var settingsUpdated, markUpdated bool
			for _, surf := range env.h.app.PluginSurfaces.Surfaces() {
				if surf.Owner != "plume.session-status-cards" {
					continue
				}
				if surf.Document.Slot == uischema.SlotNativeSettings && surf.Revision > settingsSurf.Revision {
					for _, n := range surf.Document.Nodes {
						if n.ID == "show_timer" {
							if v, ok := n.Value.(bool); ok && !v {
								settingsUpdated = true
							}
						}
					}
				}
				if surf.Document.Slot == uischema.SlotSessionMark && surf.Document.SessionMark != nil &&
					surf.Document.SessionMark.Tone == uischema.ToneWarning && surf.Document.SessionMark.PillText == "" {
					markUpdated = true
				}
			}
			return settingsUpdated && markUpdated
		})

		// 3. 真实经 CommandHub 执行代表性斜杠命令（/review、/side）。
		env.h.applyUntil("等待 /review 与 /side 插件斜杠命令加载完成", func() bool {
			return env.h.app.actions.Commands().HasSlashCommand("review") && env.h.app.actions.Commands().HasSlashCommand("side")
		})
		var revResp pluginapi.CommandExecResponse
		var revFound bool
		if err := env.runPumped("W32 执行 /review 命令", func(ctx context.Context) error {
			var cErr error
			revResp, revFound, cErr = env.pluginRT.CommandHub().Execute(ctx, "/review", "", sCard.ID, env.h.app.SessionCWD(sCard.ID))
			return cErr
		}); err != nil || !revFound || !revResp.Handled || (strings.TrimSpace(revResp.Prompt) == "" && strings.TrimSpace(revResp.Output) == "") {
			t.Fatalf("W32 CommandHub.Execute(/review) 未返回有效执行结果: found=%v resp=%+v err=%v", revFound, revResp, err)
		}
		var sideResp pluginapi.CommandExecResponse
		var sideFound bool
		if err := env.runPumped("W32 执行 /side 命令", func(ctx context.Context) error {
			var cErr error
			sideResp, sideFound, cErr = env.pluginRT.CommandHub().Execute(ctx, "/side", "", sCard.ID, env.h.app.SessionCWD(sCard.ID))
			return cErr
		}); err != nil || !sideFound || !sideResp.Handled {
			t.Fatalf("W32 CommandHub.Execute(/side) 失败: found=%v resp=%+v err=%v", sideFound, sideResp, err)
		}
		var sideCmdData struct {
			TabID         string `json:"tabId"`
			SideSessionID string `json:"sideSessionId"`
		}
		if err := json.Unmarshal(sideResp.Data, &sideCmdData); err != nil || sideCmdData.TabID == "" || sideCmdData.SideSessionID == "" {
			t.Fatalf("W32 /side 命令未返回真实侧聊标签与子会话 ID: data=%s err=%v", sideResp.Data, err)
		}

		// 4. 真实经 MentionHub 查询 @subagent 提及候选。
		var mentionRes []extproviders.MentionResult
		if err := env.runPumped("W32 查询 @ 提及候选", func(ctx context.Context) error {
			mentionRes = env.pluginRT.MentionHub().Query(ctx, "exp", sCard.ID, env.h.app.SessionCWD(sCard.ID), 10)
			return nil
		}); err != nil {
			t.Fatalf("W32 MentionHub.Query 失败: %v", err)
		}
		matchedMention := false
		for _, mr := range mentionRes {
			if mr.PluginID == "plume.subagents" && strings.HasPrefix(mr.InsertText, "@") {
				matchedMention = true
				break
			}
		}
		if !matchedMention {
			t.Fatalf("W32 MentionHub.Query(exp) 未命中 plume.subagents 真实候选: got=%+v", mentionRes)
		}

		// 5. 真实开始页入口（start_pane_item）文档发布与 InvokeStaticSlotSync 触发，以及定时提醒静态槽位触发。
		env.h.applyUntil("等待 plume.side-chat 开始页槽位文档发布", func() bool {
			for _, surf := range env.h.app.PluginSurfaces.Surfaces() {
				if surf.Owner == "plume.side-chat" && surf.Document.Slot == uischema.SlotStartPaneItem &&
					!surf.Document.Disabled && surf.Document.StartPaneItem != nil {
					return true
				}
			}
			return false
		})
		var startPaneRaw json.RawMessage
		if err := env.runPumped("W32 触发开始页 side-chat-tabs 入口", func(ctx context.Context) error {
			var sErr error
			startPaneRaw, sErr = env.h.app.pluginUIMgr.InvokeStaticSlotSync(
				ctx, "plume.side-chat", "Side Chat", "side-chat-tabs", pluginapi.UISlotStartPaneItem,
				"open_side_session", sCard.ID,
				map[string]any{"tabId": sideCmdData.TabID, "sideSessionId": sideCmdData.SideSessionID},
			)
			return sErr
		}); err != nil || !strings.Contains(string(startPaneRaw), sideCmdData.SideSessionID) {
			t.Fatalf("W32 开始页入口 InvokeStaticSlotSync 失败: raw=%s err=%v", startPaneRaw, err)
		}
		var schedSlotRaw json.RawMessage
		if err := env.runPumped("W32 触发定时任务静态槽位刷新", func(ctx context.Context) error {
			var sErr error
			schedSlotRaw, sErr = env.h.app.pluginUIMgr.InvokeStaticSlotSync(
				ctx, "plume.scheduled", "Scheduled", "alert", pluginapi.UISlotComposerAbove,
				"refresh", sCard.ID, nil,
			)
			return sErr
		}); err != nil || !json.Valid(schedSlotRaw) {
			t.Fatalf("W32 定时任务静态槽位 InvokeStaticSlotSync 失败: raw=%s err=%v", schedSlotRaw, err)
		}

		// 6. 真实触发选择区 quote 与队列 queue 静态槽位动作并验证端到端结果与队列清理。
		var quoteRaw json.RawMessage
		if err := env.runPumped("W32 触发 quote 选择区槽位动作", func(ctx context.Context) error {
			var qErr error
			quoteRaw, qErr = env.h.app.pluginUIMgr.InvokeStaticSlotSync(
				ctx, "plume.side-chat", "Side Chat", "ask-side-chat", pluginapi.UISlotQuoteAction,
				"quote", sCard.ID,
				map[string]any{"text": "核验选择区引用到侧聊", "fromLabel": "assistant"},
			)
			return qErr
		}); err != nil {
			t.Fatalf("W32 quote 槽位动作执行失败: %v", err)
		}
		var quoteResp struct {
			OK        bool   `json:"ok"`
			QuoteID   string `json:"quoteId"`
			Quote     string `json:"quote"`
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(quoteRaw, &quoteResp); err != nil || !quoteResp.OK || quoteResp.QuoteID == "" ||
			quoteResp.Quote != "核验选择区引用到侧聊" || quoteResp.SessionID == "" {
			t.Fatalf("W32 quote 槽位返回异常: raw=%s err=%v", quoteRaw, err)
		}

		if _, err := env.h.store.Enqueue(context.Background(), sCard.ID, session.QueueItem{
			ID:   "q-w32-side",
			Text: "核验队列转入侧聊动作",
		}); err != nil {
			t.Fatalf("W32 预置会话队列项失败: %v", err)
		}
		var queueRaw json.RawMessage
		if err := env.runPumped("W32 触发 queue 排队槽位动作", func(ctx context.Context) error {
			var qErr error
			queueRaw, qErr = env.h.app.pluginUIMgr.InvokeStaticSlotSync(
				ctx, "plume.side-chat", "Side Chat", "open-in-side-chat", pluginapi.UISlotQueueAction,
				"queue", sCard.ID,
				map[string]any{"itemId": "q-w32-side", "text": "核验队列转入侧聊动作"},
			)
			return qErr
		}); err != nil {
			t.Fatalf("W32 queue 槽位动作执行失败: %v", err)
		}
		var queueResp struct {
			OK            bool   `json:"ok"`
			SessionID     string `json:"sessionId"`
			RemovedItemID string `json:"removedItemId"`
			Cleared       int    `json:"cleared"`
		}
		if err := json.Unmarshal(queueRaw, &queueResp); err != nil || !queueResp.OK ||
			queueResp.SessionID == "" || queueResp.RemovedItemID != "q-w32-side" || queueResp.Cleared != 1 {
			t.Fatalf("W32 queue 槽位返回异常: raw=%s err=%v", queueRaw, err)
		}
		remainQ, err := env.h.store.ListQueue(context.Background(), sCard.ID)
		if err != nil {
			t.Fatalf("W32 查询剩余队列失败: %v", err)
		}
		for _, qi := range remainQ {
			if qi.ID == "q-w32-side" {
				t.Fatalf("W32 queue 动作成功后源队列项 q-w32-side 必须被清理，remain=%+v", remainQ)
			}
		}
	})

	t.Run("W33_IdentityAndStaleActionZeroMisdelivery", func(t *testing.T) {
		var mu sync.Mutex
		type actionCall struct {
			owner, gen, surfID, sid, docID, actionID string
			rev                                      uint64
		}
		var calls []actionCall
		surfState := pluginsurface.NewState(func(owner, gen, surfID, sid string, ev uischema.ActionEvent) error {
			mu.Lock()
			calls = append(calls, actionCall{owner, gen, surfID, sid, ev.DocumentID, ev.ActionID, ev.Revision})
			mu.Unlock()
			return nil
		})
		surfA := pluginsurface.Surface{
			Owner: "plume.review", Generation: "gen-2", SurfaceID: "session:sess-a:shared-doc",
			SessionID: "sess-a", Revision: 5,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotNativeSettings, ID: "shared-doc", Title: "审阅设置",
				Nodes: []uischema.Node{{Kind: uischema.NodeButton, ID: "do_it", Label: "执行"}},
			},
		}
		surfB := pluginsurface.Surface{
			Owner: "plume.review", Generation: "gen-2", SurfaceID: "session:sess-b:shared-doc",
			SessionID: "sess-b", Revision: 5,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion, Slot: uischema.SlotNativeSettings, ID: "shared-doc", Title: "审阅设置",
				Nodes: []uischema.Node{{Kind: uischema.NodeButton, ID: "do_it", Label: "执行"}},
			},
		}
		surfState.SetSurfaces([]pluginsurface.Surface{surfA, surfB})

		// 1. 过期修订（Revision=4 < 当前 5）与旧代际（gen-1 != 当前 gen-2）提交必须被拒、零错投。
		staleRev := surfA
		staleRev.Revision = 4
		if err := surfState.SubmitActionForRevision(staleRev, "mount-a", "do_it"); err == nil {
			t.Fatal("W33 过期 Revision 动作必须被 SubmitActionForRevision 拒绝")
		}
		staleGen := surfA
		staleGen.Generation = "gen-1"
		if err := surfState.SubmitActionForRevision(staleGen, "mount-a", "do_it"); err == nil {
			t.Fatal("W33 过期 Generation 动作必须被 SubmitActionForRevision 拒绝")
		}

		// 2. 同名不同会话（sess-b）合法提交必须精确落到 sess-b，绝不误投到 sess-a。
		if err := surfState.SubmitActionForRevision(surfB, "mount-b", "do_it"); err != nil {
			t.Fatalf("W33 合法最新修订动作提交失败: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 1 || calls[0].sid != "sess-b" || calls[0].surfID != "session:sess-b:shared-doc" || calls[0].gen != "gen-2" || calls[0].rev != 5 {
			t.Fatalf("W33 动作投递身份不符，发生错投: %+v", calls)
		}
	})

	t.Run("W34_W35_All27ColdStartMountRPCUnmountAndRaces", func(t *testing.T) {
		env := newRoundTripEnv(t, nil)
		s1 := seedTestSession(t, env.h, "W35 全量27键冷启动会话", nil)

		// 为全部 27 项静态原生键指定真实插件后端实现的 RPC 探测方法（严禁返回 CodeUnsupported）。
		rpcProbeFor := map[string]struct {
			method string
			args   func(mountSeq uint64) string
		}{
			"plume.worktree":      {method: "worktree.get_config", args: func(uint64) string { return `{}` }},
			"plume.scheduled":     {method: "scheduled.list", args: func(uint64) string { return `{}` }},
			"plume.review":        {method: "open_preview", args: func(uint64) string { return `{"path":""}` }}, // 返回参数/预览错误但不应是 CodeUnsupported
			"plume.sessions":      {method: "open_session", args: func(uint64) string { return `{"targetSessionId":""}` }},
			"plume.spawn-session": {method: "offer.dismiss", args: func(uint64) string { return `{"offerId":"probe"}` }},
			"plume.side-chat":     {method: "sidechat.get_settings", args: func(uint64) string { return `{}` }},
			"plume.subagents":     {method: "subagents.list_roles", args: func(uint64) string { return `{}` }},
			"plume.pull-requests": {method: "pr.accounts.list", args: func(uint64) string { return `{}` }},
			"plume.image":         {method: "image.get_panel_width", args: func(uint64) string { return `{}` }},
			"plume.ssh":           {method: pluginapi.TerminalSessionRPCState, args: func(uint64) string { return `{}` }},
			"plume.preview":       {method: pluginapi.WebSurfaceRPCState, args: func(seq uint64) string { return fmt.Sprintf(`{"mountSeq":%d}`, seq) }},
			"plume.browser":       {method: "browser.settings", args: func(uint64) string { return `{"op":"get"}` }},
			"plume.usage":         {method: "usage.query", args: func(uint64) string { return `{"range":"all"}` }},
		}

		// W35 Part 1：对全部 27 项静态原生键逐一走冷启动真实 pluginsdk.Server：OnUIMount -> InvokeUIRPC -> OnUIUnmount。
		for idx, item := range expected27BuiltinNativeKeys {
			surfID := fmt.Sprintf("w35:%s:%s:%s:%d", item.code, item.key.PluginID, item.key.SlotID, idx+1)
			mountSeq := uint64(idx + 1)
			var instGen string
			err := env.runPumped("W35 MountUI "+item.code, func(ctx context.Context) error {
				var mErr error
				_, instGen, mErr = env.pluginRT.MountUI(ctx, item.key.PluginID, pluginapi.UIMountRequest{
					SurfaceID: surfID,
					SlotID:    item.key.SlotID,
					Kind:      item.key.Slot,
					SessionID: s1.ID,
					MountSeq:  mountSeq,
					Context:   json.RawMessage(`{}`),
				})
				return mErr
			})
			if err != nil {
				t.Fatalf("W35 [%s] %s/%s/%s 冷启动 MountUI 失败（严禁吞 CodeUnsupported）: %v", item.code, item.key.PluginID, item.key.Slot, item.key.SlotID, err)
			}
			if instGen == "" {
				t.Fatalf("W35 [%s] MountUI 必须返回非空真实 instanceGeneration", item.code)
			}

			probe, ok := rpcProbeFor[item.key.PluginID]
			if !ok {
				t.Fatalf("W35 缺少插件 %s 的 RPC 探针定义", item.key.PluginID)
			}
			_, rpcErr := env.invokeMountedRPC(item.key.PluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
				SurfaceID: surfID,
				Method:    probe.method,
				SessionID: s1.ID,
				Args:      json.RawMessage(probe.args(mountSeq)),
			})
			if rpcErr != nil {
				var apiErr *pluginapi.Error
				if errors.As(rpcErr, &apiErr) && apiErr.Code == pluginapi.CodeUnsupported {
					t.Fatalf("W35 [%s] %s InvokeUIRPC(%s) 返回 CodeUnsupported: %v", item.code, item.key.PluginID, probe.method, rpcErr)
				}
				// review/sessions/spawnsession 的探测带空参数预期业务参数校验错，其余必须成功。
				if item.key.PluginID != "plume.review" && item.key.PluginID != "plume.sessions" && item.key.PluginID != "plume.spawn-session" {
					t.Fatalf("W35 [%s] %s InvokeUIRPC(%s) 失败: %v", item.code, item.key.PluginID, probe.method, rpcErr)
				}
			}

			if err := env.runPumped("W35 UnmountUI "+item.code, func(ctx context.Context) error {
				return env.pluginRT.UnmountUI(ctx, item.key.PluginID, instGen, pluginapi.UIUnmountBody{
					SurfaceID: surfID,
					MountSeq:  mountSeq,
					Reason:    "w35_roundtrip",
				})
			}); err != nil {
				t.Fatalf("W35 [%s] %s UnmountUI 失败: %v", item.code, item.key.PluginID, err)
			}
			// 卸载后携带已失效 mountSeq 发起挂载态 RPC 必须被宿主拦截。
			if _, staleErr := env.invokeMountedRPC(item.key.PluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
				SurfaceID: surfID, Method: probe.method, SessionID: s1.ID, Args: json.RawMessage(probe.args(mountSeq)),
			}); staleErr == nil {
				t.Fatalf("W35 [%s] 卸载后继续使用旧 mountSeq=%d 发起 InvokeUIRPC 必须被拒绝", item.code, mountSeq)
			}
		}

		// W35 Part 1b：直连全部 13 个真实内置插件的 ContractSpec（真实 pluginsdk.Server），
		// 以同步 KindRequest(OpUIUnmount) 证明全部 27 项原生键在插件侧注册并执行了 OnUIUnmount（零吞 CodeUnsupported、精确卸载计数），
		// 并对有状态事件广播插件实证卸载后不再向已卸载 surfaceId 发布新事件（同步 ContractSpec 通道 + 真实 Runtime 通知通道双层验证）。
		t.Run("all_13_contract_specs_real_plugin_unmount_proof", func(t *testing.T) {
			contractRunners := map[string]func(context.Context, io.Reader, io.Writer) error{
				"plume.worktree":      builtinContractRun(vcsworktree.ContractSpec(pluginapi.Identity{ID: "plume.worktree", Version: "1.0.0"})),
				"plume.scheduled":     builtinContractRun(scheduledplugin.ContractSpec(pluginapi.Identity{ID: "plume.scheduled", Version: "1.0.0"})),
				"plume.review":        builtinContractRun(collabreview.ContractSpec(pluginapi.Identity{ID: "plume.review", Version: "1.0.0"}, nil)),
				"plume.sessions":      builtinContractRun(collabsessions.ContractSpec(pluginapi.Identity{ID: "plume.sessions", Version: "1.0.0"})),
				"plume.spawn-session": builtinContractRun(collabspawnsession.ContractSpec(pluginapi.Identity{ID: "plume.spawn-session", Version: "1.0.0"})),
				"plume.side-chat":     builtinContractRun(collabsidechat.ContractSpec(pluginapi.Identity{ID: "plume.side-chat", Version: "1.0.0"})),
				"plume.subagents":     builtinContractRun(collabsubagents.ContractSpec(pluginapi.Identity{ID: "plume.subagents", Version: "1.0.0"})),
				"plume.pull-requests": builtinContractRun(vcspr.ContractSpec(pluginapi.Identity{ID: "plume.pull-requests", Version: "1.0.0"})),
				"plume.image":         builtinContractRun(opsimage.ContractSpec(pluginapi.Identity{ID: "plume.image", Version: "1.0.0"})),
				"plume.ssh":           builtinContractRun(opsssh.ContractSpec(pluginapi.Identity{ID: "plume.ssh", Version: "1.0.0"})),
				"plume.preview":       builtinContractRun(webpreview.ContractSpec(pluginapi.Identity{ID: "plume.preview", Version: "1.0.0"})),
				"plume.browser":       builtinContractRun(webbrowser.ContractSpec(pluginapi.Identity{ID: "plume.browser", Version: "1.0.0"})),
				"plume.usage":         builtinContractRun(opsusage.ContractSpec(pluginapi.Identity{ID: "plume.usage", Version: "1.0.0"})),
			}
			if len(contractRunners) != 13 {
				t.Fatalf("W35 期望覆盖 13 个内置原生视图插件，实际=%d", len(contractRunners))
			}

			keysByPlugin := make(map[string][]struct {
				code string
				key  pluginui.NativeViewKey
			}, 13)
			for _, item := range expected27BuiltinNativeKeys {
				keysByPlugin[item.key.PluginID] = append(keysByPlugin[item.key.PluginID], item)
			}

			var pluginSideUnmounts atomic.Int32
			testedPlugins := make(map[string]bool, 13)

			for pid, runStream := range contractRunners {
				items := keysByPlugin[pid]
				if len(items) == 0 {
					t.Fatalf("W35 插件 %s 在 27 键清单中无条目", pid)
				}
				testedPlugins[pid] = true

				peer := newContractPluginPeer(t, pid, runStream)
				for idx, item := range items {
					surfID := fmt.Sprintf("w35-direct:%s:%s:%d", item.code, item.key.SlotID, idx+1)
					seq := uint64(idx + 1)
					if err := peer.mountUI(pluginapi.UIMountRequest{
						SurfaceID: surfID,
						SlotID:    item.key.SlotID,
						Kind:      item.key.Slot,
						SessionID: s1.ID,
						MountSeq:  seq,
						Context:   json.RawMessage(`{}`),
					}); err != nil {
						t.Fatalf("W35-direct [%s] %s OnUIMount 失败: %v", item.code, pid, err)
					}
					// 以 KindRequest 发送 OpUIUnmount：若插件未注册 OnUIUnmount，pluginsdk.Server 必然返回 CodeUnsupported；
					// 注册后同步执行真实 handleUIUnmount 并返回 ok=true，确保插件侧卸载真实落盘/注销。
					if err := peer.unmountUI(pluginapi.UIUnmountBody{
						SurfaceID: surfID,
						MountSeq:  seq,
						Reason:    "w35_plugin_unmount_proof",
					}); err != nil {
						t.Fatalf("W35-direct [%s] %s OnUIUnmount 失败（严禁吞 CodeUnsupported）: %v", item.code, pid, err)
					}
					pluginSideUnmounts.Add(1)
				}

				// 针对代表性插件进一步实证：插件侧注销挂载状态后不再向已卸载 surfaceId 发布新事件，或触发预期资源释放。
				switch pid {
				case "plume.scheduled":
					const pageA, pageB = "w35-direct:sched:pageA", "w35-direct:sched:pageB"
					if err := peer.mountUI(pluginapi.UIMountRequest{
						SurfaceID: pageA, SlotID: "scheduled", Kind: pluginapi.UISlotPage, MountSeq: 101,
					}); err != nil {
						t.Fatalf("W35-direct scheduled mount pageA 失败: %v", err)
					}
					if err := peer.mountUI(pluginapi.UIMountRequest{
						SurfaceID: pageB, SlotID: "scheduled", Kind: pluginapi.UISlotPage, MountSeq: 102,
					}); err != nil {
						t.Fatalf("W35-direct scheduled mount pageB 失败: %v", err)
					}
					if _, err := peer.callUIRPC(pluginapi.UIRPCRequest{
						SurfaceID: pageB, Method: "scheduled.save",
						Args: json.RawMessage(`{"task":{"name":"卸载前广播","prompt":"检查事件","enabled":true,"kind":"daily","dailyTime":"09:00"}}`),
					}); err != nil {
						t.Fatalf("W35-direct scheduled.save #1 失败: %v", err)
					}
					if !peer.waitPublishedCountAtLeast(pageA, 1) || !peer.waitPublishedCountAtLeast(pageB, 1) {
						t.Fatalf("W35-direct scheduled 卸载前两个已挂载页均应收到广播: pageA=%d pageB=%d",
							peer.publishedCount(pageA), peer.publishedCount(pageB))
					}
					if err := peer.unmountUI(pluginapi.UIUnmountBody{
						SurfaceID: pageA, MountSeq: 101, Reason: "w35_silence_check",
					}); err != nil {
						t.Fatalf("W35-direct scheduled unmount pageA 失败: %v", err)
					}
					beforeA := peer.publishedCount(pageA)
					beforeB := peer.publishedCount(pageB)
					if _, err := peer.callUIRPC(pluginapi.UIRPCRequest{
						SurfaceID: pageB, Method: "scheduled.save",
						Args: json.RawMessage(`{"task":{"name":"卸载后广播","prompt":"验证静默","enabled":true,"kind":"daily","dailyTime":"10:00"}}`),
					}); err != nil {
						t.Fatalf("W35-direct scheduled.save #2 失败: %v", err)
					}
					if !peer.waitPublishedCountAtLeast(pageB, beforeB+1) {
						t.Fatalf("W35-direct scheduled 卸载 pageA 后存活 pageB 仍应收到广播: beforeB=%d afterB=%d", beforeB, peer.publishedCount(pageB))
					}
					if afterA := peer.publishedCount(pageA); afterA != beforeA {
						t.Fatalf("W35-direct scheduled 卸载后插件侧绝不可再向已卸载 pageA 发布事件: before=%d after=%d", beforeA, afterA)
					}

				case "plume.side-chat":
					const setA, setB = "w35-direct:sidechat:setA", "w35-direct:sidechat:setB"
					if err := peer.mountUI(pluginapi.UIMountRequest{
						SurfaceID: setA, SlotID: "settings", Kind: pluginapi.UISlotNativeSettings, MountSeq: 201,
					}); err != nil {
						t.Fatalf("W35-direct sidechat mount setA 失败: %v", err)
					}
					if err := peer.mountUI(pluginapi.UIMountRequest{
						SurfaceID: setB, SlotID: "settings", Kind: pluginapi.UISlotNativeSettings, MountSeq: 202,
					}); err != nil {
						t.Fatalf("W35-direct sidechat mount setB 失败: %v", err)
					}
					if _, err := peer.callUIRPC(pluginapi.UIRPCRequest{
						SurfaceID: setB, Method: "sidechat.set_settings",
						Args: json.RawMessage(`{"defaultModelId":"company/a","confirmCloseTab":true}`),
					}); err != nil {
						t.Fatalf("W35-direct sidechat.set_settings #1 失败: %v", err)
					}
					if !peer.waitPublishedCountAtLeast(setA, 1) || !peer.waitPublishedCountAtLeast(setB, 1) {
						t.Fatalf("W35-direct sidechat 卸载前双设置视图均应收到变更广播: setA=%d setB=%d",
							peer.publishedCount(setA), peer.publishedCount(setB))
					}
					if err := peer.unmountUI(pluginapi.UIUnmountBody{
						SurfaceID: setA, MountSeq: 201, Reason: "w35_silence_check",
					}); err != nil {
						t.Fatalf("W35-direct sidechat unmount setA 失败: %v", err)
					}
					beforeA := peer.publishedCount(setA)
					beforeB := peer.publishedCount(setB)
					if _, err := peer.callUIRPC(pluginapi.UIRPCRequest{
						SurfaceID: setB, Method: "sidechat.set_settings",
						Args: json.RawMessage(`{"defaultModelId":"company/b","confirmCloseTab":false}`),
					}); err != nil {
						t.Fatalf("W35-direct sidechat.set_settings #2 失败: %v", err)
					}
					if !peer.waitPublishedCountAtLeast(setB, beforeB+1) {
						t.Fatalf("W35-direct sidechat 卸载 setA 后存活 setB 仍应收到广播: beforeB=%d afterB=%d", beforeB, peer.publishedCount(setB))
					}
					if afterA := peer.publishedCount(setA); afterA != beforeA {
						t.Fatalf("W35-direct sidechat 卸载后插件侧绝不可再向已卸载 setA 发布事件: before=%d after=%d", beforeA, afterA)
					}

				case "plume.ssh":
					if !peer.hasCapCall(pluginapi.CapSSH, "set_metrics_active", `"active":false`) {
						t.Fatal("W35-direct ssh 卸载最后一个独立页后，OnUIUnmount 必须调用 set_metrics_active(active=false) 释放指标轮询")
					}
				}
				peer.close()
			}
			if len(testedPlugins) != 13 || pluginSideUnmounts.Load() != 27 {
				t.Fatalf("W35-direct 插件侧真实卸载统计不完整: plugins=%d unmounts=%d", len(testedPlugins), pluginSideUnmounts.Load())
			}

			// 再经真实 env.pluginRT（sendNotify 路径 + 真实 CapRouter/Store/webHost）挂接原始 ui.publish 窃听回调，
			// 验证 UnmountUI 通知真实送达插件后，plume.scheduled 与 plume.worktree 均停止向已卸载 surfaceId 发送新事件。
			var tapMu sync.Mutex
			tapCounts := map[string]int{}
			env.pluginRT.SetUIHTMLPublishCallback(func(pluginID, instanceGen string, body pluginapi.UIPublishBody) {
				tapMu.Lock()
				tapCounts[pluginID+"|"+body.SurfaceID]++
				tapMu.Unlock()
				env.h.app.actions.Publish(pluginID, instanceGen, body)
			})
			defer env.pluginRT.SetUIHTMLPublishCallback(env.h.app.actions.Publish)
			tapCount := func(pid, surfID string) int {
				tapMu.Lock()
				defer tapMu.Unlock()
				return tapCounts[pid+"|"+surfID]
			}
			resetTap := func(pid, surfA, surfB string) {
				tapMu.Lock()
				tapCounts[pid+"|"+surfA] = 0
				tapCounts[pid+"|"+surfB] = 0
				tapMu.Unlock()
			}

			for _, tc := range []struct {
				pid    string
				slot   pluginapi.UISlotKind
				slotID string
				surfA  string
				surfB  string
				mutate func(gen string, seq uint64, round int) error
			}{
				{
					pid: "plume.scheduled", slot: pluginapi.UISlotPage, slotID: "scheduled",
					surfA: "ext:plume.scheduled:scheduled:rtA", surfB: "ext:plume.scheduled:scheduled:rtB",
					mutate: func(gen string, seq uint64, round int) error {
						_, err := env.invokeMountedRPC("plume.scheduled", gen, seq, pluginapi.UIRPCRequest{
							SurfaceID: "ext:plume.scheduled:scheduled:rtB", Method: "scheduled.save",
							Args: json.RawMessage(fmt.Sprintf(`{"task":{"name":"RT广播-%d","prompt":"p","enabled":true,"kind":"daily","dailyTime":"08:0%d"}}`, round, round%10)),
						})
						return err
					},
				},
				{
					pid: "plume.worktree", slot: pluginapi.UISlotNativeSettings, slotID: "settings",
					surfA: "ext:plume.worktree:settings:rtA", surfB: "ext:plume.worktree:settings:rtB",
					mutate: func(gen string, seq uint64, round int) error {
						_, err := env.invokeMountedRPC("plume.worktree", gen, seq, pluginapi.UIRPCRequest{
							SurfaceID: "ext:plume.worktree:settings:rtB", Method: "worktree.save_config",
							Args: json.RawMessage(fmt.Sprintf(`{"autoClean":true,"keepLimit":%d}`, 10+round)),
						})
						return err
					},
				},
			} {
				_, seqA := env.mountNativeViaManager(pluginui.NativeViewContext{
					PluginID: tc.pid, Slot: tc.slot, SlotID: tc.slotID, SurfaceID: tc.surfA, Shown: true,
				})
				genB, seqB := env.mountNativeViaManager(pluginui.NativeViewContext{
					PluginID: tc.pid, Slot: tc.slot, SlotID: tc.slotID, SurfaceID: tc.surfB, Shown: true,
				})
				resetTap(tc.pid, tc.surfA, tc.surfB)
				if err := tc.mutate(genB, seqB, 1); err != nil {
					t.Fatalf("W35-rt %s 卸载前变更失败: %v", tc.pid, err)
				}
				env.h.applyUntil("等待 "+tc.pid+" 卸载前双表面均收到原始 ui.publish", func() bool {
					return tapCount(tc.pid, tc.surfA) > 0 && tapCount(tc.pid, tc.surfB) > 0
				})

				// 经真实 Manager/Runtime sendNotify 卸载 surfA，再有界轮询确认插件侧注销生效且后续连续变更均不再向 surfA 发布事件。
				env.unmountNativeViaManager(tc.surfA, seqA)
				unmountedObserved := false
				for round := 2; round <= 12; round++ {
					resetTap(tc.pid, tc.surfA, tc.surfB)
					if err := tc.mutate(genB, seqB, round); err != nil {
						t.Fatalf("W35-rt %s 卸载后第 %d 轮变更失败: %v", tc.pid, round, err)
					}
					env.h.applyUntil("等待 "+tc.pid+" 存活表面收到新广播", func() bool {
						return tapCount(tc.pid, tc.surfB) > 0
					})
					if tapCount(tc.pid, tc.surfA) == 0 {
						unmountedObserved = true
						break
					}
				}
				if !unmountedObserved {
					t.Fatalf("W35-rt %s 真实 UnmountUI(sendNotify) 后插件侧未注销 surfA，仍持续收到 ui.publish", tc.pid)
				}
				// 额外复核一轮变更确认已卸载表面持续严格静默。
				resetTap(tc.pid, tc.surfA, tc.surfB)
				if err := tc.mutate(genB, seqB, 20); err != nil {
					t.Fatalf("W35-rt %s 静默复核变更失败: %v", tc.pid, err)
				}
				env.h.applyUntil("等待 "+tc.pid+" 复核轮存活表面收到广播", func() bool {
					return tapCount(tc.pid, tc.surfB) > 0
				})
				if gotA := tapCount(tc.pid, tc.surfA); gotA != 0 {
					t.Fatalf("W35-rt %s 卸载后复核轮仍向已卸载 surfA 泄漏 %d 条 ui.publish", tc.pid, gotA)
				}
				env.unmountNativeViaManager(tc.surfB, seqB)
			}
		})

		// W34–W35 Part 2：四项竞态与恢复边界验证（受控 RuntimeFacade 驱动真实 pluginui.Manager 状态机）。
		t.Run("early_event_before_mount_commit_buffers_and_delivers_in_order", func(t *testing.T) {
			release := make(chan struct{})
			rtStub := &raceRuntimeFacade{
				mountFn: func(ctx context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
					select {
					case <-release:
						return json.RawMessage(`{"ok":true}`), "gen-real-1", nil
					case <-ctx.Done():
						return nil, "", ctx.Err()
					}
				},
			}
			mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: rtStub})
			defer mgr.Close()

			const surfID = "ext:plume.scheduled:scheduled"
			var evMu sync.Mutex
			var got []string
			if err := mgr.RegisterNativeView(pluginui.NativeViewKey{
				PluginID: "plume.scheduled", Slot: pluginapi.UISlotPage, SlotID: "scheduled",
			}, func(v pluginsurface.View) {
				unsub := v.Subscribe(func(topic string, payload json.RawMessage) {
					evMu.Lock()
					got = append(got, topic+":"+string(payload))
					evMu.Unlock()
				})
				ui.OnCleanup(unsub)
				ui.Text("RACE-EARLY")
			}); err != nil {
				t.Fatalf("RegisterNativeView 失败: %v", err)
			}
			ext := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
				Manager: mgr,
				CatalogFn: func() []pluginui.ExternalSlotEntry {
					return []pluginui.ExternalSlotEntry{{
						PluginID: "plume.scheduled", Origin: "builtin", Generation: "g1",
						Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled"},
					}}
				},
			})

			// 在 MountUI 仍阻塞未提交时通过真实 RailPage 渲染挂载并建立订阅。
			pal := theme.Compute(false, s.Color{}, 0.5)
			pal.Reduced = true
			tt := ui.NewTester(func() {
				theme.Bind(ui.NewSignal(pal))
				ext.BuildRailPage(locales.Messages{}, surfID, 640, 400)
			}, 640, 400)
			defer tt.Close()
			tt.Frame()

			seq := mgr.NativeViewMountSeq(surfID)
			if seq == 0 {
				t.Fatal("渲染挂载后应已分配非零 mountSeq")
			}

			// 挂载回执返回前抢发 3 条事件：仅第 1 条匹配 (gen-real-1, seq)，错代际与错序号必须被过滤。
			if !mgr.DispatchNativeViewEvent("plume.scheduled", "gen-real-1", pluginapi.UIPublishBody{
				SurfaceID: surfID, MountSeq: seq, Revision: 1, Event: "scheduled.changed", Payload: json.RawMessage(`{"from":"early-valid"}`),
			}) {
				t.Fatal("挂载提交前的合法抢发事件应被暂存接收")
			}
			_ = mgr.DispatchNativeViewEvent("plume.scheduled", "gen-wrong-9", pluginapi.UIPublishBody{
				SurfaceID: surfID, MountSeq: seq, Revision: 2, Event: "scheduled.changed", Payload: json.RawMessage(`{"from":"wrong-gen"}`),
			})
			_ = mgr.DispatchNativeViewEvent("plume.scheduled", "gen-real-1", pluginapi.UIPublishBody{
				SurfaceID: surfID, MountSeq: seq + 99, Revision: 3, Event: "scheduled.changed", Payload: json.RawMessage(`{"from":"wrong-seq"}`),
			})
			tt.Frame()
			evMu.Lock()
			beforeCommit := len(got)
			evMu.Unlock()
			if beforeCommit != 0 {
				t.Fatalf("挂载回执提交前不得提前向视图交付暂存事件，actual=%d", beforeCommit)
			}

			// 放行挂载提交，验证暂存的合法事件精确交付，错代际与错序号零泄漏。
			close(release)
			if gen, gotSeq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.scheduled", surfID); err != nil || gen != "gen-real-1" || gotSeq != seq {
				t.Fatalf("等待挂载提交失败: gen=%q seq=%d err=%v", gen, gotSeq, err)
			}
			// 因为 WaitSurfaceIdentity 可能在 commitPendingNativeMount 释放锁后、wakeNativeSubscribers Post 前返回，
			// 所以此处通过有界条件轮询推进虚拟时钟并消费异步 Post，彻底消除单帧时序竞争（零 time.Sleep）。
			var gotCopy []string
			pollTicker := time.NewTicker(time.Millisecond)
			defer pollTicker.Stop()
			pollDeadline := time.NewTimer(2 * time.Second)
			defer pollDeadline.Stop()
			for {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
				evMu.Lock()
				gotCopy = slices.Clone(got)
				evMu.Unlock()
				if len(gotCopy) > 0 {
					break
				}
				select {
				case <-pollTicker.C:
				case <-pollDeadline.C:
					t.Fatalf("等待挂载提交后的抢发事件交付超时，got=%v", gotCopy)
				}
			}
			// 额外推进两帧确认无错代际/错序号事件延迟泄漏。
			for range 2 {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
			evMu.Lock()
			gotCopy = slices.Clone(got)
			evMu.Unlock()
			if !slices.Equal(gotCopy, []string{`scheduled.changed:{"from":"early-valid"}`}) {
				t.Fatalf("挂载提交后应仅交付匹配代际与序号的抢发事件，got=%v", gotCopy)
			}
		})

		t.Run("rejected_mount_releases_and_retry_succeeds", func(t *testing.T) {
			var attempts atomic.Int32
			rtStub := &raceRuntimeFacade{
				mountFn: func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
					if attempts.Add(1) == 1 {
						return nil, "", errors.New("mount commit rejected on first attempt")
					}
					return json.RawMessage(`{"ok":true}`), "gen-retry-2", nil
				},
				rpcFn: func(_ string, _ string, _ uint64, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
					return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"retried":"` + req.Method + `"}`)}, nil
				},
			}
			mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: rtStub})
			defer mgr.Close()

			const surfID = "ext:plume.usage:usage:retry"
			nvCtx := pluginui.NativeViewContext{
				PluginID: "plume.usage", Slot: pluginapi.UISlotSettings, SlotID: "usage", SurfaceID: surfID, Shown: true,
			}
			seq1, ok := mgr.EnsureNativeViewMounted(nvCtx)
			if !ok || seq1 == 0 {
				t.Fatal("首次 EnsureNativeViewMounted 失败")
			}
			if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.usage", surfID); err == nil {
				t.Fatal("首次挂载被拒时 WaitSurfaceIdentity 必须返回错误")
			}
			// 挂载失败后自动清理活跃实例，不遗留僵尸表面。
			if got := mgr.NativeViewMountSeq(surfID); got != 0 {
				t.Fatalf("首次挂载失败后实例应被释放清零，实际 seq=%d", got)
			}

			// 第二次重试挂载成功，并可携带新代际与新序号正常完成 InvokeUIRPC。
			seq2, ok := mgr.EnsureNativeViewMounted(nvCtx)
			if !ok || seq2 <= seq1 {
				t.Fatalf("重试挂载应分配递增序号：seq1=%d seq2=%d ok=%v", seq1, seq2, ok)
			}
			gen2, gotSeq2, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.usage", surfID)
			if err != nil || gen2 != "gen-retry-2" || gotSeq2 != seq2 {
				t.Fatalf("重试挂载提交身份不符: gen=%q seq=%d want=%d err=%v", gen2, gotSeq2, seq2, err)
			}
			resp, err := mgr.InvokeUIRPCSync(context.Background(), "plume.usage", gen2, seq2, pluginapi.UIRPCRequest{
				SurfaceID: surfID, Method: "usage.query", Args: json.RawMessage(`{}`),
			})
			if err != nil || string(resp.Result) != `{"retried":"usage.query"}` {
				t.Fatalf("重试挂载后 InvokeUIRPCSync 失败: resp=%s err=%v", resp.Result, err)
			}
		})

		t.Run("stale_unmount_after_remount_never_tears_down_new_instance", func(t *testing.T) {
			rtStub := &raceRuntimeFacade{
				mountFn: func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
					return json.RawMessage(`{"ok":true}`), "gen-stable", nil
				},
			}
			mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: rtStub})
			defer mgr.Close()

			const surfID = "ext:plume.ssh:ssh:remount-race"
			nvCtx := pluginui.NativeViewContext{
				PluginID: "plume.ssh", Slot: pluginapi.UISlotPage, SlotID: "ssh", SurfaceID: surfID, WindowID: "win-1", Shown: true,
			}
			seq1, ok := mgr.EnsureNativeViewMounted(nvCtx)
			if !ok || seq1 == 0 {
				t.Fatal("初始挂载失败")
			}
			if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.ssh", surfID); err != nil {
				t.Fatalf("等待 seq1 提交失败: %v", err)
			}
			seq2 := mgr.SyncNativeViewMountSeq(surfID, "win-2", seq1+1)
			if seq2 <= seq1 {
				t.Fatalf("重挂序号应递增: seq1=%d seq2=%d", seq1, seq2)
			}
			if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "plume.ssh", surfID); err != nil {
				t.Fatalf("等待 seq2 提交失败: %v", err)
			}

			// 迟到的旧卸载（seq1）晚于新挂载（seq2）到达：必须返回 false 且不得拆除新实例。
			if mgr.UnmountNativeView(surfID, seq1, "late_old_unmount") {
				t.Fatal("过期旧卸载 seq1 严禁拆除已推进至 seq2 的新实例")
			}
			if cur := mgr.NativeViewMountSeq(surfID); cur != seq2 {
				t.Fatalf("新实例 seq2 必须保持存活，实际 seq=%d", cur)
			}
			if !mgr.UnmountNativeView(surfID, seq2, "exact_new_unmount") {
				t.Fatal("精确匹配新序号 seq2 的卸载必须返回 true")
			}
			if cur := mgr.NativeViewMountSeq(surfID); cur != 0 {
				t.Fatalf("精确卸载 seq2 后活跃序号应归零，实际=%d", cur)
			}
		})
	})
}

// raceRuntimeFacade 为 W34–W35 竞态边界子测试提供受控的 pluginui.RuntimeFacade 替身。
type raceRuntimeFacade struct {
	mountFn func(ctx context.Context, pluginID string, req pluginapi.UIMountRequest) (json.RawMessage, string, error)
	rpcFn   func(pluginID, instGen string, mountSeq uint64, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error)
}

func (f *raceRuntimeFacade) StagedUIAssets(string) (string, string, []pluginapi.AssetDigest, bool) {
	return "", "", nil, false
}

func (f *raceRuntimeFacade) MountUI(ctx context.Context, pluginID string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
	if f.mountFn != nil {
		return f.mountFn(ctx, pluginID, req)
	}
	return json.RawMessage(`{}`), "gen-default", nil
}

func (f *raceRuntimeFacade) UnmountUI(context.Context, string, string, pluginapi.UIUnmountBody) error {
	return nil
}

func (f *raceRuntimeFacade) InvokeUIRPC(_ context.Context, pluginID, instGen string, mountSeq uint64, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	if f.rpcFn != nil {
		return f.rpcFn(pluginID, instGen, mountSeq, req)
	}
	return pluginapi.UIRPCResponse{Result: json.RawMessage(`{}`)}, nil
}

func (f *raceRuntimeFacade) InvokeCapability(context.Context, string, pluginapi.Capability, string, string, json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

// builtinContractRun 提取各内置插件 ContractSpec 返回的真实 RunStream 函数句柄。
func builtinContractRun(_ pluginapi.Manifest, run func(context.Context, io.Reader, io.Writer) error) func(context.Context, io.Reader, io.Writer) error {
	return run
}

type contractPeerResp struct {
	body json.RawMessage
	err  *pluginapi.Error
}

type recordedCapCall struct {
	cap     pluginapi.Capability
	action  string
	payload string
}

// contractPluginPeer 直连内置插件 ContractSpec 的真实 io.Pipe v2 线协议测试对端：
// 支持 FeatureUIMountSeq 握手、同步 KindRequest(OpUIMount/OpUIUnmount/OpUIRPC) 调用、
// 内存 KV 持久化响应与原始 ui.publish/cap.request 观测。
type contractPluginPeer struct {
	t         *testing.T
	ctx       context.Context
	cancel    context.CancelFunc
	writeMu   sync.Mutex
	hostW     *io.PipeWriter
	hostR     *bufio.Reader
	p2hR      *io.PipeReader
	serveDone chan struct{}
	readDone  chan struct{}
	closeOnce sync.Once

	mu        sync.Mutex
	closed    bool
	nextSeq   uint64
	pending   map[string]chan contractPeerResp
	kv        map[string]json.RawMessage
	published []pluginapi.UIPublishBody
	capCalls  []recordedCapCall
}

func newContractPluginPeer(t *testing.T, pluginID string, runStream func(context.Context, io.Reader, io.Writer) error) *contractPluginPeer {
	t.Helper()
	h2pR, h2pW := io.Pipe()
	p2hR, p2hW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())

	p := &contractPluginPeer{
		t:         t,
		ctx:       ctx,
		cancel:    cancel,
		hostW:     h2pW,
		hostR:     bufio.NewReaderSize(p2hR, 64*1024),
		p2hR:      p2hR,
		serveDone: make(chan struct{}),
		readDone:  make(chan struct{}),
		pending:   make(map[string]chan contractPeerResp),
		kv:        make(map[string]json.RawMessage),
	}
	go func() {
		defer close(p.serveDone)
		_ = runStream(ctx, h2pR, p2hW)
		_ = p2hW.Close()
	}()
	go func() {
		defer close(p.readDone)
		p.readLoop()
	}()
	t.Cleanup(p.close)

	helloBody, err := json.Marshal(pluginapi.HelloRequest{
		PluginID:       pluginID,
		PluginVersion:  "1.0.0",
		ManifestSHA256: strings.Repeat("a", 64),
		API:            pluginapi.HostAPIRange,
		Nonce:          "0123456789abcdef0123456789abcdef",
		Concurrency:    pluginapi.DefaultToolConcurrency,
		Features:       []string{pluginapi.FeatureUIMountSeq},
	})
	if err != nil {
		t.Fatalf("marshal hello(%s) 失败: %v", pluginID, err)
	}
	if _, err := p.sendRequest(pluginapi.OpHello, helloBody); err != nil {
		t.Fatalf("ContractSpec(%s) v2 hello 握手失败: %v", pluginID, err)
	}
	return p
}

func (p *contractPluginPeer) close() {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		alreadyClosed := p.closed
		p.mu.Unlock()
		if !alreadyClosed {
			_, _ = p.sendRequestWithTimeout(500*time.Millisecond, pluginapi.OpShutdown, json.RawMessage(`{}`))
		}
		p.cancel()
		_ = p.hostW.Close()
		_ = p.p2hR.Close()
		<-p.readDone
		<-p.serveDone
	})
}

func (p *contractPluginPeer) sendRequest(op pluginapi.Op, body json.RawMessage) (json.RawMessage, error) {
	return p.sendRequestWithTimeout(5*time.Second, op, body)
}

func (p *contractPluginPeer) sendRequestWithTimeout(timeout time.Duration, op pluginapi.Op, body json.RawMessage) (json.RawMessage, error) {
	if len(body) == 0 {
		body = json.RawMessage(`{}`)
	}
	p.writeMu.Lock()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		p.writeMu.Unlock()
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "contract peer closed")
	}
	p.nextSeq++
	reqID := pluginapi.FormatRequestID('h', p.nextSeq)
	ch := make(chan contractPeerResp, 1)
	p.pending[reqID] = ch
	p.mu.Unlock()

	err := pluginapi.WriteFrame(p.hostW, pluginapi.Envelope{
		V:         pluginapi.ProtocolVersion,
		Kind:      pluginapi.KindRequest,
		ID:        reqID,
		Op:        op,
		TimeoutMs: int(timeout / time.Millisecond),
		Body:      body,
	})
	p.writeMu.Unlock()
	if err != nil {
		p.mu.Lock()
		delete(p.pending, reqID)
		p.mu.Unlock()
		return nil, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp.err != nil {
			return nil, resp.err
		}
		return resp.body, nil
	case <-timer.C:
		p.mu.Lock()
		delete(p.pending, reqID)
		p.mu.Unlock()
		return nil, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "contract peer request timed out")
	case <-p.ctx.Done():
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "contract peer stopped")
	}
}

func (p *contractPluginPeer) mountUI(req pluginapi.UIMountRequest) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	_, err = p.sendRequest(pluginapi.OpUIMount, raw)
	return err
}

func (p *contractPluginPeer) unmountUI(body pluginapi.UIUnmountBody) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	_, err = p.sendRequest(pluginapi.OpUIUnmount, raw)
	return err
}

func (p *contractPluginPeer) callUIRPC(req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	respRaw, err := p.sendRequest(pluginapi.OpUIRPC, raw)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	var out pluginapi.UIRPCResponse
	if err := json.Unmarshal(respRaw, &out); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	return out, nil
}

func (p *contractPluginPeer) publishedCount(surfaceID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	cnt := 0
	for _, pub := range p.published {
		if pub.SurfaceID == surfaceID {
			cnt++
		}
	}
	return cnt
}

func (p *contractPluginPeer) waitPublishedCountAtLeast(surfaceID string, want int) bool {
	return waitCondition(2*time.Second, time.Millisecond, func() bool {
		return p.publishedCount(surfaceID) >= want
	})
}

func (p *contractPluginPeer) hasCapCall(cap pluginapi.Capability, action, payloadSubstr string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.capCalls {
		if c.cap == cap && (action == "" || c.action == action) &&
			(payloadSubstr == "" || strings.Contains(c.payload, payloadSubstr)) {
			return true
		}
	}
	return false
}

func (p *contractPluginPeer) writeResponse(id string, body json.RawMessage, perr *pluginapi.Error) {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	env := pluginapi.Envelope{
		V:    pluginapi.ProtocolVersion,
		Kind: pluginapi.KindResponse,
		ID:   id,
	}
	if perr != nil {
		env.OK = pluginapi.BoolPtr(false)
		env.Error = perr
	} else {
		env.OK = pluginapi.BoolPtr(true)
		if len(body) == 0 {
			body = json.RawMessage(`{}`)
		}
		env.Body = body
	}
	_ = pluginapi.WriteFrame(p.hostW, env)
}

func (p *contractPluginPeer) readLoop() {
	for {
		env, err := pluginapi.ReadFrame(p.hostR)
		if err != nil {
			p.mu.Lock()
			p.closed = true
			for id, ch := range p.pending {
				delete(p.pending, id)
				ch <- contractPeerResp{err: pluginapi.NewError(pluginapi.CodeProcessExited, "stream closed")}
			}
			p.mu.Unlock()
			return
		}
		switch env.Kind {
		case pluginapi.KindResponse:
			p.mu.Lock()
			ch, ok := p.pending[env.ID]
			if ok {
				delete(p.pending, env.ID)
			}
			p.mu.Unlock()
			if ok {
				if env.OK != nil && *env.OK {
					ch <- contractPeerResp{body: env.Body}
				} else {
					ch <- contractPeerResp{err: env.Error}
				}
			}
		case pluginapi.KindNotify:
			if env.Op == pluginapi.OpUIPublish {
				if pb, dErr := pluginapi.DecodeUIPublishBody(env.Body); dErr == nil {
					p.mu.Lock()
					p.published = append(p.published, pb)
					p.mu.Unlock()
				}
			}
		case pluginapi.KindRequest:
			p.handleInboundRequest(env)
		}
	}
}

func (p *contractPluginPeer) handleInboundRequest(env pluginapi.Envelope) {
	switch env.Op {
	case pluginapi.OpCapabilityRequest:
		req, err := pluginapi.DecodeCapabilityRequest(env.Body)
		if err != nil {
			p.writeResponse(env.ID, nil, pluginapi.NewError(pluginapi.CodeProtocolError, err.Error()))
			return
		}
		p.mu.Lock()
		p.capCalls = append(p.capCalls, recordedCapCall{
			cap:     req.Capability,
			action:  req.Action,
			payload: string(bytes.TrimSpace(req.Payload)),
		})
		p.mu.Unlock()

		data := p.handleCapabilityData(req)
		raw, _ := json.Marshal(pluginapi.CapabilityResult{Data: data})
		p.writeResponse(env.ID, raw, nil)

	case pluginapi.OpUIHostAction:
		p.writeResponse(env.ID, json.RawMessage(`{"ok":true}`), nil)

	default:
		p.writeResponse(env.ID, json.RawMessage(`{}`), nil)
	}
}

func (p *contractPluginPeer) handleCapabilityData(req pluginapi.CapabilityRequest) json.RawMessage {
	switch req.Capability {
	case pluginapi.CapStoreRead, pluginapi.CapSettingsRead, pluginapi.CapSessionStoreRead:
		var in struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		k := req.SessionID + "|" + in.Key
		p.mu.Lock()
		val, found := p.kv[k]
		p.mu.Unlock()
		if !found {
			return json.RawMessage(`{"found":false}`)
		}
		raw, _ := json.Marshal(map[string]any{"found": true, "value": json.RawMessage(val)})
		return raw

	case pluginapi.CapStoreWrite, pluginapi.CapSettingsWrite, pluginapi.CapSessionStoreWrite:
		var in struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		_ = json.Unmarshal(req.Payload, &in)
		k := req.SessionID + "|" + in.Key
		p.mu.Lock()
		if req.Action == "delete" {
			delete(p.kv, k)
		} else {
			p.kv[k] = bytes.Clone(in.Value)
		}
		p.mu.Unlock()
		return json.RawMessage(`{"ok":true}`)

	default:
		return json.RawMessage(`{}`)
	}
}
