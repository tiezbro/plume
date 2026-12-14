// native_terminal_session_test.go 无头验证 L3 通用宿主原生视图 terminal_session（兼 terminal）：
// 零 WebView 挂载与任意 PluginID 通用注册、TOFU 信任后直连 PTY 回显/Resize 同步/主题字体热更新、
// 可编辑命令审批卡片落地到远端 SSH 执行、SFTP 上传/下载/取消、Lease 撤销即刻解绑、
// 窗口显隐暂停恢复与卸载清理，以及 1,000 主机 + 1,000 SFTP 项 + 高频 PTY 流 P95 <= 8.33ms 预算。
package pluginui

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"golang.org/x/crypto/ssh"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/tokens/theme"
)

type termSizeEvent struct {
	cols int
	rows int
}

type uiTestSSHServer struct {
	addr     string
	host     string
	port     int
	signer   ssh.Signer
	fp       string
	ln       net.Listener
	sftpRoot string

	mu            sync.Mutex
	execCmds      chan string
	windowChanges chan termSizeEvent
	shellInput    chan string
	shellPush     chan []byte
	shellReady    chan struct{}
	shellReadySet atomic.Bool
	sftpWriteHook func(offset int64, n int)
}

func startUITestSSHServer(t *testing.T, password string) *uiTestSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &uiTestSSHServer{
		addr:          ln.Addr().String(),
		host:          host,
		port:          port,
		signer:        signer,
		fp:            ssh.FingerprintSHA256(signer.PublicKey()),
		ln:            ln,
		sftpRoot:      t.TempDir(),
		execCmds:      make(chan string, 32),
		windowChanges: make(chan termSizeEvent, 64),
		shellInput:    make(chan string, 64),
		shellPush:     make(chan []byte, 2048),
		shellReady:    make(chan struct{}),
	}
	passCheck := func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if string(pass) == password {
			return &ssh.Permissions{}, nil
		}
		return nil, errors.New("bad password")
	}
	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go srv.handleConn(conn, passCheck)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return srv
}

func (s *uiTestSSHServer) setSFTPWriteHook(fn func(offset int64, n int)) {
	s.mu.Lock()
	s.sftpWriteHook = fn
	s.mu.Unlock()
}

func (s *uiTestSSHServer) handleConn(raw net.Conn, passCheck func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error)) {
	cfg := &ssh.ServerConfig{PasswordCallback: passCheck}
	cfg.AddHostKey(s.signer)
	sc, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		_ = raw.Close()
		return
	}
	defer func() { _ = sc.Close() }()
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(ch, requests)
	}
}

func (s *uiTestSSHServer) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	for req := range reqs {
		switch req.Type {
		case "pty-req":
			_ = req.Reply(true, nil)
		case "window-change":
			var p struct {
				Cols   uint32
				Rows   uint32
				Width  uint32
				Height uint32
			}
			if ssh.Unmarshal(req.Payload, &p) == nil {
				select {
				case s.windowChanges <- termSizeEvent{cols: int(p.Cols), rows: int(p.Rows)}:
				default:
				}
			}
			_ = req.Reply(true, nil)
		case "shell":
			_ = req.Reply(true, nil)
			done := make(chan struct{})
			if s.shellReadySet.CompareAndSwap(false, true) {
				close(s.shellReady)
			}
			go func() {
				for {
					select {
					case <-done:
						return
					case data := <-s.shellPush:
						if _, err := ch.Write(data); err != nil {
							return
						}
					}
				}
			}()
			go func() {
				defer close(done)
				buf := make([]byte, 1024)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						in := string(buf[:n])
						select {
						case s.shellInput <- in:
						default:
						}
						_, _ = ch.Write([]byte("echo:" + in))
					}
					if err != nil {
						return
					}
				}
			}()
		case "exec":
			var p struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &p)
			select {
			case s.execCmds <- p.Command:
			default:
			}
			_ = req.Reply(true, nil)
			go func(cmd string) {
				_, _ = ch.Write([]byte("ran:" + cmd))
				var st [4]byte
				binary.BigEndian.PutUint32(st[:], 0)
				_, _ = ch.SendRequest("exit-status", false, st[:])
				_ = ch.Close()
			}(p.Command)
		case "subsystem":
			var p struct{ Name string }
			_ = ssh.Unmarshal(req.Payload, &p)
			if p.Name == "sftp" {
				_ = req.Reply(true, nil)
				s.serveSFTP(ch)
				return
			}
			_ = req.Reply(false, nil)
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (s *uiTestSSHServer) serveSFTP(rw io.ReadWriteCloser) {
	defer func() { _ = rw.Close() }()
	const (
		fxpInit, fxpVersion              = 1, 2
		fxpOpen, fxpClose                = 3, 4
		fxpRead, fxpWrite                = 5, 6
		fxpOpendir, fxpReaddir           = 11, 12
		fxpRealpath, fxpStat             = 16, 17
		fxpStatus, fxpHandle             = 101, 102
		fxpData, fxpName, fxpAttrs       = 103, 104, 105
		fxOK, fxEOF, fxNoSuch, fxFailure = 0, 1, 2, 4
		fxfWrite, attrSize, attrPerms    = 0x02, 0x01, 0x04
	)
	appendStr := func(dst []byte, v string) []byte {
		dst = binary.BigEndian.AppendUint32(dst, uint32(len(v)))
		return append(dst, v...)
	}
	readBytes := func(b []byte, off int) ([]byte, int) {
		n := int(binary.BigEndian.Uint32(b[off : off+4]))
		return b[off+4 : off+4+n], off + 4 + n
	}
	sendPkt := func(pkt []byte) {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(pkt)))
		_, _ = rw.Write(hdr[:])
		_, _ = rw.Write(pkt)
	}
	sendStatus := func(id, code uint32, msg string) {
		var b []byte
		b = append(b, fxpStatus)
		b = binary.BigEndian.AppendUint32(b, id)
		b = binary.BigEndian.AppendUint32(b, code)
		b = appendStr(b, msg)
		b = appendStr(b, "en")
		sendPkt(b)
	}
	resolve := func(p string) string {
		clean := path.Clean("/" + strings.TrimPrefix(p, "."))
		return filepath.Join(s.sftpRoot, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	}
	handles := map[string]any{}
	dirDone := map[string]bool{}
	nextH := 1
	defer func() {
		for _, v := range handles {
			if f, ok := v.(*os.File); ok {
				_ = f.Close()
			}
		}
	}()
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(rw, hdr[:]); err != nil {
			return
		}
		pkt := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		if _, err := io.ReadFull(rw, pkt); err != nil {
			return
		}
		if pkt[0] == fxpInit {
			var b [5]byte
			b[0] = fxpVersion
			binary.BigEndian.PutUint32(b[1:5], 3)
			sendPkt(b[:])
			continue
		}
		id := binary.BigEndian.Uint32(pkt[1:5])
		body := pkt[5:]
		switch pkt[0] {
		case fxpRealpath:
			var b []byte
			b = append(b, fxpName)
			b = binary.BigEndian.AppendUint32(b, id)
			b = binary.BigEndian.AppendUint32(b, 1)
			b = appendStr(b, "/")
			b = appendStr(b, "/")
			b = binary.BigEndian.AppendUint32(b, 0)
			sendPkt(b)
		case fxpStat:
			pB, _ := readBytes(body, 0)
			info, err := os.Stat(resolve(string(pB)))
			if err != nil {
				sendStatus(id, fxNoSuch, err.Error())
				continue
			}
			var b []byte
			b = append(b, fxpAttrs)
			b = binary.BigEndian.AppendUint32(b, id)
			b = binary.BigEndian.AppendUint32(b, attrSize|attrPerms)
			b = binary.BigEndian.AppendUint64(b, uint64(info.Size()))
			mode := uint32(0o100644)
			if info.IsDir() {
				mode = 0o040755
			}
			b = binary.BigEndian.AppendUint32(b, mode)
			sendPkt(b)
		case fxpOpendir:
			pB, _ := readBytes(body, 0)
			dir := resolve(string(pB))
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				sendStatus(id, fxNoSuch, "not a dir")
				continue
			}
			hid := fmt.Sprintf("d%d", nextH)
			nextH++
			handles[hid] = dir
			var b []byte
			b = append(b, fxpHandle)
			b = binary.BigEndian.AppendUint32(b, id)
			b = appendStr(b, hid)
			sendPkt(b)
		case fxpReaddir:
			hB, _ := readBytes(body, 0)
			hid := string(hB)
			if dirDone[hid] {
				sendStatus(id, fxEOF, "eof")
				continue
			}
			dirDone[hid] = true
			dir, _ := handles[hid].(string)
			entries, err := os.ReadDir(dir)
			if err != nil {
				sendStatus(id, fxFailure, err.Error())
				continue
			}
			var b []byte
			b = append(b, fxpName)
			b = binary.BigEndian.AppendUint32(b, id)
			b = binary.BigEndian.AppendUint32(b, uint32(len(entries)))
			for _, e := range entries {
				info, _ := e.Info()
				b = appendStr(b, e.Name())
				b = appendStr(b, e.Name())
				b = binary.BigEndian.AppendUint32(b, attrSize|attrPerms)
				var sz uint64
				if info != nil {
					sz = uint64(info.Size())
				}
				b = binary.BigEndian.AppendUint64(b, sz)
				mode := uint32(0o100644)
				if e.IsDir() {
					mode = 0o040755
				}
				b = binary.BigEndian.AppendUint32(b, mode)
			}
			sendPkt(b)
		case fxpOpen:
			pB, off := readBytes(body, 0)
			pflags := binary.BigEndian.Uint32(body[off : off+4])
			target := resolve(string(pB))
			var (
				f   *os.File
				err error
			)
			if pflags&fxfWrite != 0 {
				_ = os.MkdirAll(filepath.Dir(target), 0o755)
				f, err = os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			} else {
				f, err = os.Open(target)
			}
			if err != nil {
				sendStatus(id, fxFailure, err.Error())
				continue
			}
			hid := fmt.Sprintf("f%d", nextH)
			nextH++
			handles[hid] = f
			var b []byte
			b = append(b, fxpHandle)
			b = binary.BigEndian.AppendUint32(b, id)
			b = appendStr(b, hid)
			sendPkt(b)
		case fxpRead:
			hB, off := readBytes(body, 0)
			fileOff := int64(binary.BigEndian.Uint64(body[off : off+8]))
			length := binary.BigEndian.Uint32(body[off+8 : off+12])
			f, ok := handles[string(hB)].(*os.File)
			if !ok {
				sendStatus(id, fxFailure, "bad handle")
				continue
			}
			buf := make([]byte, length)
			n, err := f.ReadAt(buf, fileOff)
			if n == 0 && errors.Is(err, io.EOF) {
				sendStatus(id, fxEOF, "eof")
				continue
			}
			if err != nil && !errors.Is(err, io.EOF) {
				sendStatus(id, fxFailure, err.Error())
				continue
			}
			var b []byte
			b = append(b, fxpData)
			b = binary.BigEndian.AppendUint32(b, id)
			b = appendStr(b, string(buf[:n]))
			sendPkt(b)
		case fxpWrite:
			hB, off := readBytes(body, 0)
			fileOff := int64(binary.BigEndian.Uint64(body[off : off+8]))
			data, _ := readBytes(body, off+8)
			f, ok := handles[string(hB)].(*os.File)
			if !ok {
				sendStatus(id, fxFailure, "bad handle")
				continue
			}
			s.mu.Lock()
			hook := s.sftpWriteHook
			s.mu.Unlock()
			if hook != nil {
				hook(fileOff, len(data))
			}
			if _, err := f.WriteAt(data, fileOff); err != nil {
				sendStatus(id, fxFailure, err.Error())
				continue
			}
			sendStatus(id, fxOK, "ok")
		case fxpClose:
			hB, _ := readBytes(body, 0)
			hid := string(hB)
			if f, ok := handles[hid].(*os.File); ok {
				_ = f.Close()
			}
			delete(handles, hid)
			sendStatus(id, fxOK, "ok")
		default:
			sendStatus(id, fxFailure, "unsupported")
		}
	}
}

