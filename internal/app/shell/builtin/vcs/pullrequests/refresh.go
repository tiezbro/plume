// refresh.go 实现可见期 45s 定时刷新、回窗与联网恢复过期刷新、更新行短暂高亮与详情防乱序异步加载。
package pullrequests

import (
	"context"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	domain "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
)

// syncPageVisibleFromUI 仅在 UI 主线程同步当前拉取请求页可见态至原子位，
// 供后台 45s 定时刷新协程无竞态读取。
func (p *Plugin) syncPageVisibleFromUI() {
	visible := p.app != nil && p.app.MainWindow().ActivePluginRailPage == domain.RailPageID && !p.app.Settings.SettingsOpen
	p.pageVisible.Store(visible)
}

func (p *Plugin) isPRPageVisible() bool {
	return p.pageVisible.Load()
}

func (p *Plugin) runRefreshLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(visibleRefreshPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !p.enabled.Load() {
				continue
			}
			svc := p.Service()
			if svc == nil || !hasEnabledAccount(svc.Store().List()) {
				continue
			}
			// 仅当拉取请求页可见，或上次刷新曾失败等待网络恢复时后台轮询刷新。
			if p.isPRPageVisible() || p.lastNetworkErr.Load() {
				p.triggerRefreshAsync(false)
			}
		}
	}
}

// observePageVisibilityAndFocus 在每次渲染 PR 页时检测窗口回焦与过期刷新（45s 过期或上次断网恢复）。
func (p *Plugin) observePageVisibilityAndFocus() {
	p.syncPageVisibleFromUI()
	now := p.now()
	focused := true
	if p.app != nil && p.app.Host.IsWindowFocused != nil {
		focused = p.app.Host.IsWindowFocused()
	}

	svc := p.Service()
	if svc == nil || !hasEnabledAccount(svc.Store().List()) {
		return
	}
	snap := svc.Snapshot()

	prevFocused := p.wasFocused
	p.wasFocused = focused
	hadNetErr := p.lastNetworkErr.Load()
	firstOpen := p.lastVisibleAt.IsZero()
	p.lastVisibleAt = now
	busy := p.refreshing.Load()

	if busy {
		return
	}
	stale := snap.FetchedAt.IsZero() || now.Sub(snap.FetchedAt) >= staleRefreshThreshold
	regainedFocus := focused && !prevFocused
	if (firstOpen && snap.FetchedAt.IsZero()) || (regainedFocus && (stale || hadNetErr)) {
		p.triggerRefreshAsync(false)
	}
}

// triggerRefreshAsync 触发防重入的异步 PR 列表刷新；无头测试未绑定异步调度器时同步执行便于确定性断言。
func (p *Plugin) triggerRefreshAsync(force bool) {
	if !p.enabled.Load() {
		return
	}
	svc := p.Service()
	if svc == nil {
		return
	}
	if !p.refreshing.CompareAndSwap(false, true) {
		return
	}

	run := func() {
		snap := svc.RefreshAll(p.activeCtx())
		now := p.now()

		p.dispatchUI(func() {
			p.refreshing.Store(false)
			p.lastNetworkErr.Store(len(snap.AccountErrors) > 0)
			for k := range snap.UpdatedKeys {
				p.highlightUntil[k] = now.Add(rowHighlightDuration)
			}
			// 清理过期高亮条目
			for k, exp := range p.highlightUntil {
				if !now.Before(exp) {
					delete(p.highlightUntil, k)
				}
			}
			if force && p.selectedKey != "" {
				// 手动刷新时同步失效当前选中详情缓存以便重拉最新评论与检查
				delete(p.details, p.selectedKey)
			}
			p.requestRepaint()
		})
	}

	if p.app != nil && p.app.RT != nil && p.app.RT.HasDispatch() {
		go run()
		return
	}
	run()
}

