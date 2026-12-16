// store.go 实现基于 vault 加密落盘的 SSH 主机库与 KnownHosts 存储，支持损坏/失钥改名 .bad-<ts> 挪旁重开空库与主机凭据脱敏。
package sshhost

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"plume/internal/infra/storage/atomicfile"
	"plume/internal/infra/storage/vault"
)

const hostsVaultFilename = "ssh-hosts.vault"

type hostDBPayload struct {
	Version    int                  `json:"version"`
	Hosts      []Host               `json:"hosts"`
	KnownHosts map[string]KnownHost `json:"knownHosts"`
}

// Store 线程安全地管理加密 SSH 主机库与 TOFU KnownHosts 指纹。
type Store struct {
	mu            sync.RWMutex
	dir           string
	filePath      string
	vault         *vault.Vault
	pluginVault   *vault.PluginVault
	hosts         []Host
	knownHosts    map[string]KnownHost
	recoveredFrom string
	nowFn         func() time.Time
}

// OpenStore 打开指定数据目录下的加密 SSH 主机库，兼容 <DataDir>/ssh-hosts.vault 与 vault.PluginSecrets("plume.ssh")。
// 若已有文件因密钥失效或密文损坏无法解密，将原文件改名为 .bad-<ts> 挪旁并重开空库。
func OpenStore(dataDir string) (*Store, error) {
	return openStoreWithClock(dataDir, time.Now)
}

func openStoreWithClock(dataDir string, nowFn func() time.Time) (*Store, error) {
	if nowFn == nil {
		nowFn = time.Now
	}
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return nil, errors.New("sshhost: dataDir required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("sshhost: mkdir %s: %w", dir, err)
	}
	v := vault.New(dir)
	s := &Store{
		dir:         dir,
		filePath:    filepath.Join(dir, hostsVaultFilename),
		vault:       v,
		pluginVault: v.PluginSecrets(PluginID),
		knownHosts:  map[string]KnownHost{},
		nowFn:       nowFn,
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// RecoveredFrom 若启动加载时因密钥失效/密文损坏触发了旧库挪旁，返回挪旁后的 .bad-<ts> 文件路径。
func (s *Store) RecoveredFrom() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.recoveredFrom
}

// RecoveredNotice 返回不含本机绝对路径的脱敏损坏库恢复标识（仅文件 basename；未触发恢复时为空）。
func (s *Store) RecoveredNotice() string {
	rf := strings.TrimSpace(s.RecoveredFrom())
	if rf == "" {
		return ""
	}
	return filepath.Base(rf)
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("sshhost: read hosts vault: %w", err)
	}
	sealed := strings.TrimSpace(string(raw))
	if sealed == "" {
		return s.quarantineCorruptLocked()
	}
	plain, ok, uerr := s.pluginVault.Unseal(sealed)
	if uerr != nil {
		// 因为 vault.ErrKeyUnreadable 可能是临时权限或锁占故障，不能贸然挪旁旧库，仅在密钥长度非法时隔离恢复。
		if errors.Is(uerr, vault.ErrKeyInvalid) {
			return s.quarantineCorruptLocked()
		}
		return fmt.Errorf("sshhost: unseal hosts vault: %w", uerr)
	}
	if !ok {
		return s.quarantineCorruptLocked()
	}
	var payload hostDBPayload
	if jerr := json.Unmarshal([]byte(plain), &payload); jerr != nil {
		return s.quarantineCorruptLocked()
	}
	s.hosts = payload.Hosts
	if payload.KnownHosts != nil {
		s.knownHosts = payload.KnownHosts
	} else {
		s.knownHosts = map[string]KnownHost{}
	}
	return nil
}

func (s *Store) quarantineCorruptLocked() error {
	ts := s.nowFn().Unix()
	badPath := fmt.Sprintf("%s.bad-%d", s.filePath, ts)
	// 因为同秒多次触发可能覆盖已有损坏备份，所以冲突时追加随机后缀。
	if _, err := os.Stat(badPath); err == nil {
		badPath = fmt.Sprintf("%s.bad-%d-%s", s.filePath, ts, randomShortHex())
	}
	if err := atomicfile.RenameWithRetry(s.filePath, badPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("sshhost: quarantine corrupt vault: %w", err)
	}
	s.hosts = nil
	s.knownHosts = map[string]KnownHost{}
	s.recoveredFrom = badPath
	return nil
}

