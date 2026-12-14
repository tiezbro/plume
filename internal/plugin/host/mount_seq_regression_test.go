// mount_seq_regression_test.go 验证外部插件宿主 MountUI/UnmountUI 按 surfaceID 隔离的单调序号围栏，
// 确保迟到的 MountUI 响应既不会复活已卸载表面，也不会覆写同/异表面的后续挂载态，且不补发补偿 UnmountUI。
package pluginhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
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

	// 场景 1：Mount A（在途）→ Unmount A → Mount B（成功）→ A 迟到（提交被拒，必须返回 CodeCancelled 且 gen==""）。
	type mountOutcome struct {
		gen string
		err error
	}
	mountAErrCh := make(chan mountOutcome, 1)
	go func() {
		_, gen, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
			SurfaceID: "surf-A", SlotID: "slot-A", Kind: pluginapi.UISlotPanel,
		})
		mountAErrCh <- mountOutcome{gen: gen, err: err}
	}()
	select {
	case <-mountARecv:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Mount A request")
	}

	if err := host.UnmountUI(context.Background(), "vendor.uiseq", "", pluginapi.UIUnmountBody{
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

	if _, genB, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
		SurfaceID: "surf-B", SlotID: "slot-B", Kind: pluginapi.UISlotPanel,
	}); err != nil || genB == "" {
		t.Fatalf("MountUI(surf-B) failed: gen=%q err=%v", genB, err)
	}

	// 放行迟到的 Mount A 响应：必须显式返回 CodeCancelled 且 gen==""，不得重新标回 surf-A，也不得补发补偿 UnmountUI。
	close(releaseMountA)
	select {
	case out := <-mountAErrCh:
		var perr *pluginapi.Error
		if !errors.As(out.err, &perr) || perr.Code != pluginapi.CodeCancelled || out.gen != "" {
			t.Fatalf("late MountUI(surf-A) must return CodeCancelled and empty gen, got gen=%q err=%v", out.gen, out.err)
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

	// 场景 2：同表面重挂竞态 Mount X1（在途）→ Unmount X → Mount X2（成功）→ X1 迟到（必须返回 CodeCancelled 且 gen==""）。
	mountX1ErrCh := make(chan mountOutcome, 1)
	go func() {
		_, gen, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
			SurfaceID: "surf-X", SlotID: "slot-X1", Kind: pluginapi.UISlotPanel,
		})
		mountX1ErrCh <- mountOutcome{gen: gen, err: err}
	}()
	select {
	case <-mountX1Recv:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Mount X1 request")
	}
	if err := host.UnmountUI(context.Background(), "vendor.uiseq", "", pluginapi.UIUnmountBody{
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
	if _, genX2, err := host.MountUI(context.Background(), "vendor.uiseq", pluginapi.UIMountRequest{
		SurfaceID: "surf-X", SlotID: "slot-X2", Kind: pluginapi.UISlotPanel,
	}); err != nil || genX2 == "" {
		t.Fatalf("MountUI(surf-X2) failed: gen=%q err=%v", genX2, err)
	}
	close(releaseMountX1)
	select {
	case out := <-mountX1ErrCh:
		var perr *pluginapi.Error
		if !errors.As(out.err, &perr) || perr.Code != pluginapi.CodeCancelled || out.gen != "" {
			t.Fatalf("late MountUI(surf-X1) must return CodeCancelled and empty gen, got gen=%q err=%v", out.gen, out.err)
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

type mountSeqAwareChild struct {
	pid              int
	advertiseFeature bool
	strictLegacy     bool
	failSlot         string

	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stderrR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrW *io.PipeWriter
	stdinR  *io.PipeReader

	writeMu sync.Mutex
	done    sync.Once
	doneCh  chan struct{}

	mu              sync.Mutex
	activeSlots     map[string]string
	activeSeq       map[string]uint64
	rawMountBodies  []string
	rawUnmountBody  []string
	unmountApplied  int
	unmountRecvCh   chan pluginapi.UIUnmountBody
	mountSeqViolErr error
}

func newMountSeqAwareChild(pid int, advertiseFeature, strictLegacy bool) *mountSeqAwareChild {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	c := &mountSeqAwareChild{
		pid: pid, advertiseFeature: advertiseFeature, strictLegacy: strictLegacy,
		stdinW: inW, stdoutR: outR, stderrR: errR, stdoutW: outW, stderrW: errW, stdinR: inR,
		doneCh: make(chan struct{}), activeSlots: make(map[string]string),
		activeSeq: make(map[string]uint64), unmountRecvCh: make(chan pluginapi.UIUnmountBody, 16),
	}
	go c.serve()
	return c
}

func decodeStrictLegacy(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func waitWireUnmount(t *testing.T, ch <-chan pluginapi.UIUnmountBody, label string) pluginapi.UIUnmountBody {
	t.Helper()
	select {
	case u := <-ch:
		return u
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		return pluginapi.UIUnmountBody{}
	}
}

func (c *mountSeqAwareChild) writeResp(id string, body json.RawMessage, perr *pluginapi.Error) {
	env := pluginapi.Envelope{V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: id, OK: pluginapi.BoolPtr(perr == nil)}
	if perr == nil {
		env.Body = body
	} else {
		env.Error = perr
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = pluginapi.WriteFrame(c.stdoutW, env)
}

func (c *mountSeqAwareChild) serve() {
	br := bufio.NewReader(c.stdinR)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			return
		}
		if env.Kind == pluginapi.KindRequest {
			c.handleRequest(env)
		} else if env.Kind == pluginapi.KindNotify && env.Op == pluginapi.OpUIUnmount {
			c.handleUnmountNotify(env.Body)
		}
	}
}

func (c *mountSeqAwareChild) handleUnmountNotify(raw json.RawMessage) {
	c.mu.Lock()
	c.rawUnmountBody = append(c.rawUnmountBody, string(raw))
	c.mu.Unlock()
	if c.strictLegacy {
		var u struct {
			SurfaceID string `json:"surfaceId"`
			Reason    string `json:"reason,omitempty"`
		}
		if err := decodeStrictLegacy(raw, &u); err != nil {
			c.mu.Lock()
			c.mountSeqViolErr = err
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		delete(c.activeSlots, u.SurfaceID)
		c.unmountApplied++
		c.mu.Unlock()
		c.unmountRecvCh <- pluginapi.UIUnmountBody{SurfaceID: u.SurfaceID, Reason: u.Reason}
		return
	}
	body, err := pluginapi.DecodeUIUnmountBody(raw)
	if err != nil {
		return
	}
	c.mu.Lock()
	if body.MountSeq == 0 || body.MountSeq >= c.activeSeq[body.SurfaceID] {
		delete(c.activeSlots, body.SurfaceID)
		delete(c.activeSeq, body.SurfaceID)
		c.unmountApplied++
	}
	c.mu.Unlock()
	c.unmountRecvCh <- body
}

func (c *mountSeqAwareChild) handleRequest(env pluginapi.Envelope) {
	switch env.Op {
	case pluginapi.OpHello:
		req, err := pluginapi.DecodeHelloRequest(env.Body)
		if err != nil {
			return
		}
		feats := []string{"channels-v2"}
		if c.advertiseFeature {
			feats = append(feats, pluginapi.FeatureUIMountSeq)
		}
		body, _ := json.Marshal(pluginapi.HelloResponse{
			PluginID: req.PluginID, PluginVersion: req.PluginVersion, ManifestSHA256: req.ManifestSHA256,
			Selected: pluginapi.Version{Major: 2, Minor: 0}, Nonce: req.Nonce, Concurrency: req.Concurrency, Features: feats,
		})
		c.writeResp(env.ID, body, nil)
	case pluginapi.OpUIMount:
		c.handleMountRequest(env)
	case pluginapi.OpUIRPC:
		var req pluginapi.UIRPCRequest
		_ = json.Unmarshal(env.Body, &req)
		c.mu.Lock()
		slot, ok := c.activeSlots[req.SurfaceID]
		c.mu.Unlock()
		if !ok {
			c.writeResp(env.ID, nil, pluginapi.NewError(pluginapi.CodeNotFound, "surface not mounted"))
			return
		}
		body, _ := json.Marshal(pluginapi.UIRPCResponse{Result: json.RawMessage(`{"slot":"` + slot + `"}`)})
		c.writeResp(env.ID, body, nil)
	case pluginapi.OpPing:
		c.writeResp(env.ID, json.RawMessage(`{}`), nil)
	case pluginapi.OpShutdown:
		c.writeResp(env.ID, json.RawMessage(`{}`), nil)
		_ = c.Kill()
	}
}

func (c *mountSeqAwareChild) handleMountRequest(env pluginapi.Envelope) {
	c.mu.Lock()
	c.rawMountBodies = append(c.rawMountBodies, string(env.Body))
	c.mu.Unlock()
	if c.strictLegacy {
		var req struct {
			SurfaceID string               `json:"surfaceId"`
			SlotID    string               `json:"slotId"`
			Kind      pluginapi.UISlotKind `json:"kind"`
			SessionID string               `json:"sessionId,omitempty"`
			Context   json.RawMessage      `json:"context,omitempty"`
		}
		if err := decodeStrictLegacy(env.Body, &req); err != nil {
			c.mu.Lock()
			c.mountSeqViolErr = err
			c.mu.Unlock()
			c.writeResp(env.ID, nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unexpected unknown field in legacy ui.mount"))
			return
		}
		if c.failSlot != "" && req.SlotID == c.failSlot {
			c.writeResp(env.ID, nil, pluginapi.NewError(pluginapi.CodeHandlerError, "simulated mount failure"))
			return
		}
		c.mu.Lock()
		c.activeSlots[req.SurfaceID] = req.SlotID
		c.mu.Unlock()
		c.writeResp(env.ID, json.RawMessage(`{"mounted":true}`), nil)
		return
	}
	req, err := pluginapi.DecodeUIMountRequest(env.Body)
	if err != nil {
		c.writeResp(env.ID, nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error()))
		return
	}
	if c.failSlot != "" && req.SlotID == c.failSlot {
		c.writeResp(env.ID, nil, pluginapi.NewError(pluginapi.CodeHandlerError, "simulated mount failure"))
		return
	}
	c.mu.Lock()
	if req.MountSeq == 0 || req.MountSeq >= c.activeSeq[req.SurfaceID] {
		if req.MountSeq > 0 {
			c.activeSeq[req.SurfaceID] = req.MountSeq
		}
		c.activeSlots[req.SurfaceID] = req.SlotID
	}
	c.mu.Unlock()
	c.writeResp(env.ID, json.RawMessage(`{"mounted":true}`), nil)
}

func (c *mountSeqAwareChild) PID() int              { return c.pid }
func (c *mountSeqAwareChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *mountSeqAwareChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *mountSeqAwareChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *mountSeqAwareChild) Wait() error           { <-c.doneCh; return nil }
func (c *mountSeqAwareChild) Kill() error {
	c.done.Do(func() {
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		_ = c.stderrW.Close()
		close(c.doneCh)
	})
	return nil
}

func newMountSeqTestHost(t *testing.T, pluginID string, child Child) *Host {
	t.Helper()
	pub, priv := generateTestKeypair(t)
	dataDir := t.TempDir()
	installSignedManifestPlugin(t, filepath.Join(dataDir, "plugins", pluginID), versionedEchoManifest(pluginID, "1.0.0", "UI Seq"), "k1", priv)
	host := New(Config{
		DataDir:     dataDir,
		Launcher:    &memChildLauncher{newChild: func() Child { return child }},
		TrustPolicy: TrustPolicy{Keys: []TrustedKey{{KeyID: "k1", PublicKey: pub, AllowedPrefixes: []string{"vendor."}}}},
	})
	t.Cleanup(func() { _ = host.Close(context.Background()) })
	if _, err := host.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	return host
}

func mustMountSeqPanel(t *testing.T, host *Host, pid, surf, slot string, seq uint64) string {
	t.Helper()
	_, gen, err := host.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
		SurfaceID: surf, SlotID: slot, Kind: pluginapi.UISlotPanel, MountSeq: seq,
	})
	if err != nil || gen == "" {
		t.Fatalf("MountUI(%s,%s,%d) failed: gen=%q err=%v", surf, slot, seq, gen, err)
	}
	return gen
}

func mustUnmountSeqPanel(t *testing.T, host *Host, pid, gen, surf, reason string, seq uint64) {
	t.Helper()
	if err := host.UnmountUI(context.Background(), pid, gen, pluginapi.UIUnmountBody{
		SurfaceID: surf, Reason: reason, MountSeq: seq,
	}); err != nil {
		t.Fatalf("UnmountUI(%s,%d) failed: %v", surf, seq, err)
	}
}

func TestMountSeqEndToEndDelayedUnmountPreservesActiveSurface(t *testing.T) {
	const pid = "vendor.uiseq.e2e"
	child := newMountSeqAwareChild(41010, true, false)
	host := newMountSeqTestHost(t, pid, child)

	// 1. mount A (seq=1) -> mount B (seq=2) -> 延迟 unmount A (seq=1) -> 过期 mount A (seq=1 必须明确拒返 CodeCancelled)。
	genA := mustMountSeqPanel(t, host, pid, "surf-shared", "slot-A", 1)
	genB := mustMountSeqPanel(t, host, pid, "surf-shared", "slot-B", 2)
	if genA != genB {
		t.Fatalf("expected same active instance generation, got genA=%q genB=%q", genA, genB)
	}
	mustUnmountSeqPanel(t, host, pid, genA, "surf-shared", "replaced", 1)
	if u := waitWireUnmount(t, child.unmountRecvCh, "wire unmount A"); u.SurfaceID != "surf-shared" || u.MountSeq != 1 {
		t.Fatalf("expected wire unmount mountSeq=1, got %+v", u)
	}
	if _, staleGen, staleErr := host.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
		SurfaceID: "surf-shared", SlotID: "slot-A", Kind: pluginapi.UISlotPanel, MountSeq: 1,
	}); staleGen != "" || staleErr == nil {
		t.Fatalf("stale MountUI(seq=1) must fail with empty gen, got gen=%q err=%v", staleGen, staleErr)
	} else {
		var perr *pluginapi.Error
		if !errors.As(staleErr, &perr) || perr.Code != pluginapi.CodeCancelled {
			t.Fatalf("stale MountUI(seq=1) expected CodeCancelled, got %v", staleErr)
		}
	}

	// 2. 宿主表仍保留 B(seq=2)，过期 mount A 未下发，插件端未卸载 B，B 仍正常收发 ui.rpc，旧 seq=1 被拒。
	ep, lookupErr := host.lookupExternal(pid)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	ep.mu.Lock()
	inst := ep.activeInst
	ep.mu.Unlock()
	inst.mu.Lock()
	mountedSeq, mountedOK := inst.mountedSurfaces["surf-shared"]
	inst.mu.Unlock()
	if !mountedOK || mountedSeq != 2 {
		t.Fatalf("host mountedSurfaces must preserve B seq=2, got ok=%v seq=%d", mountedOK, mountedSeq)
	}
	child.mu.Lock()
	rawMountCount, unmountApplied := len(child.rawMountBodies), child.unmountApplied
	child.mu.Unlock()
	if rawMountCount != 2 || unmountApplied != 0 {
		t.Fatalf("unexpected plugin state after stale ops: mounts=%d unmountsApplied=%d", rawMountCount, unmountApplied)
	}
	if _, staleRPCErr := host.InvokeUIRPC(context.Background(), pid, genB, 1, pluginapi.UIRPCRequest{SurfaceID: "surf-shared", Method: "ping"}); staleRPCErr == nil {
		t.Fatal("stale mountSeq=1 ui.rpc must fail when seq=2 is mounted")
	}
	rpcRes, rpcErr := host.InvokeUIRPC(context.Background(), pid, genB, 2, pluginapi.UIRPCRequest{SurfaceID: "surf-shared", Method: "ping"})
	if rpcErr != nil || !strings.Contains(string(rpcRes.Result), `"slot-B"`) {
		t.Fatalf("B must still handle ui.rpc after delayed unmount A, got res=%+v err=%v", rpcRes, rpcErr)
	}

	// 3. 匹配序号 UnmountUI(seq=2) 撤销宿主表并卸载插件端 B。
	mustUnmountSeqPanel(t, host, pid, genB, "surf-shared", "closed", 2)
	if u := waitWireUnmount(t, child.unmountRecvCh, "wire unmount B"); u.MountSeq != 2 {
		t.Fatalf("expected wire unmount seq=2, got %+v", u)
	}
	inst.mu.Lock()
	_, stillMounted := inst.mountedSurfaces["surf-shared"]
	inst.mu.Unlock()
	if stillMounted {
		t.Fatal("matching UnmountUI(seq=2) must remove surf-shared from mountedSurfaces")
	}
	if _, err := host.InvokeUIRPC(context.Background(), pid, genB, 2, pluginapi.UIRPCRequest{SurfaceID: "surf-shared", Method: "ping"}); err == nil {
		t.Fatal("expected ui.rpc to fail after matching unmount B")
	}
}

func TestMountSeqLegacyStrictClientNeverReceivesMountSeqField(t *testing.T) {
	const pid = "vendor.uiseq.legacy"
	child := newMountSeqAwareChild(41011, false, true)
	host := newMountSeqTestHost(t, pid, child)

	// 旧严格解码客户端未宣告 ui.mount_seq，线协议绝不出现 mountSeq 字段，且过期卸载绝不下发无序号 ui.unmount。
	genA := mustMountSeqPanel(t, host, pid, "surf-leg", "slot-A", 1)
	genB := mustMountSeqPanel(t, host, pid, "surf-leg", "slot-B", 2)
	mustUnmountSeqPanel(t, host, pid, genA, "surf-leg", "replaced", 1)

	rpcRes, rpcErr := host.InvokeUIRPC(context.Background(), pid, genB, 2, pluginapi.UIRPCRequest{SurfaceID: "surf-leg", Method: "ping"})
	if rpcErr != nil || !strings.Contains(string(rpcRes.Result), `"slot-B"`) {
		t.Fatalf("legacy client surface B must stay alive after stale unmount A, got res=%+v err=%v", rpcRes, rpcErr)
	}
	mustUnmountSeqPanel(t, host, pid, genB, "surf-leg", "closed", 2)
	if u := waitWireUnmount(t, child.unmountRecvCh, "legacy matching unmount"); u.SurfaceID != "surf-leg" || u.Reason != "closed" {
		t.Fatalf("unexpected legacy unmount body: %+v", u)
	}

	child.mu.Lock()
	viol := child.mountSeqViolErr
	mounts := append([]string(nil), child.rawMountBodies...)
	unmounts := append([]string(nil), child.rawUnmountBody...)
	child.mu.Unlock()
	if viol != nil {
		t.Fatalf("legacy strict client encountered decode violation: %v", viol)
	}
	if len(unmounts) != 1 {
		t.Fatalf("stale unmount A must not be sent to legacy client; expected 1 wire unmount, got %d (%v)", len(unmounts), unmounts)
	}
	for _, raw := range append(mounts, unmounts...) {
		if strings.Contains(raw, "mountSeq") {
			t.Fatalf("legacy client without ui.mount_seq must never receive mountSeq wire field, got %s", raw)
		}
	}
	var perr *pluginapi.Error
	if _, err := host.InvokeUIRPC(context.Background(), pid, genB, 2, pluginapi.UIRPCRequest{SurfaceID: "surf-leg", Method: "ping"}); !errors.As(err, &perr) || perr.Code != pluginapi.CodeNotFound {
		t.Fatalf("expected not_found after matching unmount B, got %v", err)
	}
}

func TestMountSeqFailedNewMountDoesNotLeakOldMountedSurface(t *testing.T) {
	t.Run("feature_aware_client", func(t *testing.T) {
		const pid = "vendor.uiseq.failcleanup"
		child := newMountSeqAwareChild(41012, true, false)
		child.failSlot = "slot-fail"
		host := newMountSeqTestHost(t, pid, child)

		// MountUI(surf, 1) 成功 -> MountUI(surf, 2) 失败未提交 -> UnmountUI(surf, 1) 必须清空 mountedSurfaces。
		gen1 := mustMountSeqPanel(t, host, pid, "surf-leak", "slot-A", 1)
		if _, genFail, err := host.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
			SurfaceID: "surf-leak", SlotID: "slot-fail", Kind: pluginapi.UISlotPanel, MountSeq: 2,
		}); err == nil || genFail != "" {
			t.Fatalf("expected MountUI(surf-leak, 2) to fail with empty gen, got gen=%q err=%v", genFail, err)
		}

		ep, err := host.lookupExternal(pid)
		if err != nil {
			t.Fatal(err)
		}
		ep.mu.Lock()
		inst := ep.activeInst
		ep.mu.Unlock()

		inst.mu.Lock()
		mountedBefore, okBefore := inst.mountedSurfaces["surf-leak"]
		seqBefore := inst.surfaceSeq["surf-leak"]
		inst.mu.Unlock()
		if !okBefore || mountedBefore != 1 || seqBefore != 2 {
			t.Fatalf("expected mountedSurfaces=1 and surfaceSeq=2 before unmount(1), got ok=%v mounted=%d seq=%d", okBefore, mountedBefore, seqBefore)
		}

		mustUnmountSeqPanel(t, host, pid, gen1, "surf-leak", "closed", 1)
		if u := waitWireUnmount(t, child.unmountRecvCh, "wire unmount after failed mount(2)"); u.SurfaceID != "surf-leak" || u.MountSeq != 1 {
			t.Fatalf("expected wire unmount seq=1, got %+v", u)
		}

		inst.mu.Lock()
		_, stillMounted := inst.mountedSurfaces["surf-leak"]
		mountedLen := len(inst.mountedSurfaces)
		inst.mu.Unlock()
		if stillMounted || mountedLen != 0 {
			t.Fatalf("expected mountedSurfaces to be empty after UnmountUI(surf-leak, 1), got stillMounted=%v len=%d", stillMounted, mountedLen)
		}
		var perr *pluginapi.Error
		if _, err := host.InvokeUIRPC(context.Background(), pid, gen1, 1, pluginapi.UIRPCRequest{SurfaceID: "surf-leak", Method: "ping"}); !errors.As(err, &perr) || perr.Code != pluginapi.CodeNotFound {
			t.Fatalf("expected not_found after unmount(1), got %v", err)
		}
	})

	t.Run("legacy_client_clears_host_entry_without_wire_unmount", func(t *testing.T) {
		const pid = "vendor.uiseq.failcleanuplegacy"
		child := newMountSeqAwareChild(41013, false, true)
		child.failSlot = "slot-fail"
		host := newMountSeqTestHost(t, pid, child)

		gen1 := mustMountSeqPanel(t, host, pid, "surf-leg-leak", "slot-A", 1)
		if _, genFail, err := host.MountUI(context.Background(), pid, pluginapi.UIMountRequest{
			SurfaceID: "surf-leg-leak", SlotID: "slot-fail", Kind: pluginapi.UISlotPanel, MountSeq: 2,
		}); err == nil || genFail != "" {
			t.Fatalf("expected legacy MountUI(surf-leg-leak, 2) to fail with empty gen, got gen=%q err=%v", genFail, err)
		}
		mustUnmountSeqPanel(t, host, pid, gen1, "surf-leg-leak", "closed", 1)

		ep, err := host.lookupExternal(pid)
		if err != nil {
			t.Fatal(err)
		}
		ep.mu.Lock()
		inst := ep.activeInst
		ep.mu.Unlock()
		inst.mu.Lock()
		_, stillMounted := inst.mountedSurfaces["surf-leg-leak"]
		mountedLen := len(inst.mountedSurfaces)
		inst.mu.Unlock()
		if stillMounted || mountedLen != 0 {
			t.Fatalf("expected legacy host mountedSurfaces empty after UnmountUI(1), got stillMounted=%v len=%d", stillMounted, mountedLen)
		}
		child.mu.Lock()
		wireUnmounts := len(child.rawUnmountBody)
		child.mu.Unlock()
		if wireUnmounts != 0 {
			t.Fatalf("stale unmount(1) must not send unsequenced ui.unmount to legacy client, got %d", wireUnmounts)
		}
	})
}
