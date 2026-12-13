// service.go 聚合 Store、四平台客户端工厂、并发列表刷新、先验后存账号绑定、详情缓存与安全头像缓存。
package pullrequests

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"plume/internal/infra/redact"
	"plume/internal/infra/storage/vault"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
)

// ClientFactory 允许测试注入自定义 mock 平台客户端，生产默认使用 forge.NewClient。
type ClientFactory func(opts forge.ClientOptions) (forge.Client, error)

// ServiceOptions 配置拉取请求领域服务。
type ServiceOptions struct {
	DataDir       string
	Vault         *vault.Vault
	ClientFactory ClientFactory
	Transport     http.RoundTripper
	Clock         func() time.Time
}

// AccountDraft 描述添加或编辑代码托管账号时待验证保存的表单输入。
type AccountDraft struct {
	ID       string
	Platform forge.Platform
	BaseURL  string
	Token    string // 编辑且留空时沿用 Vault 已有令牌再校验
	Label    string
	Enabled  bool
}

// Service 提供面向 L3 UI 与 Agent 工具的线程安全拉取请求核心业务门面。
type Service struct {
	store     *Store
	readState *ReadState
	factory   ClientFactory
	transport http.RoundTripper
	clock     func() time.Time

	mu          sync.RWMutex
	refreshSeq  uint64
	snapshotGen uint64
	snapshot    Snapshot
	avatarCache *avatarCache
}

// NewService 初始化拉取请求领域服务。
func NewService(opts ServiceOptions) (*Service, error) {
	st, err := NewStore(opts.DataDir, opts.Vault)
	if err != nil {
		return nil, err
	}
	clk := opts.Clock
	if clk == nil {
		clk = time.Now
	}
	st.clock = clk
	fac := opts.ClientFactory
	if fac == nil {
		fac = forge.NewClient
	}
	return &Service{
		store:       st,
		readState:   NewReadState(opts.DataDir),
		factory:     fac,
		transport:   opts.Transport,
		clock:       clk,
		avatarCache: newAvatarCache(defaultMaxAvatarCacheEntries),
	}, nil
}

// Store 返回底层的账号与加密凭据存储句柄。
func (s *Service) Store() *Store { return s.store }

// IsUnread 报告指定拉取请求是否存在尚未查看的更新（持久化状态化未读）。
func (s *Service) IsUnread(pr forge.PRSummary) bool {
	if s == nil || s.readState == nil {
		return false
	}
	return s.readState.IsUnread(pr)
}

// MarkRead 将指定拉取请求当前版本标记为已读并持久化落盘。
func (s *Service) MarkRead(pr forge.PRSummary) error {
	if s == nil || s.readState == nil {
		return nil
	}
	return s.readState.MarkRead(pr)
}

// Snapshot 返回最近一次聚合刷新得到的只读快照副本。
func (s *Service) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := Snapshot{
		Items:         append([]forge.PRSummary(nil), s.snapshot.Items...),
		AccountErrors: make(map[string]string, len(s.snapshot.AccountErrors)),
		FetchedAt:     s.snapshot.FetchedAt,
		UpdatedKeys:   make(map[string]bool, len(s.snapshot.UpdatedKeys)),
	}
	for k, v := range s.snapshot.AccountErrors {
		cp.AccountErrors[k] = v
	}
	for k, v := range s.snapshot.UpdatedKeys {
		cp.UpdatedKeys[k] = v
	}
	return cp
}