func (s *Store) persistLocked() error {
	payload := hostDBPayload{
		Version:    1,
		Hosts:      s.hosts,
		KnownHosts: s.knownHosts,
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	sealed, err := s.pluginVault.Seal(string(rawJSON))
	if err != nil {
		return fmt.Errorf("sshhost: seal hosts vault: %w", err)
	}
	return atomicfile.WritePrivate(s.filePath, []byte(sealed+"\n"))
}

// ListPublic 返回按「收藏优先 → 最近连接时间降序 → 名称升序」排序的脱敏主机列表（严禁含密码）。
func (s *Store) ListPublic(groupFilter, query string) []PublicHost {
	s.mu.RLock()
	defer s.mu.RUnlock()

	grp := strings.TrimSpace(groupFilter)
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]PublicHost, 0, len(s.hosts))
	for _, h := range s.hosts {
		if grp != "" && !strings.EqualFold(strings.TrimSpace(h.Group), grp) {
			continue
		}
		if q != "" && !matchHostQuery(h, q) {
			continue
		}
		out = append(out, s.toPublicLocked(h))
	}
	sortPublicHosts(out)
	return out
}

// Groups 返回去重排序后的全部主机分组名称。
func (s *Store) Groups() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := map[string]bool{}
	var out []string
	for _, h := range s.hosts {
		g := strings.TrimSpace(h.Group)
		if g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	slices.Sort(out)
	return out
}

// GetPublic 按 ID 查询单台主机的脱敏视图。
func (s *Store) GetPublic(id string) (PublicHost, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.hosts {
		if h.ID == id {
			return s.toPublicLocked(h), true
		}
	}
	return PublicHost{}, false
}

// getSecretHost 仅供同包 SSH 建连使用，绝不导出至包外。
func (s *Store) getSecretHost(id string) (Host, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.hosts {
		if h.ID == id {
			cp := h
			cp.Tags = slices.Clone(h.Tags)
			return cp, true
		}
	}
	return Host{}, false
}

