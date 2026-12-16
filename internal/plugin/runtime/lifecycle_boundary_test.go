// lifecycle_boundary_test.go 验证插件运行时在启动失败、停用、重新启用、宿主直接停用漂移与应用退出四种顺序下的
// 目录快照、IsPluginEnabled、Agent 工具注册与错误可查记录一致性。
package pluginruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"

	"plume/internal/core/agent"
	"plume/internal/core/providers"
	pluginhost "plume/internal/plugin/host"
)

type boundaryFakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*boundaryFakeTimer
}

type boundaryFakeTimer struct {
	clk     *boundaryFakeClock
	fireAt  time.Time
	fn      func()
	stopped bool
	fired   bool
}

func newBoundaryFakeClock(start time.Time) *boundaryFakeClock {
	return &boundaryFakeClock{now: start}
}

func (c *boundaryFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *boundaryFakeClock) AfterFunc(d time.Duration, fn func()) pluginhost.Stoppable {
	c.mu.Lock()
	tm := &boundaryFakeTimer{clk: c, fireAt: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, tm)
	c.mu.Unlock()
	return tm
}

func (tm *boundaryFakeTimer) Stop() bool {
	tm.clk.mu.Lock()
	defer tm.clk.mu.Unlock()
	if tm.stopped || tm.fired {
		return false
	}
	tm.stopped = true
	return true
}

func (c *boundaryFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	var remain []*boundaryFakeTimer
	for _, tm := range c.timers {
		if tm.stopped {
			continue
		}
		if !tm.fireAt.After(c.now) {
			tm.fired = true
			due = append(due, tm.fn)
		} else {
			remain = append(remain, tm)
		}
	}
	c.timers = remain
	c.mu.Unlock()
	for _, fn := range due {
		fn()
	}
}

func TestParseInstanceGenTag(t *testing.T) {
	if gen, ok := ParseInstanceGenTag("plume.browser", "inst:plume.browser:7"); !ok || gen != 7 {
		t.Fatalf("expected valid gen=7, got gen=%d ok=%v", gen, ok)
	}
	for _, bad := range []struct{ pid, tag string }{
		{"plume.browser", ""},
		{"plume.browser", "inst:plume.ssh:7"},
		{"plume.browser", "inst:plume.browser:0"},
		{"plume.browser", "inst:plume.browser:abc"},
		{"", "inst::1"},
	} {
		if gen, ok := ParseInstanceGenTag(bad.pid, bad.tag); ok || gen != 0 {
			t.Fatalf("expected invalid (%q, %q), got gen=%d ok=%v", bad.pid, bad.tag, gen, ok)
		}
	}
}