// VerifyAndSaveAccount 强制先调用平台 API 验证凭据有效后再落盘保存（验证失败绝不写入 Store 或 Vault）。
func (s *Service) VerifyAndSaveAccount(ctx context.Context, draft AccountDraft) (forge.Account, error) {
	base, err := forge.NormalizeBaseURL(draft.Platform, draft.BaseURL)
	if err != nil {
		return forge.Account{}, err
	}
	tok := strings.TrimSpace(draft.Token)
	existingID := strings.TrimSpace(draft.ID)
	if tok == "" {
		if existingID == "" {
			return forge.Account{}, errors.New("请填写个人访问令牌（PAT）")
		}
		// 编辑已有账号但未输入新令牌：若账号启用则取旧令牌验证，停用账号要求重新填写以确认可用。
		_, oldTok, terr := s.store.TokenForEnabled(existingID)
		if terr != nil || oldTok == "" {
			return forge.Account{}, errors.New("未读取到已保存令牌，请重新填写个人访问令牌后再验证保存")
		}
		tok = oldTok
	}

	acct := forge.Account{
		ID:       existingID,
		Platform: draft.Platform,
		BaseURL:  base,
		Label:    strings.TrimSpace(draft.Label),
		Enabled:  draft.Enabled,
	}
	if existingID == "" {
		acct.Enabled = true
	}

	cl, err := s.factory(forge.ClientOptions{
		Account:   acct,
		Token:     tok,
		Transport: s.transport,
	})
	if err != nil {
		return forge.Account{}, err
	}
	ident, err := cl.Verify(ctx)
	if err != nil {
		return forge.Account{}, fmt.Errorf("凭据验证失败：%s", redact.Text(err.Error()))
	}
	acct.Username = ident.Username
	acct.DisplayName = ident.DisplayName
	acct.AvatarURL = ident.AvatarURL

	// 仅在 Verify 成功后落盘；编辑且沿用旧令牌时传空 plainToken 避免重复重加密。
	saveToken := strings.TrimSpace(draft.Token)
	return s.store.Upsert(acct, saveToken)
}

// RefreshAll 并发刷新全部已启用账号的 PR 列表（自动跳过已停用账号，单账号报错不影响其他账号；按单调序号防乱序覆盖）。
func (s *Service) RefreshAll(ctx context.Context) Snapshot {
	s.mu.Lock()
	s.refreshSeq++
	gen := s.refreshSeq
	s.mu.Unlock()

	views := s.store.List()
	type resItem struct {
		accountID string
		items     []forge.PRSummary
		errText   string
	}
	enabledViews := make([]AccountView, 0, len(views))
	for _, v := range views {
		if v.Enabled {
			enabledViews = append(enabledViews, v)
		}
	}

	results := make([]resItem, len(enabledViews))
	var wg sync.WaitGroup
	for i, view := range enabledViews {
		i, view := i, view
		wg.Add(1)
		go func() {
			defer wg.Done()
			acct, tok, err := s.store.TokenForEnabled(view.ID)
			if err != nil {
				results[i] = resItem{accountID: view.ID, errText: redact.Text(err.Error())}
				return
			}
			cl, err := s.factory(forge.ClientOptions{
				Account:   acct,
				Token:     tok,
				Transport: s.transport,
			})
			if err != nil {
				results[i] = resItem{accountID: view.ID, errText: redact.Text(err.Error())}
				return
			}
			list, err := cl.ListPRs(ctx, acct.Username)
			if err != nil {
				results[i] = resItem{accountID: view.ID, errText: redact.Text(err.Error())}
				return
			}
			results[i] = resItem{accountID: view.ID, items: list}
		}()
	}
	wg.Wait()

	var all []forge.PRSummary
	errs := map[string]string{}
	for _, r := range results {
		if r.errText != "" {
			errs[r.accountID] = r.errText
			continue
		}
		all = append(all, r.items...)
	}

	s.mu.Lock()
	if gen >= s.snapshotGen {
		updated := DiffUpdatedKeys(s.snapshot.Items, all)
		s.snapshot = Snapshot{
			Items:         all,
			AccountErrors: errs,
			FetchedAt:     s.clock(),
			UpdatedKeys:   updated,
		}
		s.snapshotGen = gen
	}
	s.mu.Unlock()
	if len(errs) == 0 && s.readState != nil && len(enabledViews) > 0 {
		activeKeys := make(map[string]bool, len(all))
		for _, item := range all {
			activeKeys[item.Key()] = true
		}
		_ = s.readState.Prune(activeKeys) // 仅在全账号刷新无报错时按当前全量快照修剪历史已读键
	}
	return s.Snapshot()
}