type spyTerminalConn struct {
	inner TerminalConn

	mu       sync.Mutex
	readBuf  bytes.Buffer
	written  bytes.Buffer
	resizes  []termSizeEvent
	onRead   func()
	onResize func(cols, rows int)
}

func (c *spyTerminalConn) Read(p []byte) (int, error) {
	n, err := c.inner.Read(p)
	if n > 0 {
		c.mu.Lock()
		c.readBuf.Write(p[:n])
		cb := c.onRead
		c.mu.Unlock()
		if cb != nil {
			cb()
		}
	}
	return n, err
}

func (c *spyTerminalConn) Write(p []byte) (int, error) {
	n, err := c.inner.Write(p)
	if n > 0 {
		c.mu.Lock()
		c.written.Write(p[:n])
		c.mu.Unlock()
	}
	return n, err
}

func (c *spyTerminalConn) Close() error { return c.inner.Close() }

func (c *spyTerminalConn) Resize(cols, rows int) error {
	c.mu.Lock()
	c.resizes = append(c.resizes, termSizeEvent{cols: cols, rows: rows})
	cb := c.onResize
	c.mu.Unlock()
	if cb != nil {
		cb(cols, rows)
	}
	return c.inner.Resize(cols, rows)
}

func (c *spyTerminalConn) readSnapshot() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readBuf.String()
}

type termSessionHarness struct {
	srv     *uiTestSSHServer
	svc     *sshhost.Service
	lease   sshhost.Lease
	rt      *fakeRuntime
	mgr     *Manager
	adapter *ExternalUIAdapter
	palSig  *ui.Signal[theme.Palette]
	fontSig *ui.Signal[float32]
	wake    chan struct{}

	mu              sync.Mutex
	attachCalls     int
	detachCalls     int
	stateCalls      int
	connectCalls    int
	sftpListCalls   int
	lastAtt         *TerminalAttachment
	lastSpy         *spyTerminalConn
	visEvents       []pluginapi.TerminalSessionVisibilityRequest
	resolveReqs     []pluginapi.SSHApprovalResolveRequest
	customHosts     []pluginapi.SSHHostView
	customSFTPEntry []pluginapi.SSHFileEntry
	customTransfers []pluginapi.SSHTransferView
	pickFilePath    string
	pickDirPath     string
	pickFileFn      func(pid string) (string, error)
	pickDirFn       func(pid string) (string, error)
	reportedErrors  []string
}