func TestRuntimeLifecycleSequencesCatalogToolsAndErrorsConsistent(t *testing.T) {
	ctx := context.Background()
	clk := newBoundaryFakeClock(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
	rt := NewWithConfig(pluginhost.Config{
		DataDir:             t.TempDir(),
		Clock:               clk,
		CircuitThreshold:    2,
		CircuitOpenDuration: 10 * time.Second,
	}, nil)
	t.Cleanup(func() { _ = rt.Close(ctx) })

	reg := agent.NewRegistry()
	rt.BindAgent(reg)

	const pluginID = "plume.boundary-probe"
	const toolName = "probe_ping"
	const qualifiedTool = pluginID + "/" + toolName

	var failStartup atomic.Bool
	failStartup.Store(true)

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              pluginID,
		DisplayName:     "Boundary Probe",
		Version:         "1.0.0",
		API:             pluginapi.V2_2Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Tools: []pluginapi.ToolDef{{
			Name:        toolName,
			Description: "Boundary probe tool",
			InputSchema: []byte(`{"type":"object","properties":{}}`),
		}},
	}
	if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: manifest,
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			if failStartup.Load() {
				return errors.New("simulated startup boom")
			}
			srv := pluginsdk.New(pluginapi.Identity{ID: pluginID, Version: "1.0.0"})
			srv.Tool(toolName, manifest.Tools[0].InputSchema, func(_ context.Context, _ pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
				return pluginapi.ToolResult{Content: "pong"}, nil
			})
			return srv.RunStream(runCtx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin: %v", err)
	}

	var mu sync.Mutex
	var catalogSplits []string
	var disabledEvents []string
	var recordedErrors []error
	rt.SetErrorCallback(func(err error) {
		mu.Lock()
		recordedErrors = append(recordedErrors, err)
		mu.Unlock()
	})
	rt.SetOnPluginDisabledCallback(func(ev PluginDisabledEvent) {
		mu.Lock()
		disabledEvents = append(disabledEvents, ev.PluginID)
		mu.Unlock()
	})
	hasActiveAgentTool := func() bool {
		_, ok := reg.LookupFor("sess-1", qualifiedTool, rt.ToolFilter())
		return ok
	}
	catalogEntry := func() (PluginEntry, bool) {
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == pluginID {
				return e, true
			}
		}
		return PluginEntry{}, false
	}
	// 每次对外发布目录变更时，CatalogSnapshot / IsPluginEnabled / Agent 对话工具三者必须严格一致（零中间态裂脑）。
	rt.SetOnCatalogChangedCallback(func() {
		e, ok := catalogEntry()
		if !ok {
			return
		}
		wantEnabled := e.Status == "enabled"
		gotEnabled := rt.IsPluginEnabled(pluginID)
		gotTool := hasActiveAgentTool()
		if wantEnabled != gotEnabled || wantEnabled != gotTool {
			mu.Lock()
			catalogSplits = append(catalogSplits, e.Status)
			mu.Unlock()
		}
	})

	// 1. 启动失败：首次失败记录可查诊断并呈现 Phase=="faulted"；达到熔断阈值后自动移除对话工具并切为 unavailable，
	// 冷却到期后自动恢复 enabled 与对话工具，全程保持 DesiredEnabled=true 不误翻用户开关。
	if _, err := rt.Host().CallToolWithContext(ctx, qualifiedTool, pluginapi.ToolCall{Tool: toolName}, nil); err == nil {
		t.Fatal("expected first startup failure error")
	}
	if e, ok := catalogEntry(); !ok || !e.DesiredEnabled || e.Phase != "faulted" || e.Reason == "" {
		t.Fatalf("first startup failure must expose faulted phase and queryable reason, got ok=%v entry=%+v", ok, e)
	}
	mu.Lock()
	startDiagCount := len(recordedErrors)
	mu.Unlock()
	if startDiagCount == 0 {
		t.Fatal("startup failure must leave queryable diagnostic error via onError")
	}
	if _, err := rt.Host().CallToolWithContext(ctx, qualifiedTool, pluginapi.ToolCall{Tool: toolName}, nil); err == nil {
		t.Fatal("expected second startup failure to open circuit")
	}
	if e, ok := catalogEntry(); !ok || !e.DesiredEnabled || e.Status != "unavailable" || e.Phase != "faulted" || e.Reason == "" {
		t.Fatalf("open-circuit startup failure must expose DesiredEnabled=true + unavailable/faulted, got ok=%v entry=%+v", ok, e)
	}
	if rt.IsPluginEnabled(pluginID) || hasActiveAgentTool() {
		t.Fatalf("open-circuit plugin must remove dialog tools: enabled=%v tool=%v", rt.IsPluginEnabled(pluginID), hasActiveAgentTool())
	}
	// 熔断冷却到期后自动恢复目录状态与对话工具。
	clk.Advance(11 * time.Second)
	if e, ok := catalogEntry(); !ok || e.Status != "enabled" || e.Phase != "stopped" {
		t.Fatalf("circuit cooldown expiry must restore enabled/stopped catalog state, got ok=%v entry=%+v", ok, e)
	}
	if !rt.IsPluginEnabled(pluginID) || !hasActiveAgentTool() {
		t.Fatalf("circuit cooldown expiry must restore runtime active state and dialog tool: enabled=%v tool=%v", rt.IsPluginEnabled(pluginID), hasActiveAgentTool())
	}

	// 2. 宿主侧直接停用/启用（不经过 rt.SetPluginEnabled）：活跃集漂移必须触发自动对账，同步移除/恢复对话工具与触发 onPluginDisabled。
	if err := rt.Host().SetUserEnabled(ctx, pluginID, false); err != nil {
		t.Fatalf("Host.SetUserEnabled(false): %v", err)
	}
	if rt.IsPluginEnabled(pluginID) || hasActiveAgentTool() {
		t.Fatalf("host-driven disable drift must update runtime active state and dialog tool: enabled=%v tool=%v", rt.IsPluginEnabled(pluginID), hasActiveAgentTool())
	}
	if err := rt.Host().SetUserEnabled(ctx, pluginID, true); err != nil {
		t.Fatalf("Host.SetUserEnabled(true): %v", err)
	}
	if !rt.IsPluginEnabled(pluginID) || !hasActiveAgentTool() {
		t.Fatal("host-driven re-enable drift must restore runtime active state and dialog tool")
	}

	// 2b. 声明真实缺失服务依赖的插件：目录呈现 unavailable/degraded + 可查 Reason，记录可查诊断错误，且不向对话暴露工具。
	const depPluginID = "plume.missing-dep-probe"
	mu.Lock()
	beforeDepDiagCount := len(recordedErrors)
	mu.Unlock()
	if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              depPluginID,
			DisplayName:     "Missing Dep Probe",
			Version:         "1.0.0",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
			Inject:          []string{"svc.nonexistent"},
			Tools: []pluginapi.ToolDef{{
				Name:        "dep_tool",
				Description: "Tool blocked by missing dependency",
				InputSchema: []byte(`{"type":"object","properties":{}}`),
			}},
		},
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			return pluginsdk.New(pluginapi.Identity{ID: depPluginID, Version: "1.0.0"}).RunStream(runCtx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin(dep): %v", err)
	}
	if rt.IsPluginEnabled(depPluginID) {
		t.Fatal("plugin with missing dependency must not be active")
	}
	if _, ok := reg.LookupFor("sess-1", depPluginID+"/dep_tool", rt.ToolFilter()); ok {
		t.Fatal("plugin with missing dependency must not expose dialog tools")
	}
	var depEntry PluginEntry
	var depFound bool
	for _, e := range rt.CatalogSnapshot() {
		if e.ID == depPluginID {
			depEntry, depFound = e, true
		}
	}
	if !depFound || depEntry.Status != "unavailable" || depEntry.Phase != "degraded" || depEntry.Reason == "" {
		t.Fatalf("missing-dep catalog entry mismatch: found=%v entry=%+v", depFound, depEntry)
	}
	mu.Lock()
	newDepErrs := append([]error(nil), recordedErrors[beforeDepDiagCount:]...)
	mu.Unlock()
	matchedMissingDepErr := false
	for _, recErr := range newDepErrs {
		if recErr != nil && strings.Contains(recErr.Error(), "svc.nonexistent") {
			matchedMissingDepErr = true
			break
		}
	}
	if !matchedMissingDepErr {
		t.Fatalf("missing dependency must emit new diagnostic mentioning svc.nonexistent, got %v", newDepErrs)
	}

	// 3. 恢复可启动态并运行，再验证停用（含重复停用幂等）→ 重新启用完整闭环。
	failStartup.Store(false)
	out, err := rt.Host().CallToolWithContext(ctx, qualifiedTool, pluginapi.ToolCall{Tool: toolName}, nil)
	if err != nil || out.Content != "pong" {
		t.Fatalf("expected live tool call pong, got out=%+v err=%v", out, err)
	}
	gen1 := rt.InstanceGen(pluginID)
	if gen1 == 0 {
		t.Fatal("expected active gen1 > 0")
	}
	gen1Tag := fmt.Sprintf("inst:%s:%d", pluginID, gen1)
	if got, ok := rt.MatchInstanceGenTag(pluginID, gen1Tag); !ok || got != gen1 {
		t.Fatalf("MatchInstanceGenTag expected active gen=%d, got gen=%d ok=%v", gen1, got, ok)
	}
	if _, ok := rt.MatchInstanceGenTag(pluginID, fmt.Sprintf("inst:%s:%d", pluginID, gen1+99)); ok {
		t.Fatal("MatchInstanceGenTag must reject mismatched generation")
	}
	if _, ok := rt.MatchInstanceGenTag(pluginID, "bad-tag"); ok {
		t.Fatal("MatchInstanceGenTag must reject malformed generation tag")
	}
	if _, ok := rt.MatchInstanceGenTag(pluginID, ""); ok {
		t.Fatal("MatchInstanceGenTag must reject empty generation tag")
	}
	var leaseRevoked atomic.Int32
	if !rt.RegisterInstanceCleanup(pluginID, gen1, "probe.lease", func() { leaseRevoked.Add(1) }) {
		t.Fatal("expected RegisterInstanceCleanup on gen1 to succeed")
	}
	// 同名重复登记必须去重，撤销时只执行一次。
	if !rt.RegisterInstanceCleanup(pluginID, gen1, "probe.lease", func() { leaseRevoked.Add(1) }) {
		t.Fatal("expected unique re-registration on gen1 to succeed")
	}

	if err := rt.SetPluginEnabled(ctx, pluginID, false); err != nil {
		t.Fatalf("SetPluginEnabled(false): %v", err)
	}
	if err := rt.SetPluginEnabled(ctx, pluginID, false); err != nil {
		t.Fatalf("duplicate SetPluginEnabled(false): %v", err)
	}
	if leaseRevoked.Load() != 1 {
		t.Fatalf("expected deduplicated lease cleanup to run once, got %d", leaseRevoked.Load())
	}
	if rt.IsPluginEnabled(pluginID) || hasActiveAgentTool() {
		t.Fatal("disabled plugin must not remain enabled or expose dialog tools")
	}
	if e, ok := catalogEntry(); !ok || e.Status != "disabled" {
		t.Fatalf("disabled catalog status mismatch: ok=%v entry=%+v", ok, e)
	}
	if _, ok := rt.MatchInstanceGenTag(pluginID, gen1Tag); ok {
		t.Fatal("MatchInstanceGenTag must reject stopped gen when active instanceGen is 0")
	}

	// 3b. suppressHostCatalog 错误早退与 panic 恢复：不得永久锁死计数器，也不得吞掉屏蔽窗口内压下的目录通知。
	var suppressedNotifs atomic.Int32
	rt.SetOnCatalogChangedCallback(func() { suppressedNotifs.Add(1) })
	if err := rt.withHostCatalogSuppressed(true, func() error {
		rt.handleHostCatalogChanged()
		return errors.New("simulated host error")
	}); err == nil {
		t.Fatal("expected simulated host error")
	}
	if rt.suppressedCatalogCount() != 0 || suppressedNotifs.Load() != 1 {
		t.Fatalf("error path must release suppression and flush dirty catalog event: count=%d notifs=%d",
			rt.suppressedCatalogCount(), suppressedNotifs.Load())
	}
	func() {
		defer func() { _ = recover() }()
		_ = rt.withHostCatalogSuppressed(true, func() error {
			rt.handleHostCatalogChanged()
			panic("simulated host panic")
		})
	}()
	if rt.suppressedCatalogCount() != 0 || suppressedNotifs.Load() != 2 {
		t.Fatalf("panic path must release suppression and flush dirty catalog event: count=%d notifs=%d",
			rt.suppressedCatalogCount(), suppressedNotifs.Load())
	}
	rt.SetOnCatalogChangedCallback(func() {
		e, ok := catalogEntry()
		if !ok {
			return
		}
		wantEnabled := e.Status == "enabled"
		if wantEnabled != rt.IsPluginEnabled(pluginID) || wantEnabled != hasActiveAgentTool() {
			mu.Lock()
			catalogSplits = append(catalogSplits, e.Status)
			mu.Unlock()
		}
	})

	// 重新启用后新代际可正常执行工具且目录/工具同步恢复。
	if err := rt.SetPluginEnabled(ctx, pluginID, true); err != nil {
		t.Fatalf("SetPluginEnabled(true): %v", err)
	}
	if !rt.IsPluginEnabled(pluginID) || !hasActiveAgentTool() {
		t.Fatal("re-enabled plugin must restore active state and dialog tool")
	}
	out2, err := rt.Host().CallToolWithContext(ctx, qualifiedTool, pluginapi.ToolCall{Tool: toolName}, nil)
	if err != nil || out2.Content != "pong" {
		t.Fatalf("re-enabled tool call failed: out=%+v err=%v", out2, err)
	}
	gen2 := rt.InstanceGen(pluginID)
	if gen2 <= gen1 {
		t.Fatalf("expected monotonic gen2 > gen1(%d), got %d", gen1, gen2)
	}

	// 4. 应用退出（Runtime.Close）有序撤销活跃租约，重复 Close 幂等且无错误。
	var closeOrder []string
	if !rt.RegisterInstanceCleanup(pluginID, gen2, "close.first", func() { closeOrder = append(closeOrder, "first") }) {
		t.Fatal("register close.first failed")
	}
	if !rt.RegisterInstanceCleanup(pluginID, gen2, "close.second", func() { closeOrder = append(closeOrder, "second") }) {
		t.Fatal("register close.second failed")
	}
	closeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := rt.Close(closeCtx); err != nil {
		t.Fatalf("first Runtime.Close failed: %v", err)
	}
	if err := rt.Close(closeCtx); err != nil {
		t.Fatalf("second Runtime.Close must be idempotent, got: %v", err)
	}
	if len(closeOrder) != 2 || closeOrder[0] != "second" || closeOrder[1] != "first" {
		t.Fatalf("expected reverse-order lease cleanup on Close, got %v", closeOrder)
	}
	mu.Lock()
	splits := append([]string(nil), catalogSplits...)
	disables := append([]string(nil), disabledEvents...)
	mu.Unlock()
	if len(splits) > 0 {
		t.Fatalf("observed catalog/active/tool split-brain during notifications: %v", splits)
	}
	if len(disables) < 2 {
		t.Fatalf("expected disabled callbacks for waiting_deps and disable, got %v", disables)
	}
}

