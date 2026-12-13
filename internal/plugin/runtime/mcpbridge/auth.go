// auth.go 提供 MCP 回环桥接的来源地址校验、路由路径解析、Bearer 令牌提取、加密随机串生成及按 (pluginID, instanceGen) 轮换的会话路由管理。
package mcpbridge

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type sessionRoute struct {
	sessionID   string
	routeID     string
	bearerToken string
	pluginID    string
	instanceGen uint64
	active      *activeTurn
}

func (s *Server) getOrCreateRouteLocked(sessionID, pluginID string, instanceGen uint64) (*sessionRoute, error) {
	if existing := s.bySession[sessionID]; existing != nil {
		if existing.pluginID == pluginID && instanceGen > 0 && existing.instanceGen > instanceGen {
			// 因为同插件运行实例代际严格单调递增，所以拒绝旧代际覆写新代际路由、轮换令牌或取消活跃回合。
			return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "mcpbridge: stale plugin instance generation")
		}
		if existing.pluginID != pluginID || existing.instanceGen != instanceGen {
			// 切换外部引擎插件或插件热重载换代时立即轮换 Bearer 令牌，令旧进程持有的令牌立刻 401 失效。
			token, err := randomHex(bearerTokenBytes)
			if err != nil {
				return nil, fmt.Errorf("mcpbridge: rotate bearer token: %w", err)
			}
			existing.pluginID = pluginID
			existing.instanceGen = instanceGen
			existing.bearerToken = token
		}
		return existing, nil
	}
	var routeID string
	for {
		id, err := randomHex(routeIDRandomBytes)
		if err != nil {
			return nil, fmt.Errorf("mcpbridge: generate route id: %w", err)
		}
		if _, exists := s.byRouteID[id]; !exists {
			routeID = id
			break
		}
	}
	token, err := randomHex(bearerTokenBytes)
	if err != nil {
		return nil, fmt.Errorf("mcpbridge: generate bearer token: %w", err)
	}
	route := &sessionRoute{
		sessionID:   sessionID,
		routeID:     routeID,
		bearerToken: token,
		pluginID:    pluginID,
		instanceGen: instanceGen,
	}
	s.bySession[sessionID] = route
	s.byRouteID[routeID] = route
	return route, nil
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	ap, err := netip.ParseAddrPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		return false
	}
	return ap.Addr().Unmap().IsLoopback()
}

func parseMCPRouteID(urlPath string) (string, bool) {
	if !strings.HasPrefix(urlPath, mcpPathPrefix) {
		return "", false
	}
	routeID := urlPath[len(mcpPathPrefix):]
	if routeID == "" || strings.ContainsRune(routeID, '/') {
		return "", false
	}
	return routeID, true
}

func extractBearerToken(authHeader string) (string, bool) {
	scheme, rest, found := strings.Cut(strings.TrimSpace(authHeader), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(rest)
	return token, token != ""
}

func randomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
