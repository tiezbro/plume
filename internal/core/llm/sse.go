// sse.go 提供真正字节级空闲断流超时的统一 SSE 事件读取器与共享流式 HTTP 客户端配置。
package llm

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"plume/internal/infra/locales"
	"plume/internal/infra/netguard"
)

const (
	// DefaultMaxTokens 是模型请求未显式指定输出上限时的默认 max_tokens。
	DefaultMaxTokens  = 16384
	maxSSEEventBytes  = 16 << 20 // 单个 SSE 事件累计载荷上限 16 MiB
	maxWireImageBytes = 20 << 20 // 发送给模型的本地图片单文件上限 20 MiB
)

// DefaultStreamHTTPClient 设置连接、TLS 与首字节响应头超时（不设总 Client.Timeout，避免打断正常长流式回复），
// 并默认拦截跨源重定向防止 x-api-key、Authorization 与 307/308 正文泄露至第三方源。
var DefaultStreamHTTPClient = &http.Client{
	CheckRedirect: RejectCrossOriginRedirect,
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	},
}

// RejectCrossOriginRedirect 拦截跨协议、跨主机或跨端口的 HTTP 重定向，防止凭据请求头与 307/308 正文泄露至第三方源。
func RejectCrossOriginRedirect(req *http.Request, via []*http.Request) error {
	return netguard.RejectCrossOriginRedirect(req, via)
}

// WrapProviderHTTPClient 为未显式设置 CheckRedirect 的客户端挂载同源重定向守卫；
// base 为 nil 时复用共享传输配置，避免新建连接池。
func WrapProviderHTTPClient(base *http.Client, timeout time.Duration) *http.Client {
	if base == nil {
		if timeout <= 0 {
			return DefaultStreamHTTPClient
		}
		cloned := *DefaultStreamHTTPClient
		cloned.Timeout = timeout
		return &cloned
	}
	if base.CheckRedirect != nil && (timeout <= 0 || base.Timeout == timeout) {
		return base
	}
	cloned := *base
	if cloned.CheckRedirect == nil {
		cloned.CheckRedirect = RejectCrossOriginRedirect
	}
	if timeout > 0 && cloned.Timeout == 0 {
		cloned.Timeout = timeout
	}
	return &cloned
}

// errStreamIdleTimeout 为内部哨兵，用于标识底层字节流在 idleTimeout 内无任何新字节到达。
var errStreamIdleTimeout = errors.New("stream idle timeout")

type idleTimeoutReader struct {
	body         io.ReadCloser
	idleTimeout  time.Duration
	start        time.Time
	lastActivity atomic.Int64 // 相对 start 的单调时钟偏移纳秒数，免疫 NTP 墙钟跳变。
	eofReached   atomic.Bool
	timedOut     atomic.Bool
	closeOnce    sync.Once
	stopCh       chan struct{}
	doneCh       chan struct{}
}

func newIdleTimeoutReader(body io.ReadCloser, idleTimeout time.Duration) *idleTimeoutReader {
	r := &idleTimeoutReader{
		body:        body,
		idleTimeout: idleTimeout,
		start:       time.Now(),
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
	}
	go r.watch()
	return r
}

func (r *idleTimeoutReader) watch() {
	defer close(r.doneCh)
	timer := time.NewTimer(r.idleTimeout)
	defer timer.Stop()
	for {
		select {
		case <-r.stopCh:
			return
		case <-timer.C:
			if r.eofReached.Load() {
				return
			}
			elapsed := time.Since(r.start) - time.Duration(r.lastActivity.Load())
			if elapsed >= r.idleTimeout {
				r.timedOut.Store(true)
				r.closeBodyOnce()
				return
			}
			timer.Reset(r.idleTimeout - elapsed)
		}
	}
}

// Read 实现 io.Reader，在每次读出字节时刷新最后活跃时间戳并在超时前持续透传流数据。
func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.lastActivity.Store(int64(time.Since(r.start)))
	}
	if errors.Is(err, io.EOF) {
		r.eofReached.Store(true)
	}
	return n, err
}

func (r *idleTimeoutReader) closeBodyOnce() {
	r.closeOnce.Do(func() {
		_ = r.body.Close()
	})
}

func (r *idleTimeoutReader) stop() {
	close(r.stopCh)
	<-r.doneCh
}

// readEventsWithTimeout 按 SSE 规则读取事件，并在底层 Read 持续 idleTimeout 无新字节时主动中止读取。
// 返回前必先等待看门狗协程完全退出，彻底杜绝与调用方 defer resp.Body.Close() 的并发 Close 竞态。
// JoinURL 拼接服务端点路径并避开 `/v1/v1` 重复前缀。
func JoinURL(base, path string) string {
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/v1") && strings.HasPrefix(path, "/v1/") {
		return base + path[len("/v1"):]
	}
	return base + path
}

// ReadEventsWithTimeout 按字节级空闲超时流式读取 SSE 事件并逐条回调 handle。
func ReadEventsWithTimeout(ctx context.Context, body io.ReadCloser, idleTimeout time.Duration, handle func(event string, data []byte) error) error {
	if idleTimeout <= 0 {
		idleTimeout = DefaultStreamIdleTimeout
	}
	reader := newIdleTimeoutReader(body, idleTimeout)
	defer reader.stop()

	scanner := bufio.NewScanner(reader)
	// 一个事件可能很长（一段大的工具参数），默认 64KB 的行上限不够。
	scanner.Buffer(make([]byte, 64*1024), maxSSEEventBytes)
	event := ""
	var data bytes.Buffer
	dispatch := func() error {
		defer func() {
			event = ""
			data.Reset()
		}()
		if data.Len() == 0 {
			return nil
		}
		return handle(event, data.Bytes())
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := dispatch(); err != nil {
				return err
			}
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "data":
			if data.Len()+len(value)+1 > maxSSEEventBytes {
				return Failure{
					Kind:    FailureUpstream,
					Summary: locales.LlmBadStreamEvent(event),
					Detail:  "SSE event exceeds 16 MiB limit",
				}
			}
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
		}
	}
	if reader.timedOut.Load() && !reader.eofReached.Load() && ctx.Err() == nil {
		return Failure{
			Kind:    FailureNetwork,
			Summary: locales.LlmConnectFailed(),
			Detail:  errStreamIdleTimeout.Error(),
		}
	}
	if err := scanner.Err(); err != nil {
		return ClassifyTransportError(locales.Wrap(locales.LlmReadStreamDisconnected(err.Error()), err))
	}
	return dispatch()
}
