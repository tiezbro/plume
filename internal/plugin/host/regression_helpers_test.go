// regression_helpers_test.go 提供并发准入、关闭回收与在途握手回归测试共用的可控启动器与子进程替身。
package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// gatedLauncher 包装受控测试启动器，可在 Launch 期间可控阻塞/放行以确定性测试并发冷启动与 Close 竞态。
type gatedLauncher struct {
	inner     *testControlledLauncher
	onLaunch  func(ctx context.Context, img VerifiedImage) error
	launched  atomic.Int64
	afterHook func(pid int)
}

func (g *gatedLauncher) Available() bool { return g.inner.Available() }

func (g *gatedLauncher) Launch(ctx context.Context, img VerifiedImage, policy LaunchPolicy) (Child, error) {
	if g.onLaunch != nil {
		if err := g.onLaunch(ctx, img); err != nil {
			return nil, err
		}
	}
	ch, err := g.inner.Launch(ctx, img, policy)
	if err == nil {
		g.launched.Add(1)
		if g.afterHook != nil {
			g.afterHook(ch.PID())
		}
	}
	return ch, err
}

type firstWriteNotifyWriter struct {
	inner  io.WriteCloser
	once   sync.Once
	notify chan<- struct{}
}

func (w *firstWriteNotifyWriter) Write(p []byte) (int, error) {
	n, err := w.inner.Write(p)
	if n > 0 && w.notify != nil {
		w.once.Do(func() {
			select {
			case w.notify <- struct{}{}:
			default:
			}
		})
	}
	return n, err
}

func (w *firstWriteNotifyWriter) Close() error { return w.inner.Close() }

type firstWriteNotifyChild struct {
	Child
	stdin io.WriteCloser
}

func (c *firstWriteNotifyChild) Stdin() io.WriteCloser { return c.stdin }

type helloWriteNotifyLauncher struct {
	inner        ProcessLauncher
	onHelloWrite chan<- struct{}
}

func (l *helloWriteNotifyLauncher) Available() bool { return l.inner.Available() }

func (l *helloWriteNotifyLauncher) Launch(ctx context.Context, img VerifiedImage, policy LaunchPolicy) (Child, error) {
	ch, err := l.inner.Launch(ctx, img, policy)
	if err != nil {
		return nil, err
	}
	return &firstWriteNotifyChild{
		Child: ch,
		stdin: &firstWriteNotifyWriter{inner: ch.Stdin(), notify: l.onHelloWrite},
	}, nil
}

type slowWaitChild struct {
	Child
	waitEntered chan struct{}
	releaseWait chan struct{}
	enterOnce   sync.Once
}

func (c *slowWaitChild) Wait() error {
	c.enterOnce.Do(func() {
		close(c.waitEntered)
	})
	<-c.releaseWait
	return c.Child.Wait()
}

type slowWaitLauncher struct {
	inner       *testControlledLauncher
	waitEntered chan struct{}
	releaseWait chan struct{}
}

func (l *slowWaitLauncher) Available() bool { return l.inner.Available() }

func (l *slowWaitLauncher) Launch(ctx context.Context, img VerifiedImage, policy LaunchPolicy) (Child, error) {
	ch, err := l.inner.Launch(ctx, img, policy)
	if err != nil {
		return nil, err
	}
	return &slowWaitChild{
		Child:       ch,
		waitEntered: l.waitEntered,
		releaseWait: l.releaseWait,
	}, nil
}

type memKillErrChild struct {
	pid         int
	stdinW      *io.PipeWriter
	stdoutR     *io.PipeReader
	stderrR     *io.PipeReader
	stdoutW     *io.PipeWriter
	stderrW     *io.PipeWriter
	stdinR      *io.PipeReader
	killErr     error
	releaseWait <-chan struct{}
	doneOnce    sync.Once
	doneCh      chan struct{}
	killCalled  atomic.Int32
}

func newMemKillErrChild(pid int, killErr error, releaseWait <-chan struct{}) *memKillErrChild {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	c := &memKillErrChild{
		pid:         pid,
		stdinW:      inW,
		stdoutR:     outR,
		stderrR:     errR,
		stdoutW:     outW,
		stderrW:     errW,
		stdinR:      inR,
		killErr:     killErr,
		releaseWait: releaseWait,
		doneCh:      make(chan struct{}),
	}
	go c.serve()
	return c
}