// LoadDetail 按指定已启用账号拉取单个 PR 的完整只读详情（正文、检查、评论与 300×4000 受限 Diff）。
func (s *Service) LoadDetail(ctx context.Context, accountID, repo string, number int, includeDiff, includeComments bool) (forge.PRDetail, error) {
	acct, tok, err := s.store.TokenForEnabled(accountID)
	if err != nil {
		return forge.PRDetail{}, err
	}
	cl, err := s.factory(forge.ClientOptions{
		Account:   acct,
		Token:     tok,
		Transport: s.transport,
	})
	if err != nil {
		return forge.PRDetail{}, err
	}
	return cl.GetDetail(ctx, repo, number, includeDiff, includeComments)
}

// SubmitReview 校验并提交评论/批准/请求修改至精确绑定的目标账号、仓库与 PR 编号。
func (s *Service) SubmitReview(ctx context.Context, sub ReviewSubmission) error {
	if err := ValidateReviewSubmission(sub); err != nil {
		return err
	}
	acct, tok, err := s.store.TokenForEnabled(sub.AccountID)
	if err != nil {
		return err
	}
	cl, err := s.factory(forge.ClientOptions{
		Account:   acct,
		Token:     tok,
		Transport: s.transport,
	})
	if err != nil {
		return err
	}
	return cl.SubmitReview(ctx, forge.ReviewRequest{
		RepoFullName: sub.RepoFullName,
		Number:       sub.Number,
		Action:       sub.Action,
		Body:         sub.Body,
	})
}

// ResolveAccountIDForTool 为 read_pull_request 工具定位目标已启用账号 ID。
func (s *Service) ResolveAccountIDForTool(explicitID, repo string, number int) (string, error) {
	if id := strings.TrimSpace(explicitID); id != "" {
		v, ok := s.store.Get(id)
		if !ok {
			return "", ErrAccountNotFound
		}
		if !v.Enabled {
			return "", ErrAccountDisabled
		}
		return id, nil
	}
	// 先在最近快照中按 repo + number 精准命中
	s.mu.RLock()
	for _, it := range s.snapshot.Items {
		if strings.EqualFold(it.RepoFullName, strings.TrimSpace(repo)) && it.Number == number {
			id := it.AccountID
			s.mu.RUnlock()
			return id, nil
		}
	}
	s.mu.RUnlock()
	// 再退回唯一已启用账号
	var enabled []AccountView
	for _, v := range s.store.List() {
		if v.Enabled {
			enabled = append(enabled, v)
		}
	}
	if len(enabled) == 1 {
		return enabled[0].ID, nil
	}
	if len(enabled) == 0 {
		return "", errors.New("当前没有已启用的代码托管账号")
	}
	return "", errors.New("存在多个已启用账号，请在调用参数中指定 account_id")
}

// FetchAvatarCached 带 256 项有界 LRU 缓存与 singleflight 并发去重安全抓取用户头像；失败记录负缓存供界面回退首字头像。
func (s *Service) FetchAvatarCached(ctx context.Context, avatarURL, instanceBaseURL string) ([]byte, bool) {
	u := strings.TrimSpace(avatarURL)
	if u == "" || s.avatarCache == nil {
		return nil, false
	}
	cacheKey := strings.TrimSpace(instanceBaseURL) + "\x00" + u
	return s.avatarCache.getOrFetch(ctx, cacheKey, func(fctx context.Context) ([]byte, error) {
		return forge.FetchAvatarBytes(fctx, u, forge.AvatarFetchOptions{
			InstanceBaseURL: instanceBaseURL,
			Transport:       s.transport,
		})
	})
}
