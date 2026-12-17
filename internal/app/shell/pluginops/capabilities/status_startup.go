// status_startup.go 提供会话状态观察订阅（StartSessionStatusObserver / CollectSessionStatusSnaps）、
// 回合结果归一化（NormalizeHookOutcome）、应用数据目录解析（ResolveAppDataDir）以及启动期历史插件偏好与种子数据导入辅助。
package capabilities

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	pluginruntime "plume/internal/plugin/runtime"
)

// StartSessionStatusObserver 须在 UI 主线程调用：基于 state.App.Signals 变化（零轮询、零锁）
// 追踪全部活跃/待审批/已完成/运行中会话状态摘要并推送 "session.status" 观察事件。
// 返回 syncReady（目录变更后向新就绪 observe="all" 插件定向补发初态）与幂等 stop 函数。
func StartSessionStatusObserver(a *state.App, pluginRT *pluginruntime.Runtime) (syncReady func(), stop func()) {
	if a == nil || pluginRT == nil {
		return func() {}, func() {}
	}
	emitter := pluginruntime.NewSessionStatusEmitter(pluginRT, CollectSessionStatusSnaps(a))
	var disposed atomic.Bool
	firstSync := true
	ui.Watch(func() [4]uint64 {
		if disposed.Load() {
			return [4]uint64{}
		}
		return [4]uint64{
			a.Signals.Watch(kit.DomainSidebar),
			a.Signals.Watch(kit.DomainOverlays),
			a.Signals.Watch(kit.DomainChat),
			a.Signals.Watch(kit.DomainLayout),
		}
	}, func(_, _ [4]uint64) {
		// 因为 ui.Watch 挂载时会同步跑一次 apply，初态已播种给 emitter，所以跳过首帧避免重复广播。
		if disposed.Load() || firstSync {
			firstSync = false
			return
		}
		emitter.SyncDiff(CollectSessionStatusSnaps(a), func(sid string) (int64, int64) {
			return turnhost.SessionViewTimestamps(a.Views[sid], false)
		})
	})
	syncReady = func() {
		if !disposed.Load() {
			emitter.SyncReady(func() map[string]pluginruntime.SessionStatusSnapshot {
				return CollectSessionStatusSnaps(a)
			})
		}
	}
	return syncReady, func() { disposed.Store(true) }
}

// CollectSessionStatusSnaps 须在 UI 主线程调用：汇总当前活动/可见窗格/分屏、待审批、已完成与运行中会话的状态快照。
func CollectSessionStatusSnaps(a *state.App) map[string]pluginruntime.SessionStatusSnapshot {
	out := map[string]pluginruntime.SessionStatusSnapshot{}
	if a == nil {
		return out
	}
	visibleIDs := slices.Concat(
		[]string{a.CurrentID},
		a.Composer.Panes.VisibleSessionIDs(),
		a.VisibleStageSessionIDs(),
	)
	for _, sid := range visibleIDs {
		if sid != "" {
			st := out[sid]
			st.Active = true
			out[sid] = st
		}
	}
	for _, pa := range a.AgentRuntime.Approvals {
		if pa != nil && pa.Req.SessionID != "" {
			st := out[pa.Req.SessionID]
			st.WaitingCount++
			out[pa.Req.SessionID] = st
		}
	}
	for sid, act := range a.SessionList.Activity {
		if sid != "" && act == state.ActivityDone {
			st := out[sid]
			st.Done = true
			out[sid] = st
		}
	}
	for sid, v := range a.Views {
		if sid != "" && v != nil {
			st, exists := out[sid]
			if v.Cancel != nil || exists {
				st.Running = v.Cancel != nil
				st.StartedAtMs, st.FinishedAtMs = turnhost.SessionViewTimestamps(v, st.Running)
				out[sid] = st
			}
		}
	}
	return out
}

// NormalizeHookOutcome 将内部回合结束原因归一化为公共插件协议定义的 HookOutcome 枚举值。
func NormalizeHookOutcome(raw string) pluginapi.HookOutcome {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(pluginapi.OutcomeCancelled), "canceled":
		return pluginapi.OutcomeCancelled
	case string(pluginapi.OutcomeFailed), "error", "max_turns", "stalled":
		return pluginapi.OutcomeFailed
	default:
		return pluginapi.OutcomeCompleted
	}
}

// ResolveAppDataDir 解析应用运行数据目录（优先取 App.DataDir，缺省回退 App.RT.Data.DataDir）。
func ResolveAppDataDir(a *state.App) string {
	if a == nil {
		return ""
	}
	if a.RT != nil && a.RT.Data != nil {
		return cmp.Or(strings.TrimSpace(a.DataDir), strings.TrimSpace(a.RT.Data.DataDir))
	}
	return strings.TrimSpace(a.DataDir)
}

// ImportStartupPluginSettings 须在启动期调用：将待迁移的历史插件偏好批量导入各插件独立 KV（store.json 的 "settings" 键），
// 已有 KV 始终优先不被覆盖；仅当全部待导入项均确认写入成功后，才消费内存源缓存并落盘保存偏好。
// 若部分插件写入失败，保留完整源缓存以供下次启动重试，绝不提前抹除历史配置。
func ImportStartupPluginSettings(a *state.App, pluginRT *pluginruntime.Runtime) (int, error) {
	if a == nil || pluginRT == nil {
		return 0, nil
	}
	pending := a.Prefs.LegacyPluginSettings()
	if len(pending) == 0 {
		return 0, nil
	}
	imported, err := pluginRT.ImportLegacyPluginSettings(pending)
	if err != nil {
		// 因为部分写入失败后下次启动须继续重试，所以此处绝不消费源缓存，也不触发剥离写盘。
		return imported, err
	}
	a.Prefs.ConsumeLegacyPluginSettings()
	a.SavePreferences()
	return imported, nil
}

// StartupSeeds 只包含首次激活需要的文件内容。插件设置在注册之前统一导入 KV。
type StartupSeeds struct {
	Bindings []byte
	Marks    []byte
	Gallery  []byte
}

// LoadStartupSeeds 在启动时读取三个可选源文件，保留读取错误供启动入口报告。
func LoadStartupSeeds(dataDir, sideChatID string) (StartupSeeds, error) {
	if dataDir == "" {
		return StartupSeeds{}, nil
	}
	if !isSafeSinglePathSegment(sideChatID) {
		return StartupSeeds{}, errors.New("invalid side chat plugin ID")
	}
	read := func(name string) ([]byte, error) {
		raw, err := os.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return raw, err
	}
	dir := filepath.Join(dataDir, "plugins", sideChatID)
	bindings, bErr := read(filepath.Join(dir, "bindings.json"))
	marks, mErr := read(filepath.Join(dir, "marks.json"))
	gallery, gErr := read(filepath.Join(dataDir, "image-gallery", "index.json"))
	return StartupSeeds{Bindings: bindings, Marks: marks, Gallery: gallery}, errors.Join(bErr, mErr, gErr)
}

func isSafeSinglePathSegment(seg string) bool {
	return seg != "" && seg != "." && seg != ".." && !strings.ContainsAny(seg, `/\`) && filepath.Base(seg) == seg
}
