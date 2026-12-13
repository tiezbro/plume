// chatgpt_oauth.go 实现 plume.chatgpt OAuth 2.0 + DCR + PKCE S256 授权、状态世代互斥、单飞刷新与先落盘后吊销换号流程。
package providers

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/vault"
)

const (
	defaultChatGPTIssuer      = "https://auth.openai.com"
	chatGPTDynamicClientID    = "dynamic_agent_client"
	chatGPTAgentNameHint      = "Plume"
	chatGPTScopes             = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
	chatGPTAuthFileName       = "chatgpt_auth.json"
	chatGPTRefreshLeadSeconds = 90
	chatGPTDefaultTTLSeconds  = 3600
)

// ChatGPTOAuthConfig 配置 plume.chatgpt OAuth 通道的端点、客户端与浏览器回调钩子。
type ChatGPTOAuthConfig struct {
	DataDir     string
	Vault       *vault.Vault
	IssuerURL   string
	HTTPClient  *http.Client
	OpenBrowser func(authURL string) error
	Now         func() time.Time
}

// ChatGPTAuthState 表示解密后的内存态 ChatGPT 订阅账号与配置状态。
type ChatGPTAuthState struct {
	AgentHostID  string              `json:"agentHostId"`
	ClientID     string              `json:"clientId"`
	AccessToken  string              `json:"-"`
	RefreshToken string              `json:"-"`
	ExpiresAt    int64               `json:"expiresAt"`
	TTLSeconds   int64               `json:"ttlSeconds,omitempty"`
	AccountSub   string              `json:"accountSub,omitempty"`
	AccountEmail string              `json:"accountEmail,omitempty"`
	WorkspaceID  string              `json:"workspaceId,omitempty"`
	RevokeURL    string              `json:"revokeUrl,omitempty"`
	TokenURL     string              `json:"tokenUrl,omitempty"`
	Name         string              `json:"name,omitempty"`
	Enabled      bool                `json:"enabled"`
	Models       []llm.ProviderModel `json:"models,omitempty"`
}

// AuthFilePath 返回加密凭据文件路径（位于 dataDir/chatgpt_auth.json）。
func (m *ChatGPTOAuthManager) AuthFilePath() string {
	return filepath.Join(m.cfg.DataDir, chatGPTAuthFileName)
}

// ChatGPTAuthorizeOptions 控制单次 ChatGPT 订阅 OAuth 授权行为。
type ChatGPTAuthorizeOptions struct {
	// RotateHostID 为真时生成全新 AgentHostID 重新注册客户端，用于切换 ChatGPT 工作区。
	RotateHostID bool
}

// Authorize 执行完整的 DCR + PKCE S256 + 环回回调授权流程（默认复用既有 AgentHostID）。
// 若已有已登录账号（换号场景），在 stateMu 内读取最新盘面并先验证加密落盘新凭据与新 client_id，成功后才用旧 client_id 吊销最新旧 refresh_token。
func (m *ChatGPTOAuthManager) Authorize(ctx context.Context) (ChatGPTAuthState, error) {
	return m.AuthorizeWithOptions(ctx, ChatGPTAuthorizeOptions{})
}

