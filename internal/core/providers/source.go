// source.go 定义托管供应商源（ProviderSource）契约与线程安全的统一注册合并中心（Registry）。
package providers

import (
	"fmt"
	"strings"
	"sync"

	"plume/internal/core/llm"
)

// ProviderSource 定义外部或内置托管供应商源（如 Magpie、plume.chatgpt、插件 provider-probe）的统一接口。
type ProviderSource interface {
	ID() string
	List() ([]llm.ProviderConfig, error)
	Save(p llm.ProviderConfig) error
	Remove(providerID string) error
	OnFailure(providerID string, failure llm.Failure) (handled bool, err error)
}

// FailureCapableSource 由真正实现套餐超限/资格失效自动暂停的托管源实现。
// chatgpt-plan 路由强制要求其源显式声明支持该回调，防止未处理暂停的源伪造订阅通道。
type FailureCapableSource interface {
	SupportsFailureCallback() bool
}

// Registry 统一维护自有供应商与全部已注册托管源的合并视图，并负责编辑、启停、删除与故障暂停的准确路由。
type Registry struct {
	store *Store

	writeMu      sync.Mutex
	mu           sync.RWMutex
	sources      map[string]ProviderSource
	sourceOrder  []string
	user         []llm.ProviderConfig
	merged       []llm.ProviderConfig
	ownerByID    map[string]string
	lastWarnings []string
}

// NewRegistry 创建供应商注册合并中心。
func NewRegistry(store *Store) *Registry {
	return &Registry{
		store:     store,
		sources:   map[string]ProviderSource{},
		ownerByID: map[string]string{},
	}
}

// Store 返回底层自有供应商加密存储。
func (r *Registry) Store() *Store {
	return r.store
}

// RegisterSource 注册（或热替换）托管供应商源并刷新合并列表。
func (r *Registry) RegisterSource(src ProviderSource) error {
	if src == nil || strings.TrimSpace(src.ID()) == "" {
		return fmt.Errorf("%w: empty source id", ErrSourceNotFound)
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	id := strings.TrimSpace(src.ID())
	r.mu.Lock()
	if _, exists := r.sources[id]; !exists {
		r.sourceOrder = append(r.sourceOrder, id)
	}
	r.sources[id] = src
	r.mu.Unlock()
	_, err := r.reloadLocked()
	return err
}

// UnregisterSource 热移除托管供应商源并立即刷新合并视图。
func (r *Registry) UnregisterSource(sourceID string) ([]llm.ProviderConfig, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	id := strings.TrimSpace(sourceID)
	r.mu.Lock()
	delete(r.sources, id)
	kept := r.sourceOrder[:0]
	for _, s := range r.sourceOrder {
		if s != id {
			kept = append(kept, s)
		}
	}
	r.sourceOrder = kept
	r.mu.Unlock()
	return r.reloadLocked()
}

// Reload 从自有 Store 与所有已注册托管源重新拉取、校验、补价并合并供应商列表。
func (r *Registry) Reload() ([]llm.ProviderConfig, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.reloadLocked()
}

func (r *Registry) reloadLocked() ([]llm.ProviderConfig, error) {
	var userList []llm.ProviderConfig
	var loadErr error
	if r.store != nil {
		userList, loadErr = r.store.Load()
	} else {
		r.mu.RLock()
		userList = cloneProviders(r.user)
		r.mu.RUnlock()
	}

	r.mu.RLock()
	order := append([]string(nil), r.sourceOrder...)
	sources := make([]ProviderSource, 0, len(order))
	for _, id := range order {
		if src := r.sources[id]; src != nil {
			sources = append(sources, src)
		}
	}
	r.mu.RUnlock()

	merged := make([]llm.ProviderConfig, 0, len(userList)+len(sources))
	seen := make(map[string]bool, len(userList)+len(sources))
	ownerByID := map[string]string{}
	var warnings []string

	for _, p := range userList {
		p.ManagedBy = ""
		if p.Route == llm.ProviderRouteChatGPTPlan {
			p.Route = ""
		}
		merged = append(merged, cloneProvider(p))
		seen[p.ID] = true
	}

	for _, src := range sources {
		items, err := src.List()
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("source %s: %v", src.ID(), err))
			continue
		}
		for _, item := range items {
			norm, nerr := normalizeManagedProvider(src, item)
			if nerr != nil {
				warnings = append(warnings, fmt.Sprintf("source %s rejected %q: %v", src.ID(), item.ID, nerr))
				continue
			}
			if seen[norm.ID] {
				warnings = append(warnings, fmt.Sprintf("source %s skipped duplicate id %q", src.ID(), norm.ID))
				continue
			}
			seen[norm.ID] = true
			ownerByID[norm.ID] = src.ID()
			merged = append(merged, norm)
		}
	}

	r.mu.Lock()
	r.user = cloneProviders(userList)
	r.merged = cloneProviders(merged)
	r.ownerByID = ownerByID
	r.lastWarnings = warnings
	r.mu.Unlock()

	return cloneProviders(merged), loadErr
}

// Providers 返回最近一次合并后的供应商只读深拷贝快照。
func (r *Registry) Providers() []llm.ProviderConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return cloneProviders(r.merged)
}