func newTermSessionHarness(t *testing.T, pluginID string, preTrust bool) (*termSessionHarness, string) {
	t.Helper()
	srv := startUITestSSHServer(t, "secret")
	dataDir := t.TempDir()
	svc, err := sshhost.NewService(sshhost.ServiceOptions{
		DataDir:     dataDir,
		DialTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("sshhost.NewService: %v", err)
	}
	t.Cleanup(func() { svc.Close() })

	hostRec, err := svc.Store().Upsert(sshhost.HostInput{
		Name:     "prod-1",
		Address:  srv.host,
		Port:     srv.port,
		User:     "ops",
		Password: "secret",
	})
	if err != nil {
		t.Fatalf("Upsert host: %v", err)
	}
	if preTrust {
		if err := svc.Store().TrustHostKey(srv.addr, srv.signer.PublicKey().Type(), srv.fp); err != nil {
			t.Fatalf("TrustHostKey: %v", err)
		}
	}

	h := &termSessionHarness{
		srv:     srv,
		svc:     svc,
		lease:   sshhost.Lease{PluginID: pluginID, InstanceGen: 1},
		rt:      newFakeRuntime(),
		palSig:  ui.NewSignal(makeNativeRichPalette(false)),
		fontSig: ui.NewSignal(float32(13)),
		wake:    make(chan struct{}, 256),
	}
	h.rt.rpcFn = h.handleRPC

	h.mgr = NewManager(ManagerConfig{
		Runtime: h.rt,
		OnError: func(pid string, err error) {
			h.mu.Lock()
			h.reportedErrors = append(h.reportedErrors, pid+":"+err.Error())
			h.mu.Unlock()
			h.notify()
		},
	})
	t.Cleanup(func() { h.mgr.Close() })

	RegisterTerminalNativeView(h.mgr, TerminalSurfaceDeps{
		AttachTerminal: h.attachTerminal,
		PickLocalFile: func(pid string) (string, error) {
			h.mu.Lock()
			fn := h.pickFileFn
			p := h.pickFilePath
			h.mu.Unlock()
			if fn != nil {
				return fn(pid)
			}
			if p != "" {
				_ = h.svc.AuthorizeLocalFile(pid, p)
			}
			return p, nil
		},
		PickLocalDir: func(pid string) (string, error) {
			h.mu.Lock()
			fn := h.pickDirFn
			p := h.pickDirPath
			h.mu.Unlock()
			if fn != nil {
				return fn(pid)
			}
			if p != "" {
				_ = h.svc.AuthorizeLocalDir(pid, p)
			}
			return p, nil
		},
		TerminalFont: func() (string, float32) {
			return "monospace", h.fontSig.Get()
		},
	})

	entries := []ExternalSlotEntry{{
		PluginID: pluginID, DisplayName: "Ops SSH", Generation: "gen-1",
		Slot: pluginapi.UISlotDecl{
			ID: "ssh-workspace", Kind: pluginapi.UISlotPage, Title: "SSH Terminal",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewTerminalSession,
		},
	}}
	h.adapter = NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   h.mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})
	return h, hostRec.ID
}

func (h *termSessionHarness) notify() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *termSessionHarness) attachTerminal(ctx context.Context, _ string, connID string) (*TerminalAttachment, error) {
	att, err := h.svc.AttachTerminal(ctx, h.lease, connID)
	if err != nil {
		return nil, err
	}
	spy := &spyTerminalConn{
		inner:    att.PTY,
		onRead:   h.notify,
		onResize: func(_, _ int) { h.notify() },
	}
	var detachOnce sync.Once
	wrapped := &TerminalAttachment{
		ConnectionID: att.ConnectionID,
		HostName:     att.Snapshot.Name,
		User:         att.Snapshot.User,
		Addr:         att.Snapshot.Addr,
		PTY:          spy,
		Done:         att.Done,
		OnDetach: func(fn func()) func() {
			return att.OnDetach(func() {
				fn()
				h.notify()
			})
		},
		Detach: func() {
			detachOnce.Do(func() {
				att.Detach()
				h.mu.Lock()
				h.detachCalls++
				h.mu.Unlock()
				h.notify()
			})
		},
	}
	h.mu.Lock()
	h.attachCalls++
	h.lastAtt = wrapped
	h.lastSpy = spy
	h.mu.Unlock()
	h.notify()
	return wrapped, nil
}