// AuthorizeWithOptions 按指定选项执行 DCR + PKCE S256 + 环回回调授权流程；
// 当 RotateHostID 为真时使用全新 AgentHostID 发起授权并在落盘成功后替换旧凭据，授权失败或取消时绝不破坏本地旧凭据。
func (m *ChatGPTOAuthManager) AuthorizeWithOptions(ctx context.Context, opts ChatGPTAuthorizeOptions) (ChatGPTAuthState, error) {
	if m.cfg.OpenBrowser == nil {
		return ChatGPTAuthState{}, errors.New("oauth open browser callback is required")
	}

	m.stateMu.Lock()
	initPrev, _, loadErr := m.loadLocked()
	m.stateMu.Unlock()
	if loadErr != nil {
		return ChatGPTAuthState{}, loadErr
	}
	hostID := initPrev.AgentHostID
	if opts.RotateHostID || hostID == "" {
		hostID = newAgentHostUUID()
	}

	disc, err := m.discover(ctx)
	if err != nil {
		return ChatGPTAuthState{}, err
	}
	verifier := randomBase64URL(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	state := randomBase64URL(24)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return ChatGPTAuthState{}, err
	}
	defer func() { _ = ln.Close() }()
	redirectURI := fmt.Sprintf("http://%s/auth/callback", ln.Addr().String())

	type cbResult struct {
		code string
		err  error
	}
	cbCh := make(chan cbResult, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		// 严格先以恒定时间校验 state，防止无 state 的第三方请求借 ?error= 打断授权。
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
			return
		}
		if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
			http.Error(w, "Authorization failed: "+errParam, http.StatusBadRequest)
			select {
			case cbCh <- cbResult{err: fmt.Errorf("oauth authorization error: %s (%s)", errParam, q.Get("error_description"))}:
			default:
			}
			return
		}
		code := strings.TrimSpace(q.Get("code"))
		if code == "" {
			http.Error(w, "Missing authorization code", http.StatusBadRequest)
			return
		}
		w.Header().Set("content-type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<!doctype html><html><body><h3>Plume authorization completed. You may close this tab.</h3></body></html>")
		select {
		case cbCh <- cbResult{code: code}:
		default:
		}
	})
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    1 << 16,
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutCtx); err != nil {
			_ = srv.Close()
		}
	}()

	authURL := buildAuthorizeURL(disc.AuthorizationEndpoint, hostID, challenge, redirectURI, state)
	if err := m.cfg.OpenBrowser(authURL); err != nil {
		return ChatGPTAuthState{}, err
	}

	var code string
	select {
	case <-ctx.Done():
		return ChatGPTAuthState{}, ctx.Err()
	case res := <-cbCh:
		if res.err != nil {
			return ChatGPTAuthState{}, res.err
		}
		code = res.code
	}

	tokResp, err := m.exchangeCode(ctx, disc.TokenEndpoint, code, verifier, redirectURI)
	if err != nil {
		return ChatGPTAuthState{}, err
	}
	issuedClientID := strings.TrimSpace(tokResp.ClientID)
	if issuedClientID == "" {
		issuedClientID = chatGPTDynamicClientID
	}
	audiences := []string{issuedClientID, chatGPTDynamicClientID}
	claims, err := verifyIDToken(ctx, m.cfg.HTTPClient, tokResp.IDToken, disc.Issuer, audiences, disc.JWKSURI, m.cfg.Now())
	if err != nil {
		return ChatGPTAuthState{}, err
	}

	ttl := normalizeTTLSeconds(tokResp.ExpiresIn)
	expiresAt := m.cfg.Now().Unix() + ttl

	// 在 stateMu 临界区内重读最新盘面合并元数据并落盘，确保不丢失期间编辑的名称/模型，并获取最新旧 refresh_token。
	m.stateMu.Lock()
	latestPrev, latestPrevConnected, lerr := m.loadLocked()
	if lerr != nil {
		m.stateMu.Unlock()
		return ChatGPTAuthState{}, lerr
	}
	if !opts.RotateHostID && latestPrev.AgentHostID != "" {
		hostID = latestPrev.AgentHostID
	}
	next := ChatGPTAuthState{
		AgentHostID:  hostID,
		ClientID:     issuedClientID,
		AccessToken:  tokResp.AccessToken,
		RefreshToken: tokResp.RefreshToken,
		ExpiresAt:    expiresAt,
		TTLSeconds:   ttl,
		AccountSub:   claims.Subject,
		AccountEmail: claims.Email,
		WorkspaceID:  claims.WorkspaceID,
		RevokeURL:    disc.RevocationEndpoint,
		TokenURL:     disc.TokenEndpoint,
		Name:         latestPrev.Name,
		Enabled:      true,
		Models:       latestPrev.Models,
	}
	saveErr := m.saveStateLocked(next)
	if saveErr == nil {
		m.authGen++
	}
	m.stateMu.Unlock()
	if saveErr != nil {
		return ChatGPTAuthState{}, saveErr
	}

	// 仅在新账号校验且加密落盘成功后，才用旧 client_id 吊销最新生效的旧 refresh_token。
	if latestPrevConnected && latestPrev.RefreshToken != "" && latestPrev.RefreshToken != next.RefreshToken {
		revokeEndpoint := latestPrev.RevokeURL
		if revokeEndpoint == "" {
			revokeEndpoint = disc.RevocationEndpoint
		}
		oldClientID := latestPrev.ClientID
		if oldClientID == "" {
			oldClientID = chatGPTDynamicClientID
		}
		_ = m.revokeToken(ctx, revokeEndpoint, oldClientID, latestPrev.RefreshToken) // 尽力吊销旧令牌，不影响已落盘的新账号
	}
	return next, nil
}

// RevokeAndClear 原子清空本地加密凭据（保留 agentHostId）并递增世代号防止进行中的刷新幽灵复活，随后尽力吊销服务端令牌。
func (m *ChatGPTOAuthManager) RevokeAndClear(ctx context.Context) error {
	m.stateMu.Lock()
	st, connected, _ := m.loadLocked()
	hostID := st.AgentHostID
	if hostID == "" {
		hostID = m.readAgentHostIDOnly()
	}
	m.authGen++
	var clearErr error
	if hostID != "" {
		clearErr = m.saveStateLocked(ChatGPTAuthState{AgentHostID: hostID, Enabled: false})
	} else {
		clearErr = os.Remove(m.AuthFilePath())
		if errors.Is(clearErr, os.ErrNotExist) {
			clearErr = nil
		}
	}
	m.stateMu.Unlock()

	if connected && st.RefreshToken != "" {
		revokeURL := st.RevokeURL
		if revokeURL == "" {
			if disc, derr := m.discover(ctx); derr == nil {
				revokeURL = disc.RevocationEndpoint
			}
		}
		_ = m.revokeToken(ctx, revokeURL, st.ClientID, st.RefreshToken) // 尽力吊销，避免离线无法解绑
	}
	return clearErr
}