// loadPRDetailAsync 按 PR 键拉取详情与 Diff，使用单调 gen 防止快速切换时过期结果覆写新详情。
func (p *Plugin) loadPRDetailAsync(pr forge.PRSummary, force bool) {
	svc := p.Service()
	if svc == nil || !p.enabled.Load() {
		return
	}
	key := pr.Key()

	if !force {
		if existing, ok := p.details[key]; ok && (existing.loading || existing.detail != nil) {
			return
		}
	}
	p.detailGen++
	gen := p.detailGen
	p.details[key] = &detailCacheEntry{loading: true, gen: gen}

	run := func() {
		det, err := svc.LoadDetail(p.activeCtx(), pr.AccountID, pr.RepoFullName, pr.Number, true, true)
		p.dispatchUI(func() {
			cur := p.details[key]
			if cur == nil || cur.gen != gen {
				return
			}
			cur.loading = false
			if err != nil {
				cur.errText = err.Error()
			} else {
				cp := det
				cur.detail = &cp
				cur.errText = ""
				// 默认展开前 5 个变更文件并预建 DiffState，超过 5 个的按需点击展开
				for i, f := range cp.Diff.Files {
					fk := diffFileKey(key, f.Path)
					if i < 5 {
						p.diffOpenFiles[fk] = true
					}
					if _, exists := p.diffStates[fk]; !exists && !f.Binary && f.Patch != "" {
						p.diffStates[fk] = buildPREditorDiffState(f)
					}
				}
			}
			p.requestRepaint()
		})
	}

	if p.app != nil && p.app.RT != nil && p.app.RT.HasDispatch() {
		go run()
		return
	}
	run()
}

func buildPREditorDiffState(f forge.DiffFile) *editor.DiffState {
	oldText, newText := forge.PatchToOldNewTexts(f.Patch)
	if oldText == "" && newText == "" {
		return nil
	}
	oldBuf := editor.NewBuffer(oldText)
	newBuf := editor.NewBuffer(newText)
	if lang := editor.LanguageFor(filepath.Base(f.Path)); lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	ds := &editor.DiffState{
		Old:          oldBuf,
		New:          newBuf,
		Inline:       editor.DiffInlineWordAlt,
		Indicators:   editor.DiffBars,
		ContextLines: 3,
	}
	ds.FitContent = ui.Untrack(func() bool {
		added, deleted := ds.Stats()
		return added+deleted <= 800
	})
	return ds
}

func diffFileKey(prKey, filePath string) string {
	return prKey + "::" + filePath
}

func hasEnabledAccount(views []domain.AccountView) bool {
	for _, v := range views {
		if v.Enabled {
			return true
		}
	}
	return false
}

type prListSnap struct {
	hasAccts     bool
	enabledAccts []domain.AccountView
	acctErrs     map[string]string
	firstErr     string
	visible      domain.GroupedPRs
	totalVisible int
}

func groupItemsOf(g domain.GroupedPRs, group forge.PRGroup) []forge.PRSummary {
	switch group {
	case forge.GroupWaitingReview:
		return g.WaitingReview
	case forge.GroupAuthored:
		return g.Authored
	default:
		return g.Reviewed
	}
}

func filterGroupedByTab(g domain.GroupedPRs, tab string) domain.GroupedPRs {
	switch tab {
	case "reviewing":
		return domain.GroupedPRs{WaitingReview: g.WaitingReview}
	case "authored":
		return domain.GroupedPRs{Authored: g.Authored}
	default:
		return g
	}
}

func firstVisiblePR(g domain.GroupedPRs) (forge.PRSummary, bool) {
	if len(g.WaitingReview) > 0 {
		return g.WaitingReview[0], true
	}
	if len(g.Authored) > 0 {
		return g.Authored[0], true
	}
	if len(g.Reviewed) > 0 {
		return g.Reviewed[0], true
	}
	return forge.PRSummary{}, false
}

func (p *Plugin) sampleListSnap(query string) *prListSnap {
	svc := p.Service()
	if svc == nil {
		return &prListSnap{}
	}
	accounts := svc.Store().List()
	if len(accounts) == 0 {
		return &prListSnap{}
	}
	var enabled []domain.AccountView
	for _, a := range accounts {
		if a.Enabled {
			enabled = append(enabled, a)
		}
	}
	snap := svc.Snapshot()
	firstErr := ""
	for _, msg := range snap.AccountErrors {
		firstErr = msg
		break
	}
	grouped := domain.FilterAndGroup(snap.Items, domain.FilterOptions{AccountID: p.filterAccount, Query: query})
	vis := filterGroupedByTab(grouped, p.listFilter)
	return &prListSnap{
		hasAccts: true, enabledAccts: enabled, acctErrs: snap.AccountErrors,
		firstErr: firstErr, visible: vis, totalVisible: vis.Total(),
	}
}