func (h *termSessionHarness) handleRPC(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
	defer h.notify()
	switch req.Method {
	case pluginapi.TerminalSessionRPCState:
		var in pluginapi.TerminalSessionStateRequest
		_ = json.Unmarshal(req.Args, &in)
		h.mu.Lock()
		h.stateCalls++
		hosts := h.customHosts
		transfers := h.customTransfers
		h.mu.Unlock()
		if len(hosts) == 0 {
			for _, rec := range h.svc.Store().ListPublic("", "") {
				hosts = append(hosts, pluginapi.SSHHostView{
					ID: rec.ID, Name: rec.Name, Address: rec.Address, Port: rec.Port,
					User: rec.User, HasPassword: rec.HasPassword,
				})
			}
		}
		limit := in.Limit
		if limit <= 0 || limit > pluginapi.MaxViewListLimit {
			limit = pluginapi.MaxViewListLimit
		}
		start := min(max(in.Offset, 0), len(hosts))
		end := min(start+limit, len(hosts))
		snaps, _ := h.svc.ListSessions(h.lease)
		sessions := make([]pluginapi.SSHConnectionRef, 0, len(snaps))
		active := ""
		for _, ss := range snaps {
			if ss.ConnectionID == in.ConnectionID {
				active = ss.ConnectionID
			}
			sessions = append(sessions, pluginapi.SSHConnectionRef{
				ConnectionID: ss.ConnectionID, HostID: ss.HostID, HostName: ss.Name,
				Addr: ss.Addr, User: ss.User, Connected: ss.Connected,
			})
		}
		if active == "" {
			for _, ss := range snaps {
				if ss.Connected {
					active = ss.ConnectionID
					break
				}
			}
		}
		if len(transfers) == 0 {
			for _, ts := range h.svc.ListTransfers(h.lease, "") {
				transfers = append(transfers, pluginapi.SSHTransferView{
					TransferID: ts.TransferID, ConnectionID: ts.ConnectionID, Direction: string(ts.Direction),
					LocalPath: ts.LocalPath, RemotePath: ts.RemotePath, BytesDone: ts.BytesDone,
					TotalBytes: ts.TotalBytes, State: string(ts.State), Error: ts.Error,
				})
			}
		}
		raw, _ := json.Marshal(pluginapi.TerminalSessionStateResponse{
			Hosts: hosts[start:end], TotalHosts: len(hosts),
			Sessions: sessions, ActiveConnectionID: active, Transfers: transfers, MetricsPaused: h.svc.MetricsPaused(),
		})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case pluginapi.TerminalSessionRPCConnect:
		var in pluginapi.SSHConnectRequest
		_ = json.Unmarshal(req.Args, &in)
		h.mu.Lock()
		h.connectCalls++
		h.mu.Unlock()
		sess, err := h.svc.Connect(context.Background(), h.lease, in.HostID, sshhost.ConnectOptions{Cols: in.Cols, Rows: in.Rows})
		if err != nil {
			var unknown *sshhost.HostKeyUnknownError
			if errors.As(err, &unknown) {
				raw, _ := json.Marshal(pluginapi.SSHConnectResponse{
					HostKeyUnknown: true, Addr: unknown.Addr, KeyType: unknown.KeyType, Fingerprint: unknown.Fingerprint,
				})
				return pluginapi.UIRPCResponse{Result: raw}, nil
			}
			return pluginapi.UIRPCResponse{}, err
		}
		ss := sess.Snapshot()
		raw, _ := json.Marshal(pluginapi.SSHConnectResponse{
			Session: pluginapi.SSHConnectionRef{
				ConnectionID: ss.ConnectionID, HostID: ss.HostID, HostName: ss.Name,
				Addr: ss.Addr, User: ss.User, Connected: ss.Connected,
			},
		})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case pluginapi.TerminalSessionRPCTrustHostKey:
		var in pluginapi.SSHTrustHostKeyRequest
		_ = json.Unmarshal(req.Args, &in)
		if err := h.svc.Store().TrustHostKey(in.Addr, in.KeyType, in.Fingerprint); err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"trusted":true}`)}, nil

	case pluginapi.TerminalSessionRPCDisconnect:
		var in pluginapi.SSHDisconnectRequest
		_ = json.Unmarshal(req.Args, &in)
		_ = h.svc.Disconnect(h.lease, in.ConnectionID)
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil

	case pluginapi.TerminalSessionRPCResolveApproval:
		var in pluginapi.SSHApprovalResolveRequest
		_ = json.Unmarshal(req.Args, &in)
		h.mu.Lock()
		h.resolveReqs = append(h.resolveReqs, in)
		h.mu.Unlock()
		_, err := h.svc.ResolveApprovalForLease(h.lease, in.ApprovalID, sshhost.ApprovalDecision{
			Approved: in.Approved, EditedCommand: in.EditedCommand, RejectReason: in.RejectReason,
		})
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"resolved":true}`)}, nil

	case pluginapi.TerminalSessionRPCSFTPList:
		var in pluginapi.SSHFileListRequest
		_ = json.Unmarshal(req.Args, &in)
		h.mu.Lock()
		h.sftpListCalls++
		custom := h.customSFTPEntry
		h.mu.Unlock()
		var items []pluginapi.SSHFileEntry
		dir := in.Path
		if dir == "" {
			dir = "/"
		}
		if len(custom) > 0 {
			items = custom
		} else {
			entries, err := h.svc.SFTPListDir(context.Background(), h.lease, in.ConnectionID, dir)
			if err != nil {
				return pluginapi.UIRPCResponse{}, err
			}
			for _, e := range entries {
				items = append(items, pluginapi.SSHFileEntry{
					Name: e.Name, Path: e.Path, Size: e.Size, IsDir: e.IsDir, Mode: e.Mode, ModTimeUnix: e.ModTime.Unix(),
				})
			}
		}
		limit := in.Limit
		if limit <= 0 || limit > pluginapi.MaxViewListLimit {
			limit = pluginapi.MaxViewListLimit
		}
		start := min(max(in.Offset, 0), len(items))
		end := min(start+limit, len(items))
		raw, _ := json.Marshal(pluginapi.SSHFileListResponse{
			Path: dir, Items: items[start:end], Total: len(items), HasMore: end < len(items),
		})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case pluginapi.TerminalSessionRPCSFTPUpload:
		var in pluginapi.SSHUploadRequest
		_ = json.Unmarshal(req.Args, &in)
		snap, err := h.svc.StartUpload(context.Background(), h.lease, in.ConnectionID, in.LocalPath, in.RemoteDir, func(ts sshhost.TransferSnapshot) {
			h.dispatchEvent(req.SurfaceID, "transfer", map[string]any{
				"transfer": pluginapi.SSHTransferView{
					TransferID: ts.TransferID, ConnectionID: ts.ConnectionID, Direction: string(ts.Direction),
					LocalPath: ts.LocalPath, RemotePath: ts.RemotePath, BytesDone: ts.BytesDone,
					TotalBytes: ts.TotalBytes, State: string(ts.State), Error: ts.Error,
				},
			})
			h.notify()
		})
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		raw, _ := json.Marshal(pluginapi.SSHTransferView{
			TransferID: snap.TransferID, ConnectionID: snap.ConnectionID, Direction: string(snap.Direction),
			LocalPath: snap.LocalPath, RemotePath: snap.RemotePath, BytesDone: snap.BytesDone,
			TotalBytes: snap.TotalBytes, State: string(snap.State), Error: snap.Error,
		})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case pluginapi.TerminalSessionRPCSFTPDownload:
		var in pluginapi.SSHDownloadRequest
		_ = json.Unmarshal(req.Args, &in)
		snap, err := h.svc.StartDownload(context.Background(), h.lease, in.ConnectionID, in.RemotePath, in.LocalDir, func(ts sshhost.TransferSnapshot) {
			h.dispatchEvent(req.SurfaceID, "transfer", map[string]any{
				"transfer": pluginapi.SSHTransferView{
					TransferID: ts.TransferID, ConnectionID: ts.ConnectionID, Direction: string(ts.Direction),
					LocalPath: ts.LocalPath, RemotePath: ts.RemotePath, BytesDone: ts.BytesDone,
					TotalBytes: ts.TotalBytes, State: string(ts.State), Error: ts.Error,
				},
			})
			h.notify()
		})
		if err != nil {
			return pluginapi.UIRPCResponse{}, err
		}
		raw, _ := json.Marshal(pluginapi.SSHTransferView{
			TransferID: snap.TransferID, ConnectionID: snap.ConnectionID, Direction: string(snap.Direction),
			LocalPath: snap.LocalPath, RemotePath: snap.RemotePath, BytesDone: snap.BytesDone,
			TotalBytes: snap.TotalBytes, State: string(snap.State), Error: snap.Error,
		})
		return pluginapi.UIRPCResponse{Result: raw}, nil

	case pluginapi.TerminalSessionRPCSFTPCancel:
		var in pluginapi.SSHCancelTransferRequest
		_ = json.Unmarshal(req.Args, &in)
		_ = h.svc.CancelTransfer(h.lease, in.TransferID)
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"cancelled":true}`)}, nil

	case pluginapi.TerminalSessionRPCVisibility:
		var in pluginapi.TerminalSessionVisibilityRequest
		_ = json.Unmarshal(req.Args, &in)
		h.mu.Lock()
		h.visEvents = append(h.visEvents, in)
		h.mu.Unlock()
		_ = h.svc.SetMetricsActive(h.lease, in.Visible && in.Focused, in.ConnectionID)
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil

	default:
		return pluginapi.UIRPCResponse{}, nil
	}
}

func (h *termSessionHarness) dispatchEvent(surfaceID, event string, payload any) bool {
	sid := surfaceID
	if sid == "" {
		sid = externalSlotKey(h.lease.PluginID, "ssh-workspace")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	instGen, mountSeq, _, err := h.mgr.WaitSurfaceIdentity(ctx, h.lease.PluginID, sid)
	if err != nil {
		return false
	}
	return h.mgr.DispatchNativeViewEvent(h.lease.PluginID, instGen, pluginapi.UIPublishBody{
		SurfaceID: sid,
		MountSeq:  mountSeq,
		Event:     event,
		Payload:   mustJSONRaw(payload),
	})
}

func (h *termSessionHarness) mountPage(t *testing.T, width, height float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		theme.Bind(h.palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			h.adapter.BuildRailPage(locales.Messages{}, externalSlotKey(h.lease.PluginID, "ssh-workspace"), width, height)
		})
	}, width, height)
	t.Cleanup(func() { tt.Close() })
	return tt
}

func TestRegisterTerminalNativeViewGenericAndZeroWebView(t *testing.T) {
	rt := newFakeRuntime()
	var webViewCalls atomic.Int64
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			webViewCalls.Add(1)
			return newFakeWebView(opts), nil
		},
	})
	defer mgr.Close()

	RegisterTerminalNativeView(mgr, TerminalSurfaceDeps{})

	for _, key := range []NativeViewKey{
		{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewTerminalSession},
		{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewTerminalSession},
		{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewTerminal},
		{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewTerminal},
	} {
		if _, ok := mgr.LookupNativeView(key); !ok {
			t.Fatalf("missing registered terminal native view %+v", key)
		}
	}

	entries := []ExternalSlotEntry{
		{
			PluginID: "com.thirdparty.ops-alpha", DisplayName: "Ops Alpha", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				ID: "main-term", Kind: pluginapi.UISlotPage, Title: "Alpha SSH",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewTerminalSession,
			},
		},
		{
			PluginID: "com.thirdparty.term-beta", DisplayName: "Term Beta", Generation: "g2",
			Slot: pluginapi.UISlotDecl{
				ID: "side-term", Kind: pluginapi.UISlotPanel, Title: "Beta Term",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewTerminal,
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildRailPage(locales.Messages{}, externalSlotKey("com.thirdparty.ops-alpha", "main-term"), 960, 420)
			adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
				Kind: externalSlotKey("com.thirdparty.term-beta", "side-term"), TabID: 1, Shown: true, PanelW: 480, PanelH: 300,
			})
		})
	}, 1024, 820)
	defer tt.Close()
	tt.Frame()
	tt.Frame()
	assertNativeNoReactiveIssues(t, tt)

	if webViewCalls.Load() != 0 {
		t.Fatalf("RegisterTerminalNativeView must instantiate 0 WebViews, got %d", webViewCalls.Load())
	}
	if !tt.HasText(locales.SshTermEmpty()) {
		t.Fatalf("expected empty terminal placeholder to render, texts=%q", tt.Texts())
	}
}

func TestNativeTerminalSessionTOFUAttachResizeAndThemeHotUpdate(t *testing.T) {
	h, _ := newTermSessionHarness(t, "com.acme.ssh-tofu", false)
	tt := h.mountPage(t, 1100, 680)

	waitNativeCond(t, tt, h.wake, func() bool { return tt.HasText("prod-1") }, "host list render")

	// 点击主机触发连接，首次未知指纹须弹出 TOFU 信任条。
	if err := tt.Click("prod-1 ops@" + h.srv.host); err != nil {
		t.Fatalf("click host row: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool { return tt.HasText(h.srv.fp) }, "TOFU fingerprint banner")

	// 点击信任后自动重连并直连 AttachTerminal。
	if err := tt.Click(locales.SshTofuTrust()); err != nil {
		t.Fatalf("click TOFU trust: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1 && h.lastSpy != nil
	}, "terminal attach after TOFU trust")

	// 等待服务端 shell 通道就绪并通过直连 PTY 校验输入回显。
	select {
	case <-h.srv.shellReady:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SSH shell ready")
	}

	h.mu.Lock()
	spy := h.lastSpy
	h.mu.Unlock()
	if _, err := spy.Write([]byte("ping-pty\n")); err != nil {
		t.Fatalf("write PTY: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool {
		return strings.Contains(spy.readSnapshot(), "echo:ping-pty")
	}, "PTY echo from loopback SSH server")

	// 缩放窗口尺寸，验证 terminal.View 驱动 PTY.Resize 并将 window-change 同步至远端 SSH 服务端。
	tt.Resize(1480, 920)
	var resized termSizeEvent
	waitNativeCond(t, tt, h.wake, func() bool {
		select {
		case ev := <-h.srv.windowChanges:
			if ev.cols > 0 && ev.rows > 0 {
				resized = ev
				return true
			}
		default:
		}
		return false
	}, "SSH window-change after tester.Resize")
	if resized.cols <= 0 || resized.rows <= 0 {
		t.Fatalf("invalid resized terminal dimensions: %+v", resized)
	}

	// 热切换深浅色主题与字号，确认不重建终端绑定且零响应式告警。
	h.palSig.Set(makeNativeRichPalette(true))
	tt.Frame()
	pMid := makeNativeRichPalette(true)
	pMid.DarkMix = 0.62
	h.palSig.Set(pMid)
	h.fontSig.Set(15)
	tt.Frame()
	tt.Frame()

	h.mu.Lock()
	attCount := h.attachCalls
	h.mu.Unlock()
	if attCount != 1 {
		t.Fatalf("theme/font hot update must not re-attach terminal, got attachCalls=%d", attCount)
	}
	assertNativeNoReactiveIssues(t, tt)
}

func TestNativeTerminalSessionEditableApprovalCard(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-approval", true)
	sess, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	connID := sess.Snapshot().ConnectionID

	tt := h.mountPage(t, 1180, 720)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1
	}, "initial session attach")

	// 发起受审批门禁保护的 ssh_run，随后经 ui.publish 推送到原生视图审批卡片。
	runDone := make(chan sshhost.RunCommandResult, 1)
	runErr := make(chan error, 1)
	go func() {
		res, rerr := h.svc.RunCommand(context.Background(), sshhost.RunCommandRequest{
			Lease:        h.lease,
			ConnectionID: connID,
			Command:      "echo original-cmd",
		})
		if rerr != nil {
			runErr <- rerr
			return
		}
		runDone <- res
	}()

	var pending sshhost.ApprovalRequest
	waitNativeCond(t, tt, h.wake, func() bool {
		list, _ := h.svc.PendingApprovals(h.lease)
		if len(list) > 0 {
			pending = list[0]
			return true
		}
		return false
	}, "pending approval creation")

	h.dispatchEvent("", "approvals", map[string]any{
		"approvals": []pluginapi.SSHApprovalView{{
			ApprovalID:   pending.ApprovalID,
			ConnectionID: connID,
			HostID:       pending.HostID,
			HostName:     pending.HostName,
			User:         pending.User,
			Addr:         pending.Addr,
			Fingerprint:  pending.Fingerprint,
			Command:      pending.ProposedCommand,
		}},
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText(locales.SshApprovalApprove())
	}, "approval banner render")

	// 在原生 TextInputBase 中聚焦、全选并改写命令文本，随后点击批准。
	if err := tt.Focus(locales.SshApprovalCommandLabel()); err != nil {
		t.Fatalf("focus approval command input: %v", err)
	}
	tt.Command("selectAll")
	tt.Type("echo edited-safe-cmd")
	tt.Frame()
	if err := tt.Click(locales.SshApprovalApprove()); err != nil {
		t.Fatalf("click approve: %v", err)
	}

	select {
	case rerr := <-runErr:
		t.Fatalf("RunCommand failed: %v", rerr)
	case res := <-runDone:
		if res.Status != "ok" || res.ExecutedCommand != "echo edited-safe-cmd" {
			t.Fatalf("unexpected RunCommand result: %+v", res)
		}
		if res.Output != "ran:echo edited-safe-cmd" {
			t.Fatalf("unexpected stdout: %q", res.Output)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for RunCommand after approval")
	}

	select {
	case cmd := <-h.srv.execCmds:
		if cmd != "echo edited-safe-cmd" {
			t.Fatalf("SSH server executed %q, want %q", cmd, "echo edited-safe-cmd")
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SSH exec command")
	}

	h.mu.Lock()
	if len(h.resolveReqs) != 1 || !h.resolveReqs[0].Approved || h.resolveReqs[0].EditedCommand != "echo edited-safe-cmd" {
		t.Fatalf("unexpected resolve_approval RPC payloads: %+v", h.resolveReqs)
	}
	h.mu.Unlock()

	waitNativeCond(t, tt, h.wake, func() bool {
		return !tt.HasText(locales.SshApprovalApprove())
	}, "approval banner dismissal")
	assertNativeNoReactiveIssues(t, tt)
}

func TestNativeTerminalSessionSFTPUploadDownloadAndCancel(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-sftp", true)
	if err := os.WriteFile(filepath.Join(h.srv.sftpRoot, "remote.txt"), []byte("hello-from-remote"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(h.srv.sftpRoot, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	uploadPath := filepath.Join(t.TempDir(), "upload.txt")
	if err := os.WriteFile(uploadPath, []byte("hello-from-local"), 0o644); err != nil {
		t.Fatal(err)
	}
	downloadDir := t.TempDir()
	h.mu.Lock()
	h.pickFilePath = uploadPath
	h.pickDirPath = downloadDir
	h.mu.Unlock()

	if _, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	tt := h.mountPage(t, 1200, 720)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1
	}, "session attach")

	// 打开 SFTP 抽屉并验证目录列表加载。
	if err := tt.Click(locales.SshTermSFTP()); err != nil {
		t.Fatalf("click SFTP toggle: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText("remote.txt") && tt.HasText("logs/")
	}, "SFTP directory listing")

	// 上传本地文件并验证远端落盘字节一致。
	if err := tt.Click(locales.SshSftpUpload()); err != nil {
		t.Fatalf("click upload: %v", err)
	}
	remoteUploaded := filepath.Join(h.srv.sftpRoot, "upload.txt")
	waitNativeCond(t, tt, h.wake, func() bool {
		b, err := os.ReadFile(remoteUploaded)
		return err == nil && string(b) == "hello-from-local"
	}, "SFTP upload completion")

	// 下载远端文件并验证本地授权目录字节一致。
	if err := tt.Click(locales.SshSftpDownload()); err != nil {
		t.Fatalf("click download: %v", err)
	}
	localDownloaded := filepath.Join(downloadDir, "remote.txt")
	waitNativeCond(t, tt, h.wake, func() bool {
		b, err := os.ReadFile(localDownloaded)
		return err == nil && string(b) == "hello-from-remote"
	}, "SFTP download completion")

	// 在途传输点击取消：通过无阻塞 channel 钩子卡住分块写入，触发取消并校验状态转 cancelled。
	bigPath := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte("A"), 256*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.pickFilePath = bigPath
	h.mu.Unlock()

	writeStarted := make(chan struct{})
	releaseWrite := make(chan struct{})
	var hookOnce sync.Once
	h.srv.setSFTPWriteHook(func(_ int64, _ int) {
		hookOnce.Do(func() {
			close(writeStarted)
			<-releaseWrite
		})
	})
	defer close(releaseWrite)

	if err := tt.Click(locales.SshSftpUpload()); err != nil {
		t.Fatalf("click big upload: %v", err)
	}
	select {
	case <-writeStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SFTP write hook")
	}

	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText(locales.CommonCancel())
	}, "in-flight transfer cancel button")
	if err := tt.Click(locales.CommonCancel()); err != nil {
		t.Fatalf("click cancel transfer: %v", err)
	}
	h.srv.setSFTPWriteHook(nil)
	waitNativeCond(t, tt, h.wake, func() bool {
		for _, xf := range h.svc.ListTransfers(h.lease, "") {
			if strings.HasSuffix(xf.RemotePath, "big.bin") && xf.State == sshhost.TransferCanceled {
				return true
			}
		}
		return false
	}, "transfer cancelled state")
	assertNativeNoReactiveIssues(t, tt)
}

func TestNativeTerminalSessionLeaseRevokeDetachAndReconnect(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-revoke", true)
	if _, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	tt := h.mountPage(t, 1100, 680)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1 && h.lastAtt != nil
	}, "initial attach before lease revoke")

	h.mu.Lock()
	att := h.lastAtt
	h.mu.Unlock()

	// 从后台 goroutine 撤销 Lease，验证经 c.Post 切回 UI 线程立即解绑终端并显示断线重连条。
	go h.svc.RevokeLease(h.lease)

	select {
	case <-att.Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("att.Done was not closed on RevokeLease")
	}

	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText(locales.SshHostReconnect())
	}, "disconnected bar with reconnect button")
	assertNativeNoReactiveIssues(t, tt)
}

func TestNativeTerminalSessionVisibilityHideShowAndUnmount(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-vis", true)
	if _, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	tt := ui.NewTester(func() {
		theme.Bind(h.palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			h.adapter.BuildRailPage(locales.Messages{}, externalSlotKey(h.lease.PluginID, "ssh-workspace"), 1100, 680)
		})
	}, 1100, 680)
	closed := false
	defer func() {
		if !closed {
			tt.Close()
		}
	}()

	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1 && len(h.visEvents) > 0 && h.visEvents[len(h.visEvents)-1].Visible
	}, "initial visible state and attach")

	h.mu.Lock()
	firstAtt := h.lastAtt
	firstSpy := h.lastSpy
	h.mu.Unlock()

	// 隐藏窗口：上报 Visible=false、暂停指标轮询并立即解绑直连 PTY。
	tt.SetWindowHidden(true)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		last := h.visEvents[len(h.visEvents)-1]
		return !last.Visible && !last.Focused && h.detachCalls >= 1
	}, "hidden visibility report and terminal detach")

	select {
	case <-firstAtt.Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("first attachment Done not closed on window hide")
	}
	if !h.svc.MetricsPaused() {
		t.Fatalf("expected sshhost metrics paused when window hidden")
	}

	// 推送 MetricsPaused=true，验证指标栏显示暂停状态。
	h.dispatchEvent("", "metrics", map[string]any{"metricsPaused": true})
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText(locales.SshMetricsPaused())
	}, "metrics paused indicator")

	// 恢复窗口可见：上报 Visible=true、恢复指标并重新附着直连 PTY。
	tt.SetWindowHidden(false)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		last := h.visEvents[len(h.visEvents)-1]
		return last.Visible && h.attachCalls == 2 && h.lastAtt != firstAtt
	}, "visible restore and terminal re-attach")
	if h.svc.MetricsPaused() {
		t.Fatalf("expected sshhost metrics resumed when window visible")
	}

	h.mu.Lock()
	secondAtt := h.lastAtt
	secondSpy := h.lastSpy
	visBeforeUnmount := len(h.visEvents)
	h.mu.Unlock()

	// 验证恢复可见重附着后底层 SSH PTY 仍保活、无抢读协程且可正常输入回显。
	if _, err := secondSpy.Write([]byte("after-show\n")); err != nil {
		t.Fatalf("write PTY after visibility restore: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool {
		return strings.Contains(firstSpy.readSnapshot(), "echo:after-show")
	}, "PTY echo after visibility restore")
	assertNativeNoReactiveIssues(t, tt)

	// 卸载视图：验证立即解绑当前终端并异步补发不可见状态。
	tt.Close()
	closed = true

	select {
	case <-secondAtt.Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("second attachment Done not closed on unmount")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		done := len(h.visEvents) > visBeforeUnmount && !h.visEvents[len(h.visEvents)-1].Visible
		h.mu.Unlock()
		if done {
			return
		}
		select {
		case <-h.wake:
		default:
			runtime.Gosched()
		}
	}
	t.Fatalf("timed out waiting for unmount visibility(false) report")
}

func TestNativeTerminalSessionScaleAndHighFreqPTYPerf(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-perf", true)

	// 注入 1,000 台主机与 1,000 条 SFTP 目录项，验证分页拉取与虚拟列表开销。
	hosts := make([]pluginapi.SSHHostView, 1000)
	for i := range hosts {
		hosts[i] = pluginapi.SSHHostView{
			ID: fmt.Sprintf("host-%04d", i), Name: fmt.Sprintf("node-%04d", i),
			Address: fmt.Sprintf("10.0.%d.%d", i/250, i%250+1), Port: 22, User: "ops", HasPassword: true,
		}
	}
	entries := make([]pluginapi.SSHFileEntry, 1000)
	for i := range entries {
		entries[i] = pluginapi.SSHFileEntry{
			Name: fmt.Sprintf("artifact_%04d.log", i), Path: fmt.Sprintf("/var/log/artifact_%04d.log", i),
			Size: uint64(1024 + i), IsDir: false,
		}
	}
	h.mu.Lock()
	h.customHosts = hosts
	h.customSFTPEntry = entries
	h.mu.Unlock()

	if _, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 120, Rows: 36}); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	tt := h.mountPage(t, 1280, 760)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		attOK := h.attachCalls == 1 && h.lastSpy != nil
		h.mu.Unlock()
		return attOK && tt.HasText("node-0000")
	}, "1000 hosts pagination and terminal attach")

	// 打开 SFTP 抽屉加载全部 1,000 条文件项（5 页 x 200）。
	if err := tt.Click(locales.SshTermSFTP()); err != nil {
		t.Fatalf("open SFTP drawer: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText("artifact_0000.log")
	}, "1000 SFTP entries pagination")

	select {
	case <-h.srv.shellReady:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SSH shell ready")
	}

	h.mu.Lock()
	spy := h.lastSpy
	h.mu.Unlock()

	// 记录高频 PTY 输出前堆占用，随后连续推送 1,000 条带序号字节流并同步采样 120 帧耗时。
	runtime.GC()
	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	const burstCount = 1000
	var expected bytes.Buffer
	chunks := make([][]byte, burstCount)
	for i := range burstCount {
		line := fmt.Sprintf("[SEQ:%04d] high-freq-pty-stream-payload-0123456789abcdef\r\n", i)
		chunks[i] = []byte(line)
		expected.WriteString(line)
	}

	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		for _, c := range chunks {
			h.srv.shellPush <- c
		}
	}()

	// 预热帧排除首帧字体/缓存初始化抖动。
	for range 10 {
		tt.Frame()
	}

	const frameCount = 120
	samples := make([]time.Duration, 0, frameCount)
	for range frameCount {
		start := time.Now()
		tt.Frame()
		samples = append(samples, time.Since(start))
	}

	select {
	case <-streamDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out pushing high-frequency PTY stream")
	}

	// 验证严格字节顺序与零丢字节。
	wantStr := expected.String()
	waitNativeCond(t, tt, h.wake, func() bool {
		return len(spy.readSnapshot()) >= len(wantStr)
	}, "complete high-frequency PTY stream arrival")
	if got := spy.readSnapshot(); got != wantStr {
		t.Fatalf("PTY stream mismatch: gotLen=%d wantLen=%d", len(got), len(wantStr))
	}

	runtime.GC()
	runtime.ReadMemStats(&memAfter)
	var heapDeltaMB float64
	if memAfter.HeapAlloc > memBefore.HeapAlloc {
		heapDeltaMB = float64(memAfter.HeapAlloc-memBefore.HeapAlloc) / (1024 * 1024)
	}

	p50, p95, maxDur := nativeP95(samples)
	t.Logf("terminal_session scale perf (1000 hosts + 1000 sftp + %d PTY bursts): p50=%v p95=%v max=%v heapDelta=%.2fMB",
		burstCount, p50, p95, maxDur, heapDeltaMB)

	if p95 > 8330*time.Microsecond {
		t.Fatalf("120fps frame budget exceeded: p95=%v > 8.33ms (p50=%v max=%v)", p95, p50, maxDur)
	}
	if heapDeltaMB > 64 {
		t.Fatalf("unbounded heap growth during sustained PTY stream: %.2fMB > 64MB", heapDeltaMB)
	}
	assertNativeNoReactiveIssues(t, tt)
}

func TestNativeTerminalSessionOpsSSHPublishEventsAndStaleSessionCleanup(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-events", true)
	if err := os.WriteFile(filepath.Join(h.srv.sftpRoot, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := h.mountPage(t, 1200, 720)
	waitNativeCond(t, tt, h.wake, func() bool { return tt.HasText("prod-1") }, "initial host render")

	// 1. eventConnected：带 session（含 addr+fingerprint）与 activeConnectionId，不得误弹 TOFU，须直接附着终端。
	sess1, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("Connect 1: %v", err)
	}
	snap1 := sess1.Snapshot()
	h.dispatchEvent("", "terminal_session.connected", map[string]any{
		"activeConnectionId": snap1.ConnectionID,
		"session": pluginapi.SSHConnectionRef{
			ConnectionID: snap1.ConnectionID, HostID: snap1.HostID, HostName: snap1.Name,
			Addr: snap1.Addr, User: snap1.User, Fingerprint: snap1.Fingerprint, Connected: true,
		},
		"refresh": true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1 && h.lastAtt != nil && h.lastAtt.ConnectionID == snap1.ConnectionID
	}, "eventConnected attach")
	if tt.HasText(locales.SshTofuTrust()) {
		t.Fatalf("eventConnected must not trigger TOFU banner, texts=%q", tt.Texts())
	}

	// 2. eventHostKeyUnknown：嵌套 hostKeyUnknown 弹出 TOFU 横幅；eventHostKeyTrusted（clearTofu）立即清除且不重弹。
	h.dispatchEvent("", "terminal_session.host_key_unknown", map[string]any{
		"hostKeyUnknown": pluginapi.SSHTrustHostKeyRequest{
			HostID: hostID, Addr: h.srv.addr, KeyType: "ssh-ed25519", Fingerprint: "SHA256:test-tofu-fp",
		},
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText("SHA256:test-tofu-fp") && tt.HasText(locales.SshTofuTrust())
	}, "eventHostKeyUnknown TOFU banner")

	h.mu.Lock()
	stateBeforeTrust := h.stateCalls
	h.mu.Unlock()
	h.dispatchEvent("", "terminal_session.host_key_trusted", map[string]any{
		"clearTofu": true,
		"refresh":   true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		refreshed := h.stateCalls > stateBeforeTrust
		h.mu.Unlock()
		return refreshed && !tt.HasText("SHA256:test-tofu-fp") && !tt.HasText(locales.SshTofuTrust())
	}, "eventHostKeyTrusted clear TOFU and refresh")

	// 3. eventHostRemoved：带 hostId 与 refresh=true，只刷新状态，绝不反向触发 connectHost。
	h.mu.Lock()
	connectsBeforeRemove := h.connectCalls
	stateBeforeRemove := h.stateCalls
	h.mu.Unlock()
	h.dispatchEvent("", "terminal_session.host_removed", map[string]any{
		"hostId":  "deleted-host-999",
		"refresh": true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.stateCalls > stateBeforeRemove
	}, "eventHostRemoved state refresh")
	h.mu.Lock()
	if h.connectCalls != connectsBeforeRemove {
		t.Fatalf("eventHostRemoved must not call connect RPC, got delta=%d", h.connectCalls-connectsBeforeRemove)
	}
	h.mu.Unlock()

	// 4. eventFocusSession：切至第二条会话，直接切换附着不重复 connect。
	sess2, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("Connect 2: %v", err)
	}
	snap2 := sess2.Snapshot()
	h.dispatchEvent("", "terminal_session.focus_session", map[string]any{
		"activeConnectionId": snap2.ConnectionID,
		"refresh":            true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 2 && h.lastAtt != nil && h.lastAtt.ConnectionID == snap2.ConnectionID
	}, "eventFocusSession switch attach")
	h.mu.Lock()
	if h.connectCalls != connectsBeforeRemove {
		t.Fatalf("eventFocusSession must not issue duplicate connect RPC, got delta=%d", h.connectCalls-connectsBeforeRemove)
	}
	h.mu.Unlock()

	// 5. eventTransferUpdated / eventTransferCanceled / eventSFTPChanged：打开 SFTP 抽屉验证传输upsert与目录重拉。
	if err := tt.Click(locales.SshTermSFTP()); err != nil {
		t.Fatalf("open SFTP drawer: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool { return tt.HasText("a.txt") }, "SFTP initial listing")

	pubTransfer := pluginapi.SSHTransferView{
		TransferID: "xf-pub-1", ConnectionID: snap2.ConnectionID, Direction: "upload",
		RemotePath: "/pub.bin", LocalPath: "/tmp/pub.bin", BytesDone: 512, TotalBytes: 1024, State: "running",
	}
	h.mu.Lock()
	h.customTransfers = []pluginapi.SSHTransferView{pubTransfer}
	h.mu.Unlock()
	h.dispatchEvent("", "terminal_session.transfer_updated", map[string]any{
		"transfer": pubTransfer,
		"refresh":  true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText("pub.bin")
	}, "eventTransferUpdated row render")

	h.mu.Lock()
	sftpBeforeChange := h.sftpListCalls
	stateBeforeCancel := h.stateCalls
	h.mu.Unlock()
	if err := os.WriteFile(filepath.Join(h.srv.sftpRoot, "renamed.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.dispatchEvent("", "terminal_session.sftp_changed", map[string]any{
		"connectionId": snap2.ConnectionID,
		"sftpRefresh":  true,
		"refresh":      true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		reloaded := h.sftpListCalls > sftpBeforeChange
		h.mu.Unlock()
		return reloaded && tt.HasText("renamed.txt")
	}, "eventSFTPChanged directory reload")

	h.dispatchEvent("", "terminal_session.transfer_cancelled", map[string]any{
		"transferId": "xf-pub-1",
		"refresh":    true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.stateCalls > stateBeforeCancel
	}, "eventTransferCanceled refresh")

	// 6. eventDisconnected + 全会话断开后 loadState 清空过期 ActiveConnectionID，恢复空态占位并释放读泵。
	_ = h.svc.Disconnect(h.lease, snap1.ConnectionID)
	_ = h.svc.Disconnect(h.lease, snap2.ConnectionID)
	h.dispatchEvent("", "terminal_session.disconnected", map[string]any{
		"disconnectedConnectionId": snap2.ConnectionID,
		"refresh":                  true,
	})
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText(locales.SshTermEmpty())
	}, "stale ActiveConnectionID cleared to empty placeholder")
	assertNativeNoReactiveIssues(t, tt)
}

func TestNativeTerminalSessionUnmountRemountZeroByteLossAndZeroLeak(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-remount", true)
	sess, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	connID := sess.Snapshot().ConnectionID

	// 首次挂载并通过直连 PTY 验证回显。
	tt1 := ui.NewTester(func() {
		theme.Bind(h.palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			h.adapter.BuildRailPage(locales.Messages{}, externalSlotKey(h.lease.PluginID, "ssh-workspace"), 1100, 680)
		})
	}, 1100, 680)
	waitNativeCond(t, tt1, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1 && h.lastSpy != nil && h.lastAtt != nil
	}, "first mount attach")

	select {
	case <-h.srv.shellReady:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for SSH shell ready")
	}

	h.mu.Lock()
	firstAtt := h.lastAtt
	firstSpy := h.lastSpy
	h.mu.Unlock()

	if _, err := firstSpy.Write([]byte("before-unmount\n")); err != nil {
		t.Fatalf("write before unmount: %v", err)
	}
	waitNativeCond(t, tt1, h.wake, func() bool {
		return strings.Contains(firstSpy.readSnapshot(), "echo:before-unmount")
	}, "echo before unmount")

	// 取出当前受管读泵句柄，用于后续校验跨重挂载复用唯一实例且最终零泄漏退出。
	key := termRelayKey{pluginID: h.lease.PluginID, connID: connID}
	h.mgr.mu.RLock()
	relayBefore := h.mgr.st.termRelays[key]
	h.mgr.mu.RUnlock()
	if relayBefore == nil {
		t.Fatalf("expected managed ptyRelay registered in Manager.st.termRelays")
	}

	// 卸载第一个视图：att1.Done 须立即关闭，但底层 SSH PTY 保持存活。
	tt1.Close()
	select {
	case <-firstAtt.Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("first attachment Done not closed on unmount")
	}

	// 在视图卸载空窗期间由远端 SSH 服务端持续推送 20 条带序号输出，验证保序零丢字节。
	var unmountedExpected strings.Builder
	for i := range 20 {
		msg := fmt.Sprintf("[UNMOUNTED:%02d]\r\n", i)
		unmountedExpected.WriteString(msg)
		h.srv.shellPush <- []byte(msg)
	}

	// 在同一 Manager 上重挂载第二个视图：必须复用同一个 ptyRelay，绝不启动第二条抢读协程。
	tt2 := h.mountPage(t, 1100, 680)
	waitNativeCond(t, tt2, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 2 && h.lastSpy != firstSpy && h.lastAtt != firstAtt
	}, "second mount re-attach")

	h.mgr.mu.RLock()
	relayAfter := h.mgr.st.termRelays[key]
	relayCount := len(h.mgr.st.termRelays)
	h.mgr.mu.RUnlock()
	if relayAfter != relayBefore || relayCount != 1 {
		t.Fatalf("remount must reuse single managed ptyRelay, same=%v count=%d", relayAfter == relayBefore, relayCount)
	}

	h.mu.Lock()
	secondAtt := h.lastAtt
	secondSpy := h.lastSpy
	h.mu.Unlock()

	if _, err := secondSpy.Write([]byte("after-remount\n")); err != nil {
		t.Fatalf("write after remount: %v", err)
	}
	waitNativeCond(t, tt2, h.wake, func() bool {
		snap := firstSpy.readSnapshot()
		return strings.Contains(snap, unmountedExpected.String()) && strings.Contains(snap, "echo:after-remount")
	}, "all unmounted and post-remount bytes preserved in order")

	// secondSpy 不得有任何并发读字节（证明仅存在一条底层读泵，绝无双协程抢读）。
	if gotSecond := secondSpy.readSnapshot(); gotSecond != "" {
		t.Fatalf("expected 0 competing reads on secondSpy, got %q", gotSecond)
	}
	assertNativeNoReactiveIssues(t, tt2)

	// 撤销租约：确认受管读泵协程立即退出且 Manager.st.termRelays 彻底清空（零协程泄漏）。
	go h.svc.RevokeLease(h.lease)
	select {
	case <-secondAtt.Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("second attachment Done not closed on RevokeLease")
	}
	select {
	case <-relayBefore.exited:
	case <-time.After(3 * time.Second):
		t.Fatalf("managed ptyRelay goroutine did not exit after RevokeLease")
	}
	waitNativeCond(t, tt2, h.wake, func() bool {
		h.mgr.mu.RLock()
		defer h.mgr.mu.RUnlock()
		return len(h.mgr.st.termRelays) == 0
	}, "termRelays map emptied on revoke")
}

func TestNativeTerminalSessionStartTransferAsyncPickAndErrorReporting(t *testing.T) {
	h, hostID := newTermSessionHarness(t, "com.acme.ssh-async-pick", true)
	if err := os.WriteFile(filepath.Join(h.srv.sftpRoot, "sample.txt"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Connect(context.Background(), h.lease, hostID, sshhost.ConnectOptions{Cols: 100, Rows: 30}); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	uploadStarted := make(chan struct{}, 1)
	uploadRelease := make(chan struct{})
	downloadStarted := make(chan struct{}, 1)
	downloadRelease := make(chan struct{})

	h.mu.Lock()
	h.pickFileFn = func(string) (string, error) {
		uploadStarted <- struct{}{}
		<-uploadRelease
		return "", errors.New("symlink upload rejected")
	}
	h.pickDirFn = func(string) (string, error) {
		downloadStarted <- struct{}{}
		<-downloadRelease
		return "", errors.New("directory picker failed")
	}
	h.mu.Unlock()

	tt := h.mountPage(t, 1200, 720)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attachCalls == 1
	}, "session attach")

	if err := tt.Click(locales.SshTermSFTP()); err != nil {
		t.Fatalf("click SFTP toggle: %v", err)
	}
	waitNativeCond(t, tt, h.wake, func() bool {
		return tt.HasText("sample.txt")
	}, "SFTP listing loaded")

	// 1. 点击上传按钮必须立即返回，绝不在 UI 主线程 OnClick 内阻塞等待文件选择器；选择器返回错误须经 OnError 上报。
	if err := tt.Click(locales.SshSftpUpload()); err != nil {
		t.Fatalf("click upload: %v", err)
	}
	select {
	case <-uploadStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("expected PickLocalFile to start asynchronously on background goroutine")
	}
	close(uploadRelease)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return slices.Contains(h.reportedErrors, h.lease.PluginID+":symlink upload rejected")
	}, "upload pick error reported via OnError")

	// 2. 点击下载按钮同样异步弹出目录选择器，并在选择器失败时上报错误而非静默吞错。
	if err := tt.Click(locales.SshSftpDownload()); err != nil {
		t.Fatalf("click download: %v", err)
	}
	select {
	case <-downloadStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("expected PickLocalDir to start asynchronously on background goroutine")
	}
	close(downloadRelease)
	waitNativeCond(t, tt, h.wake, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return slices.Contains(h.reportedErrors, h.lease.PluginID+":directory picker failed")
	}, "download pick error reported via OnError")
	assertNativeNoReactiveIssues(t, tt)
}
