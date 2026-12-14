// test_helpers_test.go 提供 web/preview 原生视图无头单测共用的响应式审计、位图构造、事件总线与 RPC 替身。
package preview

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在视图/绑定内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖副作用 StaticEffects=%v", se)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return raw
}

func makeTestBitmap(t *testing.T, w, h int, c color.RGBA) *ui.Bitmap {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	bmp, err := ui.DecodeBitmap(buf.Bytes())
	if err != nil {
		t.Fatalf("decode bitmap: %v", err)
	}
	return bmp
}

func absDiffU8(a, b uint8) int {
	if a >= b {
		return int(a - b)
	}
	return int(b - a)
}

type mockEventBus struct {
	nextID int
	subs   map[int]func(string, json.RawMessage)
	unsubs int
}

func newMockEventBus() *mockEventBus {
	return &mockEventBus{subs: map[int]func(string, json.RawMessage){}}
}

func (b *mockEventBus) subscribe(fn func(string, json.RawMessage)) func() {
	b.nextID++
	id := b.nextID
	b.subs[id] = fn
	return func() {
		if _, ok := b.subs[id]; ok {
			delete(b.subs, id)
			b.unsubs++
		}
	}
}

func (b *mockEventBus) emit(topic string, payload json.RawMessage) {
	for _, fn := range b.subs {
		fn(topic, payload)
	}
}

type recordedCall struct {
	Method string
	Args   json.RawMessage
}

type mockPreviewRPC struct {
	calls          []recordedCall
	stateResp      pluginapi.WebSurfaceStateResponse
	stateErr       error
	syncMountResp  pluginapi.WebSurfaceSyncMountResponse
	syncMountErr   error
	actionErr      map[string]error
	actionResp     map[string]pluginapi.WebSurfaceActionResponse
	tweaksErr      error
	tweaksResp     pluginapi.WebSurfaceActionResponse
	onSyncMount    func(pluginapi.WebSurfaceSyncMountRequest) (pluginapi.WebSurfaceSyncMountResponse, error)
	onAction       func(pluginapi.WebSurfaceActionRequest) (pluginapi.WebSurfaceActionResponse, error)
	onTweaks       func(pluginapi.WebSurfaceTweaksRequest) (pluginapi.WebSurfaceActionResponse, error)
	deferCallbacks bool
	pendingDoneFns []func()
}

func newMockPreviewRPC(st pluginapi.WebSurfaceStateResponse) *mockPreviewRPC {
	return &mockPreviewRPC{
		stateResp:  st,
		actionErr:  map[string]error{},
		actionResp: map[string]pluginapi.WebSurfaceActionResponse{},
		tweaksResp: pluginapi.WebSurfaceActionResponse{OK: true},
	}
}

func (m *mockPreviewRPC) call(method string, args json.RawMessage, done func(json.RawMessage, error)) {
	m.calls = append(m.calls, recordedCall{Method: method, Args: bytes.Clone(args)})
	finish := func(resp any, err error) {
		if done == nil {
			return
		}
		var raw json.RawMessage
		if err == nil && resp != nil {
			raw, _ = json.Marshal(resp)
		}
		if m.deferCallbacks {
			m.pendingDoneFns = append(m.pendingDoneFns, func() { done(raw, err) })
			return
		}
		done(raw, err)
	}

	switch method {
	case pluginapi.WebSurfaceRPCState:
		finish(m.stateResp, m.stateErr)
	case pluginapi.WebSurfaceRPCSyncMount:
		var req pluginapi.WebSurfaceSyncMountRequest
		_ = json.Unmarshal(args, &req)
		if m.onSyncMount != nil {
			resp, err := m.onSyncMount(req)
			finish(resp, err)
			return
		}
		resp := m.syncMountResp
		if !resp.OK && m.syncMountErr == nil {
			resp.OK = true
			resp.MountSeq = req.MountSeq
			resp.ResourceID = req.ResourceID
		}
		finish(resp, m.syncMountErr)
	case pluginapi.WebSurfaceRPCAction:
		var req pluginapi.WebSurfaceActionRequest
		_ = json.Unmarshal(args, &req)
		if m.onAction != nil {
			resp, err := m.onAction(req)
			finish(resp, err)
			return
		}
		if err := m.actionErr[req.ActionID]; err != nil {
			finish(nil, err)
			return
		}
		if resp, ok := m.actionResp[req.ActionID]; ok {
			finish(resp, nil)
			return
		}
		finish(pluginapi.WebSurfaceActionResponse{OK: true, ActiveID: req.ResourceID}, nil)
	case pluginapi.WebSurfaceRPCTweaks:
		var req pluginapi.WebSurfaceTweaksRequest
		_ = json.Unmarshal(args, &req)
		if m.onTweaks != nil {
			resp, err := m.onTweaks(req)
			finish(resp, err)
			return
		}
		if m.tweaksErr != nil {
			finish(nil, m.tweaksErr)
			return
		}
		resp := m.tweaksResp
		if !resp.OK && resp.Message == "" {
			resp.OK = true
		}
		resp.ActiveID = req.ResourceID
		finish(resp, nil)
	default:
		finish(nil, pluginapi.NewError(pluginapi.CodeNotFound, "unknown method: "+method))
	}
}

func (m *mockPreviewRPC) flushDeferred() {
	fns := m.pendingDoneFns
	m.pendingDoneFns = nil
	for _, fn := range fns {
		fn()
	}
}

func (m *mockPreviewRPC) countMethod(method string) int {
	n := 0
	for _, c := range m.calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

func (m *mockPreviewRPC) actionRequests() []pluginapi.WebSurfaceActionRequest {
	var out []pluginapi.WebSurfaceActionRequest
	for _, c := range m.calls {
		if c.Method == pluginapi.WebSurfaceRPCAction {
			var req pluginapi.WebSurfaceActionRequest
			if json.Unmarshal(c.Args, &req) == nil {
				out = append(out, req)
			}
		}
	}
	return out
}

func (m *mockPreviewRPC) syncMountRequests() []pluginapi.WebSurfaceSyncMountRequest {
	var out []pluginapi.WebSurfaceSyncMountRequest
	for _, c := range m.calls {
		if c.Method == pluginapi.WebSurfaceRPCSyncMount {
			var req pluginapi.WebSurfaceSyncMountRequest
			if json.Unmarshal(c.Args, &req) == nil {
				out = append(out, req)
			}
		}
	}
	return out
}

func (m *mockPreviewRPC) tweaksRequests() []pluginapi.WebSurfaceTweaksRequest {
	var out []pluginapi.WebSurfaceTweaksRequest
	for _, c := range m.calls {
		if c.Method == pluginapi.WebSurfaceRPCTweaks {
			var req pluginapi.WebSurfaceTweaksRequest
			if json.Unmarshal(c.Args, &req) == nil {
				out = append(out, req)
			}
		}
	}
	return out
}

func newThemedTester(w, h float32, dark bool, build func()) (*ui.Tester, *ui.Signal[bool]) {
	darkSig := ui.NewSignal(dark)
	tt := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		r := theme.Reader()
		ui.Column().Key("preview-test-shell").Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(build)
	}, w, h)
	tt.SetDark(dark)
	tt.SetLocale("zh-Hans")
	return tt, darkSig
}
