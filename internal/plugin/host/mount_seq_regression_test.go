// mount_seq_regression_test.go 验证外部插件宿主 MountUI/UnmountUI 按 surfaceID 隔离的单调序号围栏，
// 确保迟到的 MountUI 响应既不会复活已卸载表面，也不会覆写同/异表面的后续挂载态，且不补发补偿 UnmountUI。
package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type gatedUIMountChild struct {
	pid     int
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stderrR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrW *io.PipeWriter
	stdinR  *io.PipeReader

	writeMu sync.Mutex
	done    sync.Once
	doneCh  chan struct{}

	gatesMu sync.Mutex
	gates   map[string]mountGate // key: surfaceID + "|" + slotID

	unmountMu sync.Mutex
	unmounts  []pluginapi.UIUnmountBody
	unmountCh chan pluginapi.UIUnmountBody
}

type mountGate struct {
	received chan struct{}
	release  <-chan struct{}
}

func newGatedUIMountChild(pid int, gates map[string]mountGate) *gatedUIMountChild {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	c := &gatedUIMountChild{
		pid:       pid,
		stdinW:    inW,
		stdoutR:   outR,
		stderrR:   errR,
		stdoutW:   outW,
		stderrW:   errW,
		stdinR:    inR,
		doneCh:    make(chan struct{}),
		gates:     gates,
		unmountCh: make(chan pluginapi.UIUnmountBody, 16),
	}
	go c.serve()
	return c
}

func (c *gatedUIMountChild) writeEnvelope(env pluginapi.Envelope) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = pluginapi.WriteFrame(c.stdoutW, env)
}

func (c *gatedUIMountChild) serve() {
	br := bufio.NewReader(c.stdinR)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			return
		}
		switch env.Kind {
		case pluginapi.KindRequest:
			c.handleRequest(env)
		case pluginapi.KindNotify:
			if env.Op == pluginapi.OpUIUnmount {
				var body pluginapi.UIUnmountBody
				if json.Unmarshal(env.Body, &body) == nil {
					c.unmountMu.Lock()
					c.unmounts = append(c.unmounts, body)
					c.unmountMu.Unlock()
					select {
					case c.unmountCh <- body:
					default:
					}
				}
			}
		}
	}
}

func (c *gatedUIMountChild) handleRequest(env pluginapi.Envelope) {
	switch env.Op {
	case pluginapi.OpHello:
		req, err := pluginapi.DecodeHelloRequest(env.Body)
		if err != nil {
			return
		}
		body, _ := json.Marshal(pluginapi.HelloResponse{
			PluginID:       req.PluginID,
			PluginVersion:  req.PluginVersion,
			ManifestSHA256: req.ManifestSHA256,
			Selected:       pluginapi.Version{Major: 2, Minor: 0},
			Nonce:          req.Nonce,
			Concurrency:    req.Concurrency,
		})
		c.writeEnvelope(pluginapi.Envelope{
			V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body,
		})
	case pluginapi.OpUIMount:
		var req pluginapi.UIMountRequest
		_ = json.Unmarshal(env.Body, &req)
		key := req.SurfaceID + "|" + req.SlotID
		c.gatesMu.Lock()
		gate, hasGate := c.gates[key]
		c.gatesMu.Unlock()
		if hasGate {
			close(gate.received)
			reqID := env.ID
			go func() {
				select {
				case <-gate.release:
				case <-c.doneCh:
					return
				}
				c.writeEnvelope(pluginapi.Envelope{
					V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: reqID, OK: pluginapi.BoolPtr(true),
					Body: json.RawMessage(`{"mounted":true}`),
				})
			}()
			return
		}
		c.writeEnvelope(pluginapi.Envelope{
			V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true),
			Body: json.RawMessage(`{"mounted":true}`),
		})
	case pluginapi.OpPing:
		c.writeEnvelope(pluginapi.Envelope{
			V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true),
			Body: json.RawMessage(`{}`),
		})
	case pluginapi.OpShutdown:
		c.writeEnvelope(pluginapi.Envelope{
			V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true),
			Body: json.RawMessage(`{}`),
		})
		_ = c.Kill()
	}
}

func (c *gatedUIMountChild) unmountCount(surfaceID string) int {
	c.unmountMu.Lock()
	defer c.unmountMu.Unlock()
	n := 0
	for _, u := range c.unmounts {
		if u.SurfaceID == surfaceID {
			n++
		}
	}
	return n
}

func (c *gatedUIMountChild) PID() int              { return c.pid }
func (c *gatedUIMountChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *gatedUIMountChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *gatedUIMountChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *gatedUIMountChild) Kill() error {
	c.done.Do(func() {
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		_ = c.stderrW.Close()
		close(c.doneCh)
	})
	return nil
}
func (c *gatedUIMountChild) Wait() error {
	<-c.doneCh
	return nil
}

