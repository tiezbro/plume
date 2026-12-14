// forge_transport.go 实现基于宿主 CapNetFetch 的标准库 http.RoundTripper，支持禁用重定向、大 Diff 分块回读与限流退避。
package pullrequests

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

type fetchLimitCtxKey struct{}

type netFetchPayload struct {
	Method           string            `json:"method,omitempty"`
	URL              string            `json:"url"`
	Headers          map[string]string `json:"headers,omitempty"`
	Body             string            `json:"body,omitempty"`
	TimeoutMs        int               `json:"timeoutMs,omitempty"`
	FollowRedirects  *bool             `json:"followRedirects,omitempty"`
	MaxResponseBytes int64             `json:"maxResponseBytes,omitempty"`
	ChunkBytes       int               `json:"chunkBytes,omitempty"`
	BodyToken        string            `json:"bodyToken,omitempty"`
	Offset           int               `json:"offset,omitempty"`
}

type netFetchReply struct {
	Status     int               `json:"status"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body"`
	BodyBase64 string            `json:"bodyBase64,omitempty"`
	BodyToken  string            `json:"bodyToken,omitempty"`
	HasMore    bool              `json:"hasMore,omitempty"`
	NextOffset int               `json:"nextOffset,omitempty"`
}

// netFetchRoundTripper 将标准 net/http 请求代理至宿主 CapNetFetch 能力，避免外置沙箱二进制直连外网 Socket。
type netFetchRoundTripper struct {
	host *pluginsdk.Host
}

func newNetFetchRoundTripper(host *pluginsdk.Host) http.RoundTripper {
	return &netFetchRoundTripper{host: host}
}

func (rt *netFetchRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt == nil || rt.host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "net.fetch host transport is not initialized")
	}
	if req == nil || req.URL == nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "missing http request url")
	}
	var bodyStr string
	if req.Body != nil {
		rawBody, err := readAllLimited(req.Body, maxFetchReqBodyBytes)
		_ = req.Body.Close() // 请求体已读取完毕，忽略关闭错误。
		if err != nil {
			return nil, err
		}
		bodyStr = string(rawBody)
	}
	hdrs := make(map[string]string, len(req.Header))
	for k, vals := range req.Header {
		if len(vals) > 0 {
			hdrs[k] = strings.Join(vals, ", ")
		}
	}
	timeoutMs := netFetchMaxTimeoutMs
	if dl, ok := req.Context().Deadline(); ok {
		rem := int(time.Until(dl).Milliseconds())
		if rem <= 0 {
			return nil, context.DeadlineExceeded
		}
		if rem < timeoutMs {
			timeoutMs = rem
		}
	}
	noFollow := false
	maxRespBytes := MaxJSONBytes
	if v, ok := req.Context().Value(fetchLimitCtxKey{}).(int64); ok && v > 0 {
		maxRespBytes = v
	}
	fetchReq := netFetchPayload{
		Method:           req.Method,
		URL:              req.URL.String(),
		Headers:          hdrs,
		Body:             bodyStr,
		TimeoutMs:        timeoutMs,
		FollowRedirects:  &noFollow,
		MaxResponseBytes: maxRespBytes,
		ChunkBytes:       netFetchFirstChunk,
	}
	rawPayload, err := json.Marshal(fetchReq)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode net.fetch request")
	}
	capRes, err := rt.host.Capability(req.Context(), pluginapi.CapNetFetch, "fetch", "", "", rawPayload)
	if err != nil {
		return nil, err
	}
	var out netFetchReply
	if err := json.Unmarshal(capRes.Data, &out); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeProtocolError, "failed to decode net.fetch response")
	}
	bodyBytes, err := decodeNetFetchChunk(out)
	if err != nil {
		return nil, err
	}
	if out.HasMore && strings.TrimSpace(out.BodyToken) != "" {
		bodyBytes, err = rt.readRemainingChunks(req.Context(), req.URL.String(), bodyBytes, out, maxRespBytes)
		if err != nil {
			return nil, err
		}
	}
	respHdr := make(http.Header, len(out.Headers))
	for k, v := range out.Headers {
		respHdr.Set(k, v)
	}
	status := out.Status
	if status <= 0 {
		status = http.StatusBadGateway
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     respHdr,
		Body:       io.NopCloser(bytes.NewReader(bodyBytes)),
		Request:    req,
	}, nil
}

func decodeNetFetchChunk(out netFetchReply) ([]byte, error) {
	if out.BodyBase64 != "" {
		raw, err := base64.StdEncoding.DecodeString(out.BodyBase64)
		if err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeProtocolError, "failed to decode net.fetch chunk base64")
		}
		return raw, nil
	}
	return []byte(out.Body), nil
}

func (rt *netFetchRoundTripper) readRemainingChunks(
	ctx context.Context,
	rawURL string,
	initial []byte,
	cur netFetchReply,
	maxBytes int64,
) ([]byte, error) {
	buf := bytes.NewBuffer(initial)
	token := strings.TrimSpace(cur.BodyToken)
	offset := cur.NextOffset
	for cur.HasMore {
		if int64(buf.Len()) > maxBytes {
			return nil, fmt.Errorf("%w (%d bytes)", ErrResponseTooLarge, maxBytes)
		}
		rawReq, err := json.Marshal(netFetchPayload{
			URL:        rawURL,
			BodyToken:  token,
			Offset:     offset,
			ChunkBytes: netFetchNextChunk,
		})
		if err != nil {
			return nil, err
		}
		capRes, err := rt.callChunkWithBackoff(ctx, rawReq)
		if err != nil {
			return nil, err
		}
		var next netFetchReply
		if err := json.Unmarshal(capRes.Data, &next); err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeProtocolError, "failed to decode net.fetch chunk response")
		}
		part, err := decodeNetFetchChunk(next)
		if err != nil {
			return nil, err
		}
		if len(part) == 0 && next.HasMore {
			return nil, pluginapi.NewError(pluginapi.CodeProtocolError, "net.fetch chunk made no progress")
		}
		buf.Write(part)
		offset = next.NextOffset
		cur = next
	}
	return buf.Bytes(), nil
}

func (rt *netFetchRoundTripper) callChunkWithBackoff(ctx context.Context, rawReq json.RawMessage) (pluginapi.CapabilityResult, error) {
	for attempt := 0; attempt < 6; attempt++ {
		res, err := rt.host.Capability(ctx, pluginapi.CapNetFetch, "read_chunk", "", "", rawReq)
		if err == nil {
			return res, nil
		}
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeQuotaExceeded || !perr.Retryable || perr.RetryAfterMs <= 0 {
			return pluginapi.CapabilityResult{}, err
		}
		wait := min(time.Duration(perr.RetryAfterMs)*time.Millisecond, 2*time.Second)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return pluginapi.CapabilityResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	return rt.host.Capability(ctx, pluginapi.CapNetFetch, "read_chunk", "", "", rawReq)
}