func TestRuntimeCodexRegressions(t *testing.T) {
	ctx := context.Background()
	clk := newBoundaryFakeClock(time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC))
	rt := NewWithConfig(pluginhost.Config{
		DataDir:             t.TempDir(),
		Clock:               clk,
		CircuitThreshold:    2,
		CircuitOpenDuration: 10 * time.Second,
	}, nil)
	t.Cleanup(func() { _ = rt.Close(ctx) })

	agentReg := agent.NewRegistry()
	rt.BindAgent(agentReg)
	provReg := providers.NewRegistry(nil)
	rt.BindProviderRegistry(provReg)

	// 1. Codex #1: ProviderHub.RegisterPlugin 在 syncSubsystems 锁外冷启动插件（经 provider.list 触发宿主状态跃迁）绝不自锁 syncMu。
	const provPluginID = "plume.codex-provider"
	var provStarts atomic.Int32
	if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              provPluginID,
			DisplayName:     "Codex Provider",
			Version:         "1.0.0",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
			Providers:       true,
		},
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			provStarts.Add(1)
			srv := pluginsdk.New(pluginapi.Identity{ID: provPluginID, Version: "1.0.0"})
			_ = srv.OnProvider(pluginsdk.ProviderHandlers{
				List: func(_ context.Context, _ *pluginsdk.Host) ([]pluginapi.ProviderInfo, error) {
					return []pluginapi.ProviderInfo{{ID: "codex-p1", Name: "Codex P1", Kind: "openai", Models: []string{"m1"}}}, nil
				},
			})
			return srv.RunStream(runCtx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin(provider): %v", err)
	}
	if provStarts.Load() == 0 {
		t.Fatal("expected provider plugin cold-start during RegisterPlugin without syncMu deadlock")
	}
	if _, ok := rt.ProviderHub().Source(provPluginID); !ok {
		t.Fatal("expected provider plugin registered in ProviderHub")
	}
	if err := rt.SetPluginEnabled(ctx, provPluginID, false); err != nil {
		t.Fatalf("disable provider plugin: %v", err)
	}
	if _, ok := rt.ProviderHub().Source(provPluginID); ok {
		t.Fatal("disabled provider plugin must be unregistered from ProviderHub")
	}

	// 2. Codex #6 & #12: 熔断期停用后冷却到期前重新启用仍自动按冷却恢复；tools.sync 先同步 Agent 工具再发目录通知。
	const cbPluginID = "plume.codex-circuit"
	var failStart atomic.Bool
	failStart.Store(true)
	if err := rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              cbPluginID,
			DisplayName:     "Codex Circuit",
			Version:         "1.0.0",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
			Tools: []pluginapi.ToolDef{{
				Name:        "ping",
				Description: "Ping tool",
				InputSchema: []byte(`{"type":"object","properties":{}}`),
			}},
		},
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			if failStart.Load() {
				return errors.New("circuit fail")
			}
			srv := pluginsdk.New(pluginapi.Identity{ID: cbPluginID, Version: "1.0.0"})
			srv.Tool("ping", []byte(`{"type":"object","properties":{}}`), func(tctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
				if err := run.Host.SyncTools(tctx, []pluginapi.ToolDef{
					{Name: "ping", Description: "Ping", InputSchema: []byte(`{"type":"object","properties":{}}`)},
					{Name: "dyn_extra", Description: "Dynamic tool", InputSchema: []byte(`{"type":"object","properties":{}}`)},
				}); err != nil {
					return pluginapi.ToolResult{}, err
				}
				return pluginapi.ToolResult{Content: "synced"}, nil
			})
			return srv.RunStream(runCtx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin(circuit): %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := rt.Host().CallToolWithContext(ctx, cbPluginID+"/ping", pluginapi.ToolCall{Tool: "ping"}, nil); err == nil {
			t.Fatalf("attempt %d expected failure", i+1)
		}
	}
	if rt.IsPluginEnabled(cbPluginID) {
		t.Fatal("open-circuit plugin must be inactive")
	}
	if err := rt.SetPluginEnabled(ctx, cbPluginID, false); err != nil {
		t.Fatalf("disable during open circuit: %v", err)
	}
	if err := rt.SetPluginEnabled(ctx, cbPluginID, true); err != nil {
		t.Fatalf("re-enable during open circuit: %v", err)
	}
	if rt.IsPluginEnabled(cbPluginID) {
		t.Fatal("plugin re-enabled before cooldown expiry must remain open-circuit unavailable")
	}
	clk.Advance(11 * time.Second)
	if !rt.IsPluginEnabled(cbPluginID) {
		t.Fatal("re-enabled open-circuit plugin must recover automatically once cooldown expires")
	}

	// 验证 tools.sync 发布 OnCatalogChanged 时，Agent 注册表已可见新动态工具（Codex #12）。
	failStart.Store(false)
	var dynToolSeenInCatalog atomic.Bool
	var dynToolMissingOnCatalog atomic.Bool
	rt.SetOnCatalogChangedCallback(func() {
		for _, e := range rt.CatalogSnapshot() {
			if e.ID == cbPluginID && e.ToolCount == 2 {
				if _, ok := agentReg.LookupFor("sess-1", cbPluginID+"/dyn_extra", rt.ToolFilter()); ok {
					dynToolSeenInCatalog.Store(true)
				} else {
					dynToolMissingOnCatalog.Store(true)
				}
			}
		}
	})
	if res, err := rt.Host().CallToolWithContext(ctx, cbPluginID+"/ping", pluginapi.ToolCall{Tool: "ping"}, nil); err != nil || res.Content != "synced" {
		t.Fatalf("ping tools.sync call failed: res=%+v err=%v", res, err)
	}
	if !dynToolSeenInCatalog.Load() || dynToolMissingOnCatalog.Load() {
		t.Fatalf("catalog notification during tools.sync must observe synced agent tool: seen=%v missing=%v",
			dynToolSeenInCatalog.Load(), dynToolMissingOnCatalog.Load())
	}

	// 3. Codex #3 & L1: 使用 CircuitThreshold=1 的独立运行时验证热替换退位旧实例（retired gen1）发生真实 CodeProcessExited 基础设施崩溃
	// 不得拉爆存活新实例（live gen2）断路器；同时验证 H1（状态回调同步重入 SetPluginEnabled / SyncAgentTools 零自锁）与 H5a（同代乱序 tools.sync 拦截）。
	rtStrict := NewWithConfig(pluginhost.Config{
		DataDir:             t.TempDir(),
		Clock:               clk,
		CircuitThreshold:    1,
		CircuitOpenDuration: 10 * time.Second,
	}, nil)
	t.Cleanup(func() { _ = rtStrict.Close(ctx) })
	strictAgentReg := agent.NewRegistry()
	rtStrict.BindAgent(strictAgentReg)

	const retiredPluginID = "plume.codex-retired"
	const peerPluginID = "plume.codex-peer"
	var runSeq atomic.Int32
	gen1Started := make(chan struct{}, 1)
	gen1Crash := make(chan struct{})
	if err := rtStrict.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              retiredPluginID,
			DisplayName:     "Codex Retired",
			Version:         "1.0.0",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
			Tools: []pluginapi.ToolDef{{
				Name:        "echo",
				Description: "Echo",
				InputSchema: []byte(`{"type":"object","properties":{}}`),
			}},
		},
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			n := runSeq.Add(1)
			srv := pluginsdk.New(pluginapi.Identity{ID: retiredPluginID, Version: "1.0.0"})
			streamCtx, cancelStream := context.WithCancel(runCtx)
			defer cancelStream()
			srv.Tool("echo", []byte(`{"type":"object","properties":{}}`), func(_ context.Context, _ pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
				if n == 1 {
					select {
					case gen1Started <- struct{}{}:
					default:
					}
					<-gen1Crash
					// 主动掐断 gen1 传输流模拟真实进程崩溃（CodeProcessExited），验证阈值为 1 时也不得影响存活 gen2。
					cancelStream()
					return pluginapi.ToolResult{}, context.Canceled
				}
				return pluginapi.ToolResult{Content: "gen2-ok"}, nil
			})
			err := srv.RunStream(streamCtx, r, w)
			if n == 1 && runCtx.Err() == nil {
				return errors.New("simulated gen1 process crash")
			}
			return err
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin(retired): %v", err)
	}
	if err := rtStrict.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              peerPluginID,
			DisplayName:     "Codex Peer",
			Version:         "1.0.0",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		},
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			return pluginsdk.New(pluginapi.Identity{ID: peerPluginID, Version: "1.0.0"}).RunStream(runCtx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin(peer): %v", err)
	}
	gen1Done := make(chan error, 1)
	go func() {
		_, err := rtStrict.Host().CallToolWithContext(ctx, retiredPluginID+"/echo", pluginapi.ToolCall{Tool: "echo"}, nil)
		gen1Done <- err
	}()
	select {
	case <-gen1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for gen1 tool execution")
	}
	if err := rtStrict.Host().RestartPlugin(ctx, retiredPluginID); err != nil {
		t.Fatalf("RestartPlugin(retired): %v", err)
	}
	if out, err := rtStrict.Host().CallToolWithContext(ctx, retiredPluginID+"/echo", pluginapi.ToolCall{Tool: "echo"}, nil); err != nil || out.Content != "gen2-ok" {
		t.Fatalf("gen2 echo failed: out=%+v err=%v", out, err)
	}
	close(gen1Crash)
	gen1Err := <-gen1Done
	var gen1PErr *pluginapi.Error
	if !errors.As(gen1Err, &gen1PErr) || gen1PErr.Code != pluginapi.CodeProcessExited {
		t.Fatalf("expected retired gen1 to fail with CodeProcessExited infra error, got %v", gen1Err)
	}
	if out, err := rtStrict.Host().CallToolWithContext(ctx, retiredPluginID+"/echo", pluginapi.ToolCall{Tool: "echo"}, nil); err != nil || out.Content != "gen2-ok" {
		t.Fatalf("retired gen1 crash with threshold=1 must not trip live gen2 breaker: out=%+v err=%v", out, err)
	}
	if !rtStrict.IsPluginEnabled(retiredPluginID) {
		t.Fatal("live gen2 must remain enabled after retired gen1 infra crash")
	}

	// H5a: 同代乱序 tools.sync（旧 syncSeq=1 晚于新 syncSeq=2 到达）必须被拒绝。
	activeGen2 := rtStrict.InstanceGen(retiredPluginID)
	rtStrict.handleToolsSync(retiredPluginID, activeGen2, 2, []pluginapi.ToolDef{
		{Name: "echo", Description: "Echo", InputSchema: []byte(`{"type":"object"}`)},
		{Name: "newer_tool", Description: "Newer", InputSchema: []byte(`{"type":"object"}`)},
	})
	rtStrict.handleToolsSync(retiredPluginID, activeGen2, 1, []pluginapi.ToolDef{
		{Name: "echo", Description: "Echo", InputSchema: []byte(`{"type":"object"}`)},
		{Name: "older_tool", Description: "Older", InputSchema: []byte(`{"type":"object"}`)},
	})
	if _, ok := strictAgentReg.LookupFor("s1", retiredPluginID+"/newer_tool", rtStrict.ToolFilter()); !ok {
		t.Fatal("out-of-order lower syncSeq must not overwrite newer dynamic tool")
	}
	if _, leaked := strictAgentReg.LookupFor("s1", retiredPluginID+"/older_tool", rtStrict.ToolFilter()); leaked {
		t.Fatal("out-of-order lower syncSeq dynamic tool must be rejected")
	}

	// H1b: SetOnPluginStateChangedCallback 同步重入 SetPluginEnabled(其他插件) 与 SyncAgentTools 绝不死锁。
	var reentered atomic.Bool
	rtStrict.SetOnPluginStateChangedCallback(func(id string, enabled bool) {
		if id == retiredPluginID && !enabled && reentered.CompareAndSwap(false, true) {
			if err := rtStrict.SetPluginEnabled(ctx, peerPluginID, false); err != nil {
				t.Errorf("re-entrant SetPluginEnabled failed: %v", err)
			}
			rtStrict.SyncAgentTools()
		}
	})
	if err := rtStrict.SetPluginEnabled(ctx, retiredPluginID, false); err != nil {
		t.Fatalf("SetPluginEnabled(retired, false): %v", err)
	}
	if !reentered.Load() || rtStrict.IsPluginEnabled(peerPluginID) {
		t.Fatalf("expected re-entrant SetPluginEnabled to complete without deadlock: reentered=%v peerEnabled=%v",
			reentered.Load(), rtStrict.IsPluginEnabled(peerPluginID))
	}
}
