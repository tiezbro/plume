// market_autoupdate.go 实现 30 分钟空闲自动更新调度器（忙时按分钟级回退重试）与「全部更新」批量升级逻辑，
// 严格绑定 context.Context 与单一 time.Timer，退出可干净回收无协程泄漏。
package market

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"plume/internal/core/agent/runtime/mcp/store"
)

const (
	// DefaultAutoUpdateInterval 为正常空闲轮询周期（30 分钟）。
	DefaultAutoUpdateInterval = 30 * time.Minute
	// DefaultAutoUpdateRetryInterval 为定时触发时应用繁忙的分钟级重试间隔（1 分钟）。
	DefaultAutoUpdateRetryInterval = time.Minute
)

// UpdateAllSummary 汇总一次批量检查/更新的结果（包含连接器更新后的 MCP 服务器定义）。
type UpdateAllSummary struct {
	Updated    []InstalledItem
	MCPServers []store.ServerConfig
	Failed     map[string]error
}

// AutoUpdaterConfig 配置空闲自动更新调度器与忙时重试间隔。
type AutoUpdaterConfig struct {
	Client        *Client
	Store         *Store
	Interval      time.Duration
	RetryInterval time.Duration
	IsIdle        func() bool
	Enabled       bool
	OnUpdated     func(UpdateAllSummary)
}

// AutoUpdater 管理插件市场条目的后台空闲自动更新。
type AutoUpdater struct {
	cfg     AutoUpdaterConfig
	enabled atomic.Bool
	started atomic.Bool
	running atomic.Bool
	mu      sync.Mutex
}

// NewAutoUpdater 构造市场空闲自动更新调度器。
func NewAutoUpdater(cfg AutoUpdaterConfig) *AutoUpdater {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultAutoUpdateInterval
	}
	if cfg.RetryInterval <= 0 {
		cfg.RetryInterval = min(DefaultAutoUpdateRetryInterval, cfg.Interval)
	}
	u := &AutoUpdater{cfg: cfg}
	u.enabled.Store(cfg.Enabled)
	return u
}

// Enabled 报告当前自动更新开关是否开启。
func (u *AutoUpdater) Enabled() bool {
	if u == nil {
		return false
	}
	return u.enabled.Load()
}

// SetEnabled 切换自动更新开关。
func (u *AutoUpdater) SetEnabled(on bool) {
	if u == nil {
		return
	}
	u.enabled.Store(on)
}

// Start 启动绑定到 ctx 的定时空闲检查协程（单次防重入）；忙时按 RetryInterval 回退重查，空闲执行后恢复正常周期。
func (u *AutoUpdater) Start(ctx context.Context) {
	if u == nil || u.cfg.Client == nil || u.cfg.Store == nil {
		return
	}
	if !u.started.CompareAndSwap(false, true) {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		defer u.started.Store(false)
		timer := time.NewTimer(u.cfg.Interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				nextDelay := u.cfg.Interval
				if u.enabled.Load() {
					if u.cfg.IsIdle != nil && !u.cfg.IsIdle() {
						nextDelay = u.cfg.RetryInterval
					} else {
						sum := u.RunOnce(ctx, false)
						if len(sum.Updated) > 0 && u.cfg.OnUpdated != nil {
							u.cfg.OnUpdated(sum)
						}
					}
				}
				if ctx.Err() != nil {
					return
				}
				timer.Reset(nextDelay)
			}
		}
	}()
}

// RunOnce 立即扫描所有已安装条目并升级存在新版且具备合法构建包的目标，返回汇总结果。
func (u *AutoUpdater) RunOnce(ctx context.Context, forceCatalog bool) UpdateAllSummary {
	sum := UpdateAllSummary{Failed: map[string]error{}}
	if u == nil || u.cfg.Client == nil || u.cfg.Store == nil {
		return sum
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !u.running.CompareAndSwap(false, true) {
		return sum
	}
	defer u.running.Store(false)

	u.mu.Lock()
	defer u.mu.Unlock()

	snap, err := u.cfg.Client.FetchCatalog(ctx, forceCatalog)
	if err != nil && len(snap.Entries) == 0 {
		return sum
	}
	snap.Installed = u.cfg.Store.ListInstalled()
	for _, entry := range snap.Entries {
		if ctx.Err() != nil {
			break
		}
		if !snap.IsOutdated(entry) || !entry.CanDirectInstall() || entry.BuildURL == "" {
			continue
		}
		res, ierr := u.cfg.Store.Install(ctx, u.cfg.Client, entry)
		if ierr != nil {
			sum.Failed[entry.ID] = ierr
			continue
		}
		sum.Updated = append(sum.Updated, res.Item)
		if len(res.MCPServers) > 0 {
			sum.MCPServers = append(sum.MCPServers, res.MCPServers...)
		}
	}
	return sum
}