func (c *memKillErrChild) serve() {
	br := bufio.NewReader(c.stdinR)
	for {
		env, err := pluginapi.ReadFrame(br)
		if err != nil {
			return
		}
		if env.Kind != pluginapi.KindRequest {
			continue
		}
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
			_ = pluginapi.WriteFrame(c.stdoutW, pluginapi.Envelope{
				V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true), Body: body,
			})
		case pluginapi.OpToolCall:
			_ = pluginapi.WriteFrame(c.stdoutW, pluginapi.Envelope{
				V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true),
				Body: json.RawMessage(`{"output":{"text":"ok","pid":99999,"hooks":0,"actions":0}}`),
			})
		case pluginapi.OpPing:
			_ = pluginapi.WriteFrame(c.stdoutW, pluginapi.Envelope{
				V: pluginapi.ProtocolVersion, Kind: pluginapi.KindResponse, ID: env.ID, OK: pluginapi.BoolPtr(true),
				Body: json.RawMessage(`{}`),
			})
		case pluginapi.OpShutdown:
			// 故意不回复也不退出，确保宿主在 ShutdownGrace 后进入 Kill 清理路径。
		}
	}
}

func (c *memKillErrChild) PID() int              { return c.pid }
func (c *memKillErrChild) Stdin() io.WriteCloser { return c.stdinW }
func (c *memKillErrChild) Stdout() io.ReadCloser { return c.stdoutR }
func (c *memKillErrChild) Stderr() io.ReadCloser { return c.stderrR }
func (c *memKillErrChild) Kill() error {
	c.killCalled.Add(1)
	c.doneOnce.Do(func() {
		_ = c.stdinR.Close()
		_ = c.stdoutW.Close()
		_ = c.stderrW.Close()
		close(c.doneCh)
	})
	return c.killErr
}
func (c *memKillErrChild) Wait() error {
	<-c.doneCh
	if c.releaseWait != nil {
		<-c.releaseWait
	}
	return nil
}

type memChildLauncher struct {
	newChild func() Child
}

func (l *memChildLauncher) Available() bool { return true }
func (l *memChildLauncher) Launch(_ context.Context, _ VerifiedImage, _ LaunchPolicy) (Child, error) {
	return l.newChild(), nil
}

// helloGateReader 截获真实外部夹具写出的第一行 hello 响应并在 release 放行前暂停，
// 精确复现「已过 prepareStagedImage 摘要核验且夹具已返回握手数据、宿主尚未发布 Ready」窗口。
type helloGateReader struct {
	inner     io.ReadCloser
	br        *bufio.Reader
	arrived   chan struct{}
	release   <-chan struct{}
	closedCh  chan struct{}
	closeOnce sync.Once
	arrOnce   sync.Once
	buffered  []byte
	gated     bool
}

func newHelloGateReader(inner io.ReadCloser, arrived chan struct{}, release <-chan struct{}) *helloGateReader {
	return &helloGateReader{
		inner:    inner,
		br:       bufio.NewReader(inner),
		arrived:  arrived,
		release:  release,
		closedCh: make(chan struct{}),
	}
}

func (r *helloGateReader) Read(p []byte) (int, error) {
	if !r.gated {
		r.gated = true
		line, err := r.br.ReadBytes('\n')
		if len(line) > 0 {
			r.buffered = line
			r.arrOnce.Do(func() { close(r.arrived) })
			select {
			case <-r.release:
			case <-r.closedCh:
				return 0, io.EOF
			}
		}
		if err != nil && len(r.buffered) == 0 {
			return 0, err
		}
	}
	if len(r.buffered) > 0 {
		n := copy(p, r.buffered)
		r.buffered = r.buffered[n:]
		return n, nil
	}
	return r.br.Read(p)
}

func (r *helloGateReader) Close() error {
	r.closeOnce.Do(func() { close(r.closedCh) })
	return r.inner.Close()
}

type helloGateChild struct {
	Child
	stdout *helloGateReader
}

func (c *helloGateChild) Stdout() io.ReadCloser { return c.stdout }
func (c *helloGateChild) Kill() error {
	_ = c.stdout.Close()
	return c.Child.Kill()
}

type helloGateLauncher struct {
	inner   *testControlledLauncher
	arrived chan struct{}
	release <-chan struct{}
}

func (l *helloGateLauncher) Available() bool { return l.inner.Available() }
func (l *helloGateLauncher) Launch(ctx context.Context, img VerifiedImage, policy LaunchPolicy) (Child, error) {
	ch, err := l.inner.Launch(ctx, img, policy)
	if err != nil {
		return nil, err
	}
	return &helloGateChild{
		Child:  ch,
		stdout: newHelloGateReader(ch.Stdout(), l.arrived, l.release),
	}, nil
}
