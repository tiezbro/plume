// test_helpers_test.go 提供脱离完整 *shell.app 的串行 UI 调度器与极简内存 v2 插件流夹具，供包内各测试复用。
package actions

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
)

type testUIDispatcher struct {
	ch   chan func()
	stop chan struct{}
	done chan struct{}
}

func newTestUIDispatcher(t *testing.T) *testUIDispatcher {
	t.Helper()
	d := &testUIDispatcher{
		ch:   make(chan func(), 128),
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	go func() {
		defer close(d.done)
		for {
			select {
			case fn := <-d.ch:
				if fn != nil {
					fn()
				}
			case <-d.stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(d.stop)
		<-d.done
	})
	return d
}

func (d *testUIDispatcher) Dispatch(fn func()) {
	if fn == nil {
		return
	}
	select {
	case d.ch <- fn:
	case <-d.stop:
	}
}

func (d *testUIDispatcher) Run(fn func()) {
	done := make(chan struct{})
	d.Dispatch(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
	case <-d.stop:
	}
}

func newTestAppAndRuntime(t *testing.T, dataDir string, dispatch func(func())) (*state.App, *state.Runtime) {
	t.Helper()
	if dataDir == "" {
		dataDir = t.TempDir()
	}
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Dispatch: dispatch,
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	app := &state.App{
		RT:      rt,
		DataDir: dataDir,
		Views:   map[string]*state.SessionView{},
	}
	return app, rt
}

func newTestAppWithSerialUI(t *testing.T, dataDir string) (*state.App, *state.Runtime, *testUIDispatcher) {
	t.Helper()
	uiLoop := newTestUIDispatcher(t)
	app, rt := newTestAppAndRuntime(t, dataDir, uiLoop.Dispatch)
	return app, rt, uiLoop
}

func newTestExtUI(t *testing.T, mgr *pluginui.Manager, entries []pluginui.ExternalSlotEntry) *pluginui.ExternalUIAdapter {
	t.Helper()
	return pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return entries
		},
	})
}

// serveSimplePluginStream 实现极简内存 v2 JSON-RPC 插件流，脱离 pkg/pluginsdk 供独立单测使用。
func serveSimplePluginStream(
	pluginID, version string,
	onCommandList func(ctx context.Context) (pluginapi.CommandListResponse, error),
	onCommandExec func(ctx context.Context, req pluginapi.CommandExecRequest) (pluginapi.CommandExecResponse, error),
	onMentionQuery func(ctx context.Context, req pluginapi.MentionQueryRequest) (pluginapi.MentionQueryResponse, error),
) func(ctx context.Context, r io.Reader, w io.Writer) error {
	return func(ctx context.Context, r io.Reader, w io.Writer) error {
		br := bufio.NewReader(r)
		writeCh := make(chan pluginapi.Envelope, 32)
		writerDone := make(chan struct{})
		var reqWG sync.WaitGroup
		go func() {
			defer close(writerDone)
			for env := range writeCh {
				raw, err := json.Marshal(env)
				if err != nil {
					continue
				}
				raw = append(raw, '\n')
				_, _ = w.Write(raw)
			}
		}()
		defer func() {
			reqWG.Wait()
			close(writeCh)
			<-writerDone
		}()

		sendResp := func(id string, body any, pErr *pluginapi.Error) {
			env := pluginapi.Envelope{
				V:    pluginapi.ProtocolVersion,
				Kind: pluginapi.KindResponse,
				ID:   id,
			}
			if pErr != nil {
				env.OK = pluginapi.BoolPtr(false)
				env.Error = pErr
			} else {
				env.OK = pluginapi.BoolPtr(true)
				if body != nil {
					raw, _ := json.Marshal(body)
					env.Body = raw
				}
			}
			select {
			case writeCh <- env:
			case <-ctx.Done():
			}
		}

		for {
			env, err := pluginapi.ReadFrame(br)
			if err != nil {
				if errors.Is(err, io.EOF) || ctx.Err() != nil {
					return nil
				}
				return err
			}
			if env.Kind != pluginapi.KindRequest {
				continue
			}
			switch env.Op {
			case pluginapi.OpHello:
				var req pluginapi.HelloRequest
				_ = json.Unmarshal(env.Body, &req)
				sendResp(env.ID, pluginapi.HelloResponse{
					PluginID:       pluginID,
					PluginVersion:  version,
					ManifestSHA256: req.ManifestSHA256,
					Selected:       pluginapi.Version{Major: 2, Minor: 2},
					Nonce:          req.Nonce,
					Concurrency:    8,
				}, nil)
			case pluginapi.OpPing:
				sendResp(env.ID, map[string]any{"pong": true}, nil)
			case pluginapi.OpShutdown:
				sendResp(env.ID, map[string]any{"ok": true}, nil)
				return nil
			case pluginapi.OpCommandList:
				reqID := env.ID
				reqWG.Add(1)
				go func() {
					defer reqWG.Done()
					if onCommandList == nil {
						sendResp(reqID, pluginapi.CommandListResponse{}, nil)
						return
					}
					resp, cErr := onCommandList(ctx)
					if cErr != nil {
						sendResp(reqID, nil, pluginapi.NewError(pluginapi.CodeHandlerError, cErr.Error()))
						return
					}
					sendResp(reqID, resp, nil)
				}()
			case pluginapi.OpCommandExec:
				reqID := env.ID
				rawBody := env.Body
				reqWG.Add(1)
				go func() {
					defer reqWG.Done()
					var req pluginapi.CommandExecRequest
					_ = json.Unmarshal(rawBody, &req)
					if onCommandExec == nil {
						sendResp(reqID, pluginapi.CommandExecResponse{}, nil)
						return
					}
					resp, cErr := onCommandExec(ctx, req)
					if cErr != nil {
						sendResp(reqID, nil, pluginapi.NewError(pluginapi.CodeHandlerError, cErr.Error()))
						return
					}
					sendResp(reqID, resp, nil)
				}()
			case pluginapi.OpMentionQuery:
				reqID := env.ID
				rawBody := env.Body
				reqWG.Add(1)
				go func() {
					defer reqWG.Done()
					var req pluginapi.MentionQueryRequest
					_ = json.Unmarshal(rawBody, &req)
					if onMentionQuery == nil {
						sendResp(reqID, pluginapi.MentionQueryResponse{}, nil)
						return
					}
					resp, cErr := onMentionQuery(ctx, req)
					if cErr != nil {
						sendResp(reqID, nil, pluginapi.NewError(pluginapi.CodeHandlerError, cErr.Error()))
						return
					}
					sendResp(reqID, resp, nil)
				}()
			default:
				sendResp(env.ID, map[string]any{"ok": true}, nil)
			}
		}
	}
}