func (s *Store) findSecretHostByNameOrID(nameOrID string) (Host, bool) {
	key := strings.TrimSpace(nameOrID)
	if key == "" {
		return Host{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, h := range s.hosts {
		if h.ID == key || strings.EqualFold(strings.TrimSpace(h.Name), key) {
			cp := h
			cp.Tags = slices.Clone(h.Tags)
			return cp, true
		}
	}
	return Host{}, false
}

// Upsert 新建或更新主机；编辑已有主机时 Password/Passphrase 为空保留旧值，仅显式 AuthType="password" 强制要求密码非空。
func (s *Store) Upsert(in HostInput) (PublicHost, error) {
	name := strings.TrimSpace(in.Name)
	addr := strings.TrimSpace(in.Address)
	user := strings.TrimSpace(in.User)
	port := in.Port
	if port == 0 {
		port = DefaultSSHPort
	}
	if name == "" || addr == "" || user == "" || port < 1 || port > 65535 {
		return PublicHost{}, ErrInvalidHost
	}
	authType := NormalizeAuthType(in.AuthType)
	keyPath := strings.TrimSpace(in.KeyPath)
	proxyJump := strings.TrimSpace(in.ProxyJump)

	s.mu.Lock()
	defer s.mu.Unlock()
	nowMs := s.nowFn().UnixMilli()
	tags := normalizeTags(in.Tags)

	if id := strings.TrimSpace(in.ID); id != "" {
		for i := range s.hosts {
			if s.hosts[i].ID == id {
				prev := s.hosts[i]
				pwd := prev.Password
				if in.Password != "" {
					pwd = in.Password
				}
				pass := prev.Passphrase
				if in.Passphrase != "" {
					pass = in.Passphrase
				}
				if strings.TrimSpace(in.AuthType) == "" && prev.AuthType != "" {
					authType = NormalizeAuthType(prev.AuthType)
				}
				if authType == AuthTypePassword && pwd == "" {
					return PublicHost{}, fmt.Errorf("%w: password required", ErrInvalidHost)
				}
				s.hosts[i] = Host{
					ID:              prev.ID,
					Name:            name,
					Group:           strings.TrimSpace(in.Group),
					Address:         addr,
					Port:            port,
					User:            user,
					AuthType:        authType,
					Password:        pwd,
					KeyPath:         keyPath,
					Passphrase:      pass,
					ProxyJump:       proxyJump,
					Tags:            tags,
					Favorite:        in.Favorite || prev.Favorite,
					Notes:           strings.TrimSpace(in.Notes),
					LastConnectedAt: prev.LastConnectedAt,
					CreatedAt:       prev.CreatedAt,
					UpdatedAt:       nowMs,
				}
				if err := s.persistLocked(); err != nil {
					s.hosts[i] = prev
					return PublicHost{}, err
				}
				return s.toPublicLocked(s.hosts[i]), nil
			}
		}
	}

	if authType == AuthTypePassword && in.Password == "" {
		return PublicHost{}, fmt.Errorf("%w: password required", ErrInvalidHost)
	}
	if strings.TrimSpace(in.AuthType) == "" && in.Password == "" && keyPath == "" && proxyJump == "" {
		// 保持旧契约兼容：纯新建且未指明认证方式、未填私钥也未填密码时仍允许以 auto（agent/默认私钥）入库。
		authType = AuthTypeAuto
	}
	h := Host{
		ID:         "host-" + randomShortHex(),
		Name:       name,
		Group:      strings.TrimSpace(in.Group),
		Address:    addr,
		Port:       port,
		User:       user,
		AuthType:   authType,
		Password:   in.Password,
		KeyPath:    keyPath,
		Passphrase: in.Passphrase,
		ProxyJump:  proxyJump,
		Tags:       tags,
		Favorite:   in.Favorite,
		Notes:      strings.TrimSpace(in.Notes),
		CreatedAt:  nowMs,
		UpdatedAt:  nowMs,
	}
	s.hosts = append(s.hosts, h)
	if err := s.persistLocked(); err != nil {
		s.hosts = s.hosts[:len(s.hosts)-1]
		return PublicHost{}, err
	}
	return s.toPublicLocked(h), nil
}

// Delete 从主机库中删除指定主机。
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, h := range s.hosts {
		if h.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ErrHostNotFound
	}
	prev := slices.Clone(s.hosts)
	s.hosts = append(s.hosts[:idx], s.hosts[idx+1:]...)
	if err := s.persistLocked(); err != nil {
		s.hosts = prev
		return err
	}
	return nil
}

// ToggleFavorite 切换指定主机的收藏状态并加密落盘。
func (s *Store) ToggleFavorite(id string) (PublicHost, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.hosts {
		if s.hosts[i].ID == id {
			s.hosts[i].Favorite = !s.hosts[i].Favorite
			s.hosts[i].UpdatedAt = s.nowFn().UnixMilli()
			if err := s.persistLocked(); err != nil {
				s.hosts[i].Favorite = !s.hosts[i].Favorite
				return PublicHost{}, err
			}
			return s.toPublicLocked(s.hosts[i]), nil
		}
	}
	return PublicHost{}, ErrHostNotFound
}

// TouchConnected 记录主机的最近连接时间戳。
func (s *Store) TouchConnected(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.hosts {
		if s.hosts[i].ID == id {
			prev := s.hosts[i].LastConnectedAt
			s.hosts[i].LastConnectedAt = s.nowFn().UnixMilli()
			if err := s.persistLocked(); err != nil {
				s.hosts[i].LastConnectedAt = prev
				return err
			}
			return nil
		}
	}
	return ErrHostNotFound
}

// KnownHost 查询指定 host:port 的已信任指纹（域名大小写不敏感）。
func (s *Store) KnownHost(addr string) (KnownHost, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	raw := strings.TrimSpace(addr)
	if kh, ok := s.knownHosts[strings.ToLower(raw)]; ok {
		return kh, true
	}
	if kh, ok := s.knownHosts[raw]; ok {
		return kh, true
	}
	return KnownHost{}, false
}

// TrustHostKey 将经用户核对确认的主机密钥指纹写入加密 KnownHosts（显式覆盖旧记录，用于合法重装/换钥恢复）。
func (s *Store) TrustHostKey(addr, keyType, fingerprint string) error {
	key := strings.ToLower(strings.TrimSpace(addr))
	fp := strings.TrimSpace(fingerprint)
	if key == "" || fp == "" {
		return errors.New("sshhost: addr and fingerprint required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.knownHosts[key]
	s.knownHosts[key] = KnownHost{
		Addr:        key,
		KeyType:     strings.TrimSpace(keyType),
		Fingerprint: fp,
		AddedAt:     s.nowFn().UnixMilli(),
	}
	if err := s.persistLocked(); err != nil {
		if had {
			s.knownHosts[key] = prev
		} else {
			delete(s.knownHosts, key)
		}
		return err
	}
	return nil
}

// TrustHostKeyIfAbsent 仅在目标地址尚无 KnownHost 记录（或已有指纹完全一致）时写入信任指纹；
// 若已存在且指纹不同则返回 *HostKeyMismatchError 拒绝覆写，防止 TOFU 确认链路竞态覆盖。
func (s *Store) TrustHostKeyIfAbsent(addr, keyType, fingerprint string) error {
	key := strings.ToLower(strings.TrimSpace(addr))
	fp := strings.TrimSpace(fingerprint)
	if key == "" || fp == "" {
		return errors.New("sshhost: addr and fingerprint required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.knownHosts[key]; ok {
		if existing.Fingerprint != fp {
			return &HostKeyMismatchError{
				Addr:       key,
				KeyType:    strings.TrimSpace(keyType),
				ExpectedFP: existing.Fingerprint,
				ActualFP:   fp,
			}
		}
		return nil
	}
	s.knownHosts[key] = KnownHost{
		Addr:        key,
		KeyType:     strings.TrimSpace(keyType),
		Fingerprint: fp,
		AddedAt:     s.nowFn().UnixMilli(),
	}
	if err := s.persistLocked(); err != nil {
		delete(s.knownHosts, key)
		return err
	}
	return nil
}

// HasDuplicateEndpoint 检查是否存在相同 user@address:port 主机。
func (s *Store) HasDuplicateEndpoint(user, address string, port int) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	want := duplicateKey(user, address, port)
	for _, h := range s.hosts {
		if duplicateKey(h.User, h.Address, h.Port) == want {
			return true
		}
	}
	return false
}

// RedactHostSecrets 将文本中出现的已保存 SSH 主机明文密码替换为 [REDACTED]。
// 密码仅在包内读取并按长度降序单遍替换，绝不向外部暴露密码本身。
func (s *Store) RedactHostSecrets(text string) string {
	if s == nil || text == "" {
		return text
	}
	s.mu.RLock()
	seen := make(map[string]struct{}, len(s.hosts))
	var secrets []string
	for _, h := range s.hosts {
		for _, sec := range []string{h.Password, h.Passphrase} {
			if len(sec) < 3 {
				continue
			}
			if _, dup := seen[sec]; dup {
				continue
			}
			seen[sec] = struct{}{}
			secrets = append(secrets, sec)
		}
	}
	s.mu.RUnlock()
	if len(secrets) == 0 {
		return text
	}
	slices.SortFunc(secrets, func(a, b string) int {
		if len(a) != len(b) {
			if len(a) > len(b) {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	// 因为短密码可能命中已生成的占位符或长密码子串，所以按长度降序构造单遍 Replacer 避免二次破坏。
	pairs := make([]string, 0, len(secrets)*2)
	for _, sec := range secrets {
		pairs = append(pairs, sec, "[REDACTED]")
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

func (s *Store) toPublicLocked(h Host) PublicHost {
	fp := ""
	ep := h.Endpoint()
	if kh, ok := s.knownHosts[ep]; ok {
		fp = kh.Fingerprint
	}
	return PublicHost{
		ID:              h.ID,
		Name:            h.Name,
		Group:           h.Group,
		Address:         h.Address,
		Port:            h.Port,
		User:            h.User,
		AuthType:        NormalizeAuthType(h.AuthType),
		KeyPath:         h.KeyPath,
		HasPassphrase:   h.Passphrase != "",
		ProxyJump:       h.ProxyJump,
		HasPassword:     h.Password != "",
		Tags:            slices.Clone(h.Tags),
		Favorite:        h.Favorite,
		Notes:           h.Notes,
		LastConnectedAt: h.LastConnectedAt,
		Fingerprint:     fp,
	}
}

func duplicateKey(user, addr string, port int) string {
	return fmt.Sprintf("%s@%s", strings.ToLower(strings.TrimSpace(user)), strings.ToLower(JoinEndpoint(addr, port)))
}

func matchHostQuery(h Host, q string) bool {
	if strings.Contains(strings.ToLower(h.Name), q) ||
		strings.Contains(strings.ToLower(h.Address), q) ||
		strings.Contains(strings.ToLower(h.User), q) ||
		strings.Contains(strings.ToLower(h.Group), q) ||
		strings.Contains(strings.ToLower(h.Notes), q) {
		return true
	}
	for _, tag := range h.Tags {
		if strings.Contains(strings.ToLower(tag), q) {
			return true
		}
	}
	return false
}

func sortPublicHosts(list []PublicHost) {
	slices.SortStableFunc(list, func(a, b PublicHost) int {
		if a.Favorite != b.Favorite {
			if a.Favorite {
				return -1
			}
			return 1
		}
		if a.LastConnectedAt != b.LastConnectedAt {
			if a.LastConnectedAt > b.LastConnectedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

func normalizeTags(tags []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range tags {
		for _, part := range strings.Split(raw, ",") {
			t := strings.TrimSpace(part)
			if t != "" && !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

func randomShortHex() string {
	var b [6]byte
	// 因为 crypto/rand.Read 在 Go 1.24+ 永不失败，此处忽略仅作形式接收。
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
