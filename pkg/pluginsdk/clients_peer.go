// clients_peer.go 定义同伴会话互通能力（sessions.peer）的类型化客户端 PeerSessionsClient。
package pluginsdk

import (
	"context"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// PeerSessionsClient 封装遵循统一谱系可见性规则的同伴会话互通能力（sessions.peer）。
type PeerSessionsClient struct {
	host      *Host
	callID    string
	sessionID string
}

func (c *PeerSessionsClient) call(ctx context.Context, action string, req, dst any) error {
	if c == nil || c.host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	return c.host.callCapabilityJSON(ctx, pluginapi.CapSessionPeer, action, c.callID, c.sessionID, req, dst)
}

// List 分页列举当前会话可见的同伴会话及自身谱系上下文（sessions.peer/list）。
func (c *PeerSessionsClient) List(ctx context.Context, req pluginapi.PeerListRequest) (pluginapi.PeerListResponse, error) {
	var out pluginapi.PeerListResponse
	return out, c.call(ctx, "list", req, &out)
}

// Read 无打扰分页只读目标可见同伴会话的消息记录（sessions.peer/read）。
func (c *PeerSessionsClient) Read(ctx context.Context, req pluginapi.PeerReadRequest) (pluginapi.PeerReadResponse, error) {
	if strings.TrimSpace(req.To) == "" {
		return pluginapi.PeerReadResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.peer read requires non-empty to")
	}
	var out pluginapi.PeerReadResponse
	return out, c.call(ctx, "read", req, &out)
}

// Send 向目标可见同伴会话投递单向来信并立即返回投递回执（sessions.peer/send）。
func (c *PeerSessionsClient) Send(ctx context.Context, req pluginapi.PeerSendRequest) (pluginapi.PeerSendResponse, error) {
	if strings.TrimSpace(req.To) == "" || strings.TrimSpace(req.Message) == "" {
		return pluginapi.PeerSendResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.peer send requires non-empty to and message")
	}
	var out pluginapi.PeerSendResponse
	return out, c.call(ctx, "send", req, &out)
}

// Receipts 查询指定会话或来信 ID 集合的跨会话投递回执快照（sessions.peer/receipts）。
func (c *PeerSessionsClient) Receipts(ctx context.Context, req pluginapi.PeerReceiptsRequest) (pluginapi.PeerReceiptsResponse, error) {
	var out pluginapi.PeerReceiptsResponse
	return out, c.call(ctx, "receipts", req, &out)
}
