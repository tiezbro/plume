// chatgpt_workspace_test.go 回归验证 ChatGPT 订阅重新注册切换工作区时轮换 AgentHostID、保留元数据且失败不破坏旧凭据。
package providers

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/vault"
)

func TestChatGPTOAuthRotateHostIDForWorkspaceSwitch(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "k-ws"

	var (
		mu          sync.Mutex
		authCallNum int
		authHostIDs []string
		challenges  []string
		revoked     []url.Values
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(oidcDiscovery{
				Issuer:                srv.URL,
				AuthorizationEndpoint: srv.URL + "/api/accounts/authorize",
				TokenEndpoint:         srv.URL + "/api/accounts/oauth/token",
				RevocationEndpoint:    srv.URL + "/api/accounts/oauth/revoke",
				JWKSURI:               srv.URL + "/jwks.json",
			})
		case "/jwks.json":
			eBytes := big.NewInt(int64(priv.PublicKey.E)).Bytes()
			_ = json.NewEncoder(w).Encode(jwksDocument{Keys: []jwkKey{{
				Kty: "RSA",
				Kid: kid,
				Alg: "RS256",
				Use: "sig",
				N:   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
				E:   base64.RawURLEncoding.EncodeToString(eBytes),
			}}})
		case "/api/accounts/oauth/token":
			_ = r.ParseForm()
			verifier := r.Form.Get("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

			mu.Lock()
			wantChallenge := challenges[len(challenges)-1]
			authCallNum++
			n := authCallNum
			mu.Unlock()
			if gotChallenge != wantChallenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
			ws := "ws-alpha"
			cid := "client-alpha"
			at := "at-alpha"
			rt := "rt-alpha"
			if n >= 2 {
				ws = "ws-beta"
				cid = "client-beta"
				at = "at-beta"
				rt = "rt-beta"
			}
			idTok := signRS256JWT(t, priv, kid, map[string]any{
				"iss":          srv.URL,
				"sub":          "user-1",
				"aud":          cid,
				"email":        "dev@example.com",
				"workspace_id": ws,
				"exp":          time.Now().Add(time.Hour).Unix(),
			})
			_ = json.NewEncoder(w).Encode(oauthTokenResponse{
				AccessToken:  at,
				RefreshToken: rt,
				IDToken:      idTok,
				ExpiresIn:    3600,
				ClientID:     cid,
			})
		case "/api/accounts/oauth/revoke":
			_ = r.ParseForm()
			mu.Lock()
			revoked = append(revoked, r.Form)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	failNextBrowser := false
	dir := t.TempDir()
	mgr := NewChatGPTOAuthManager(ChatGPTOAuthConfig{
		DataDir:    dir,
		Vault:      vault.New(dir),
		IssuerURL:  srv.URL,
		HTTPClient: srv.Client(),
		OpenBrowser: func(authURL string) error {
			u, err := url.Parse(authURL)
			if err != nil {
				return err
			}
			q := u.Query()
			mu.Lock()
			authHostIDs = append(authHostIDs, q.Get("ext_agent_host_id"))
			challenges = append(challenges, q.Get("code_challenge"))
			shouldFail := failNextBrowser
			mu.Unlock()
			if shouldFail {
				return errors.New("browser cancelled")
			}
			cbURL := q.Get("redirect_uri") + "?code=auth-code&state=" + url.QueryEscape(q.Get("state"))
			go func() {
				resp, gerr := http.Get(cbURL)
				if gerr == nil {
					_ = resp.Body.Close()
				}
			}()
			return nil
		},
	})

	// 1. 首次授权落盘并写入自定义元数据。
	first, err := mgr.Authorize(context.Background())
	if err != nil {
		t.Fatalf("first Authorize failed: %v", err)
	}
	if _, err := mgr.UpdateMetadata(func(st *ChatGPTAuthState) bool {
		st.Name = "我的 ChatGPT"
		st.Models = []llm.ProviderModel{{ModelID: "gpt-5.4", Name: "GPT-5.4"}}
		return true
	}); err != nil {
		t.Fatalf("UpdateMetadata failed: %v", err)
	}

	// 2. 切换工作区授权中途失败时，旧 AgentHostID 与旧凭据必须完好无损。
	mu.Lock()
	failNextBrowser = true
	mu.Unlock()
	if _, err := mgr.AuthorizeWithOptions(context.Background(), ChatGPTAuthorizeOptions{RotateHostID: true}); err == nil {
		t.Fatal("expected RotateHostID authorization failure when browser fails")
	}
	stillFirst, connected, err := mgr.Load()
	if err != nil || !connected {
		t.Fatalf("failed workspace switch must not clear existing auth: connected=%v err=%v", connected, err)
	}
	if stillFirst.AgentHostID != first.AgentHostID || stillFirst.WorkspaceID != "ws-alpha" || stillFirst.RefreshToken != "rt-alpha" {
		t.Fatalf("existing state corrupted after failed workspace switch: %+v", stillFirst)
	}

	// 3. 重新注册切换工作区成功后，authorize URL 与落盘状态均使用新 AgentHostID，保留自定义 Name/Models 并吊销旧令牌。
	mu.Lock()
	failNextBrowser = false
	mu.Unlock()
	second, err := mgr.AuthorizeWithOptions(context.Background(), ChatGPTAuthorizeOptions{RotateHostID: true})
	if err != nil {
		t.Fatalf("RotateHostID Authorize failed: %v", err)
	}
	if second.AgentHostID == "" || second.AgentHostID == first.AgentHostID {
		t.Fatalf("expected rotated AgentHostID, first=%q second=%q", first.AgentHostID, second.AgentHostID)
	}
	if second.WorkspaceID != "ws-beta" || second.Name != "我的 ChatGPT" || len(second.Models) != 1 {
		t.Fatalf("expected switched workspace and preserved metadata, got %+v", second)
	}
	mu.Lock()
	gotHosts := append([]string(nil), authHostIDs...)
	gotRevoked := append([]url.Values(nil), revoked...)
	mu.Unlock()
	if len(gotHosts) != 3 || gotHosts[2] != second.AgentHostID || gotHosts[2] == gotHosts[0] {
		t.Fatalf("authorize URLs did not rotate ext_agent_host_id: %v", gotHosts)
	}
	if len(gotRevoked) != 1 || gotRevoked[0].Get("token") != "rt-alpha" || gotRevoked[0].Get("client_id") != "client-alpha" {
		t.Fatalf("expected old token revoked after save, got %+v", gotRevoked)
	}

	// 4. 普通二次授权（RotateHostID=false）必须保留当前 AgentHostID，不得无故轮换。
	third, err := mgr.AuthorizeWithOptions(context.Background(), ChatGPTAuthorizeOptions{RotateHostID: false})
	if err != nil {
		t.Fatalf("standard re-Authorize failed: %v", err)
	}
	if third.AgentHostID != second.AgentHostID {
		t.Fatalf("RotateHostID=false must preserve AgentHostID: want=%q got=%q", second.AgentHostID, third.AgentHostID)
	}
	mu.Lock()
	gotHostsAfter := append([]string(nil), authHostIDs...)
	mu.Unlock()
	if len(gotHostsAfter) != 4 || gotHostsAfter[3] != second.AgentHostID {
		t.Fatalf("RotateHostID=false authorize URL must reuse existing ext_agent_host_id: %v", gotHostsAfter)
	}
}