// Provider 按供应商 ID 返回单条只读深拷贝快照（保留运行期 TokenSource 回调）。
func (r *Registry) Provider(providerID string) (llm.ProviderConfig, bool) {
	id := strings.TrimSpace(providerID)
	if r == nil || id == "" {
		return llm.ProviderConfig{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return findProviderByID(r.merged, id)
}

// Warnings 返回最近一次 Reload 中被拒接或异常的托管源诊断信息。
func (r *Registry) Warnings() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.lastWarnings...)
}

// SaveProvider 保存单个供应商（新增或修改）：托管供应商精确路由写回其所属 Source，自有供应商写入 Store。
func (r *Registry) SaveProvider(p llm.ProviderConfig) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return r.saveProviderLocked(p)
}

func (r *Registry) saveProviderLocked(p llm.ProviderConfig) error {
	p.ID = strings.TrimSpace(p.ID)
	p.ManagedBy = strings.TrimSpace(p.ManagedBy)

	r.mu.RLock()
	ownerID := r.ownerByID[p.ID]
	src := r.sources[ownerID]
	existingManaged, hasManaged := findProviderByID(r.merged, p.ID)
	own := cloneProviders(r.user)
	hasMagpieSrc := r.sources[MagpieSourceID] != nil
	r.mu.RUnlock()

	if ownerID != "" {
		if src == nil {
			return fmt.Errorf("%w: %s", ErrSourceNotFound, ownerID)
		}
		toSave, err := prepareManagedSave(existingManaged, hasManaged, p)
		if err != nil {
			return err
		}
		if err := src.Save(toSave); err != nil {
			return err
		}
		_, err = r.reloadLocked()
		return err
	}
	// 禁止借 ManagedBy 旁路向托管源注入未注册条目。
	if p.ManagedBy != "" {
		return fmt.Errorf("%w: %s", ErrSourceNotFound, p.ManagedBy)
	}
	if strings.TrimSpace(p.Route) == llm.ProviderRouteChatGPTPlan {
		return ErrInvalidChatGPTPlan
	}
	if p.ID == MagpieProviderID && hasMagpieSrc {
		return fmt.Errorf("provider id %q is reserved by a managed source", p.ID)
	}

	clean, err := llm.ValidateProvider(p)
	if err != nil {
		return err
	}
	clean.ManagedBy = ""
	replaced := false
	for i := range own {
		if own[i].ID == clean.ID {
			own[i] = clean
			replaced = true
			break
		}
	}
	if !replaced {
		own = append(own, clean)
	}
	if r.store == nil {
		r.mu.Lock()
		r.user = cloneProviders(own)
		r.mu.Unlock()
		_, err = r.reloadLocked()
		return err
	}
	if err := r.store.Save(own); err != nil {
		return err
	}
	_, err = r.reloadLocked()
	return err
}

// SetEnabled 切换指定供应商的启停状态并持久化写回对应存储（自有 Store 或托管源）。
func (r *Registry) SetEnabled(providerID string, enabled bool) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	id := strings.TrimSpace(providerID)
	r.mu.RLock()
	cur, ok := findProviderByID(r.merged, id)
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("provider %q not found", id)
	}
	cur.Enabled = enabled
	return r.saveProviderLocked(cur)
}

// RemoveProvider 删除指定供应商：托管源调用其 Remove（如断开/吊销/清空插件文件），自有供应商从 Store 移除。
func (r *Registry) RemoveProvider(providerID string) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	id := strings.TrimSpace(providerID)
	r.mu.RLock()
	ownerID := r.ownerByID[id]
	src := r.sources[ownerID]
	own := cloneProviders(r.user)
	r.mu.RUnlock()

	if ownerID != "" {
		if src == nil {
			return fmt.Errorf("%w: %s", ErrSourceNotFound, ownerID)
		}
		if err := src.Remove(id); err != nil {
			return err
		}
		_, err := r.reloadLocked()
		return err
	}

	next := make([]llm.ProviderConfig, 0, len(own))
	for _, p := range own {
		if p.ID != id {
			next = append(next, p)
		}
	}
	if r.store == nil {
		r.mu.Lock()
		r.user = cloneProviders(next)
		r.mu.Unlock()
		_, err := r.reloadLocked()
		return err
	}
	if err := r.store.Save(next); err != nil {
		return err
	}
	_, err := r.reloadLocked()
	return err
}

// NotifyFailure 将运行时模型调用失败（如 provider-usage-limit）投递给所属托管源处理，若源执行了状态变更则立即刷新视图。
func (r *Registry) NotifyFailure(providerID string, failure llm.Failure) (bool, error) {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()

	id := strings.TrimSpace(providerID)
	r.mu.RLock()
	ownerID := r.ownerByID[id]
	src := r.sources[ownerID]
	r.mu.RUnlock()
	if src == nil {
		return false, nil
	}
	handled, err := src.OnFailure(id, failure)
	if err != nil {
		return handled, err
	}
	if handled {
		_, rerr := r.reloadLocked()
		return true, rerr
	}
	return false, nil
}
