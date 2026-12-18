// engine_lock.go 实现已有会话的外部执行引擎路由锁定判定、菜单候选过滤与底部锁定提示条渲染。
package modelmenu

import (
	"cmp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// sessionEngineLock 描述指定会话在当前状态下的跨引擎切换约束。
type sessionEngineLock struct {
	Locked       bool   // 仅在会话已有消息且当前绑定模型可用且受锁定时为 true
	IsPlugin     bool   // true 表示锁定在单个外部插件引擎内；false 表示锁定在宿主原生模型集合内
	PluginID     string // 锁定的外部引擎 PluginID（空时回落 ManagedBy）
	AgentID      string // 锁定的外部引擎 AgentID
	ProviderID   string // 锁定的外部引擎 ProviderID（无 AgentID 时作兜底区分）
	ProviderName string // 用于 UI 提示的外部引擎名称
}

func externalEngineIdentity(m state.ComposerModel) (pluginID, agentID, providerID string) {
	return cmp.Or(strings.TrimSpace(m.PluginID), strings.TrimSpace(m.ManagedBy)),
		strings.TrimSpace(m.AgentID),
		strings.TrimSpace(m.ProviderID)
}

func (l sessionEngineLock) matchesExternalEngine(m state.ComposerModel) bool {
	if !m.EngineMeta().IsExternalEngine() {
		return false
	}
	pluginID, agentID, providerID := externalEngineIdentity(m)
	if l.PluginID != "" || l.AgentID != "" {
		if l.PluginID != "" && pluginID != l.PluginID {
			return false
		}
		if l.AgentID != "" && agentID != l.AgentID {
			return false
		}
		// 同插件暴露多个独立引擎且未填写 AgentID 时，用 ProviderID 兜底区分。
		if l.AgentID == "" && l.ProviderID != "" && providerID != "" && providerID != l.ProviderID {
			return false
		}
		return true
	}
	return l.ProviderID != "" && providerID == l.ProviderID
}

// Allows 判断目标模型是否允许在当前会话的锁定约束下使用。
func (l sessionEngineLock) Allows(m state.ComposerModel) bool {
	if !l.Locked {
		return true
	}
	if l.IsPlugin {
		return l.matchesExternalEngine(m)
	}
	return !m.EngineMeta().SupportsSessionLock()
}

// sessionHasStarted 判断目标会话（或空白页草稿）是否已产生消息，未发过消息的新会话不施加引擎锁定。
func (a *view) sessionHasStarted(sessionID string) bool {
	if sessionID == "" {
		v := a.app.Draft
		return v != nil && len(v.Messages) > 0
	}
	if s, ok := a.app.FindSession(sessionID); ok && s.MessageCount > 0 {
		return true
	}
	if v := a.app.Views[sessionID]; v != nil && len(v.Messages) > 0 {
		return true
	}
	return false
}

// sessionEngineLockFor 解析目标会话当前的引擎锁定策略：
// - 未产生消息的新会话不锁定，原生模型与外部引擎可自由选择；
// - 若原绑定模型已不在候选列表（如插件已卸载），自动解锁允许用户显式改选；
// - 已有消息且要求 SessionLock 的外部引擎会话仅允许在同一外部引擎内切换模型；
// - 未声明 SessionLock 的外部引擎会话不锁定；
// - 已有消息的原生模型会话仅允许留在原生模型或无锁引擎，禁止中途切入要求 SessionLock 的外部引擎。
func (a *view) sessionEngineLockFor(sessionID string) sessionEngineLock {
	if !a.sessionHasStarted(sessionID) {
		return sessionEngineLock{}
	}
	if explicitID := a.app.ExplicitSessionModelIDFor(sessionID); explicitID != "" && a.app.ModelIndexByID(explicitID) < 0 {
		// 原绑定模型已下线或对应插件已卸载，不按回退默认模型施加锁定，允许用户显式改选。
		return sessionEngineLock{}
	}
	models := a.app.Models
	curIdx := a.app.ModelIndexForSession(sessionID)
	if curIdx < 0 || curIdx >= len(models) {
		return sessionEngineLock{}
	}
	cur := models[curIdx]
	if cur.EngineMeta().IsExternalEngine() {
		if !cur.EngineMeta().SupportsSessionLock() {
			return sessionEngineLock{}
		}
		pluginID, agentID, providerID := externalEngineIdentity(cur)
		return sessionEngineLock{
			Locked:       true,
			IsPlugin:     true,
			PluginID:     pluginID,
			AgentID:      agentID,
			ProviderID:   providerID,
			ProviderName: cmp.Or(strings.TrimSpace(cur.Provider), agentID, providerID),
		}
	}
	return sessionEngineLock{Locked: true}
}

// modelMenuScope 保存经会话引擎锁定过滤后的菜单候选分组、厂商轨与收藏列表。
type modelMenuScope struct {
	groups       []state.ModelGroup
	houses       []kit.ModelBrand
	byHouse      map[kit.ModelBrand][]state.ModelGroup
	allFavs      []int
	allowedCount int
	hiddenCount  int
}

func (a *view) scopeModelMenuForLock(cache *state.ModelMenuCache, lock sessionEngineLock, starred []string) modelMenuScope {
	models := a.app.Models
	if !lock.Locked {
		return modelMenuScope{
			groups:       cache.Groups,
			houses:       cache.Houses,
			byHouse:      cache.ByHouse,
			allFavs:      favouriteIndicesFromMap(cache.IndexMap, starred),
			allowedCount: len(models),
		}
	}

	var (
		groups       = make([]state.ModelGroup, 0, len(cache.Groups))
		seenHouse    = make(map[kit.ModelBrand]bool, len(cache.Houses))
		houses       = make([]kit.ModelBrand, 0, len(cache.Houses))
		hasOther     bool
		allowedCount int
		hiddenCount  int
	)
	for _, g := range cache.Groups {
		var matched []int
		for _, idx := range g.Models {
			m := models[idx]
			if !lock.Allows(m) {
				hiddenCount++
				continue
			}
			matched = append(matched, idx)
			allowedCount++
			brand := cache.Search[idx].Brand
			if !seenHouse[brand] {
				seenHouse[brand] = true
				if brand == kit.BrandOther {
					hasOther = true
				} else {
					houses = append(houses, brand)
				}
			}
		}
		if len(matched) > 0 {
			groups = append(groups, state.ModelGroup{
				Provider:     g.Provider,
				NormProvider: g.NormProvider,
				Models:       matched,
			})
		}
	}
	if hasOther {
		houses = append(houses, kit.BrandOther)
	}

	byHouse := make(map[kit.ModelBrand][]state.ModelGroup, len(houses))
	for _, h := range houses {
		var filtered []state.ModelGroup
		for _, g := range groups {
			var matched []int
			for _, idx := range g.Models {
				if cache.Search[idx].Brand == h {
					matched = append(matched, idx)
				}
			}
			if len(matched) > 0 {
				filtered = append(filtered, state.ModelGroup{
					Provider:     g.Provider,
					NormProvider: g.NormProvider,
					Models:       matched,
				})
			}
		}
		byHouse[h] = filtered
	}

	rawFavs := favouriteIndicesFromMap(cache.IndexMap, starred)
	var allFavs []int
	for _, idx := range rawFavs {
		if lock.Allows(models[idx]) {
			allFavs = append(allFavs, idx)
		}
	}

	return modelMenuScope{
		groups:       groups,
		houses:       houses,
		byHouse:      byHouse,
		allFavs:      allFavs,
		allowedCount: allowedCount,
		hiddenCount:  hiddenCount,
	}
}

func modelMenuLockNotice(m locales.Messages, lock sessionEngineLock, hiddenCount int) string {
	if !lock.Locked {
		return ""
	}
	if lock.IsPlugin {
		return m.ModelMenuLockedToEngine(lock.ProviderName)
	}
	if hiddenCount > 0 {
		return m.ModelMenuNativeLockedEnginesHidden()
	}
	return ""
}

func buildModelMenuLockFooter(pal ui.Reader[theme.Palette], notice string) {
	inkFaintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Key("model-menu-lock-footer").Style(
		s.Width(s.Fill), s.Padding(8, 12), s.Gap(6), s.Align(s.Center),
	).Children(func() {
		ui.Icon(icons.Lock).Style(s.Width(12), s.Height(12), s.TextColor(inkFaintCol), s.NoShrink(true))
		ui.Text(notice).Style(s.FontSize(12), s.TextColor(inkFaintCol), s.Grow(1), s.MinWidth(0))
	})
}