func TestMountUIMonotonicSeqFenceLateMountIgnored(t *testing.T) {
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	pluginsDir := filepath.Join(dataDir, "plugins")
	installSignedManifestPlugin(
		t,
		filepath.Join(pluginsDir, "vendor.uiseq"),
		versionedEchoManifest("vendor.uiseq", "1.0.0", "UI Seq"),
		"k1",
		priv,
	)

	mountARecv := make(chan struct{})
	releaseMountA := make(chan struct{})
	mountX1Recv := make(chan struct{})
	releaseMountX1 := make(chan struct{})
	child := newGatedUIMountChild(41001, map[string]mountGate{
		"surf-A|slot-A":  {received: mountARecv, release: releaseMountA},
		"surf-X|slot-X1": {received: mountX1Recv, release: releaseMountX1},
	})

	host := New(Config{
		DataDir:  dataDir,
		Launcher: &memChildLauncher{newChild: func() Child { return child }},
		TrustPolicy: TrustPolicy{
			Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}},
		},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}

	// 场景 1：Mount A（在途）→ Unmount A → Mount B（成功）→ A 迟到。
	mountAErrCh := make(chan error, 1)
	go func() {
		_, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
			SurfaceID: "surf-A", SlotID: "slot-A", Kind: pluginapi.UISlotPanel,
		})
		mountAErrCh <- err
	}()
	select {
	case <-mountARecv:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Mount A request")
	}

	if err := host.UnmountUI(context.Background(), "vendor.uiseq", pluginapi.UIUnmountBody{
		SurfaceID: "surf-A", Reason: "unmounted",
	}); err != nil {
		t.Fatalf("UnmountUI(surf-A) failed: %v", err)
	}
	select {
	case u := <-child.unmountCh:
		if u.SurfaceID != "surf-A" {
			t.Fatalf("unexpected unmount notification: %+v", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Unmount A notification")
	}

	if _, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
		SurfaceID: "surf-B", SlotID: "slot-B", Kind: pluginapi.UISlotPanel,
	}); err != nil {
		t.Fatalf("MountUI(surf-B) failed: %v", err)
	}

	// 放行迟到的 Mount A 响应：不得重新标回 surf-A 为 mounted，不得影响 surf-B，也不得补发补偿 UnmountUI。
	close(releaseMountA)
	select {
	case err := <-mountAErrCh:
		if err != nil {
			t.Fatalf("late MountUI(surf-A) returned unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for late Mount A completion")
	}

	ep, err := host.lookupExternal("vendor.uiseq")
	if err != nil {
		t.Fatalf("lookupExternal failed: %v", err)
	}
	ep.mu.Lock()
	inst := ep.activeInst
	ep.mu.Unlock()
	if inst == nil {
		t.Fatal("expected active instance")
	}

	inst.mu.Lock()
	_, hasA := inst.mountedSurfaces["surf-A"]
	seqB, hasB := inst.mountedSurfaces["surf-B"]
	inst.mu.Unlock()
	if hasA {
		t.Fatal("late Mount A must not resurrect unmounted surf-A in mountedSurfaces")
	}
	if !hasB || seqB != 1 {
		t.Fatalf("surf-B must stay mounted with seq=1, got hasB=%v seq=%d", hasB, seqB)
	}
	if got := child.unmountCount("surf-A"); got != 1 {
		t.Fatalf("late Mount A must not send compensating UnmountUI, got unmount count=%d", got)
	}

	// 场景 2：同表面重挂竞态 Mount X1（在途）→ Unmount X → Mount X2（成功）→ X1 迟到。
	mountX1ErrCh := make(chan error, 1)
	go func() {
		_, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
			SurfaceID: "surf-X", SlotID: "slot-X1", Kind: pluginapi.UISlotPanel,
		})
		mountX1ErrCh <- err
	}()
	select {
	case <-mountX1Recv:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Mount X1 request")
	}
	if err := host.UnmountUI(context.Background(), "vendor.uiseq", pluginapi.UIUnmountBody{
		SurfaceID: "surf-X", Reason: "replaced",
	}); err != nil {
		t.Fatalf("UnmountUI(surf-X) failed: %v", err)
	}
	select {
	case u := <-child.unmountCh:
		if u.SurfaceID != "surf-X" {
			t.Fatalf("unexpected unmount notification: %+v", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Unmount X notification")
	}
	if _, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
		SurfaceID: "surf-X", SlotID: "slot-X2", Kind: pluginapi.UISlotPanel,
	}); err != nil {
		t.Fatalf("MountUI(surf-X2) failed: %v", err)
	}
	close(releaseMountX1)
	select {
	case err := <-mountX1ErrCh:
		if err != nil {
			t.Fatalf("late MountUI(surf-X1) returned unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for late Mount X1 completion")
	}

	inst.mu.Lock()
	seqX, hasX := inst.mountedSurfaces["surf-X"]
	curSeqX := inst.surfaceSeq["surf-X"]
	inst.mu.Unlock()
	if !hasX || seqX != 3 || curSeqX != 3 {
		t.Fatalf("surf-X must preserve Mount X2 seq=3 without overwrite by late X1, got hasX=%v mountedSeq=%d curSeq=%d", hasX, seqX, curSeqX)
	}
	if got := child.unmountCount("surf-X"); got != 1 {
		t.Fatalf("late Mount X1 must not send compensating UnmountUI, got unmount count=%d", got)
	}
}
