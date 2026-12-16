// portability_ssh_test.go 验证 ops/ssh 在仓库外独立 Go 1.22.0 模块零源码改写编译后，
// 跑通进程内内置 v1.0.0、官方 Ed25519 签名 v1.1.0 真实禁网 OS 沙箱（AllowNetwork=false）接替与租约回收、
// 第三方未授权密钥伪造 v2.0.0 拒载及卸载市场包无损回落内置 v1.0.0 的完整 SSH/PTY/审批/SFTP 双路径闭环。
package pluginruntime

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
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"golang.org/x/crypto/ssh"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	portableSSHOfficialKeyID   = "plume-official-ssh-k1"
	portableSSHThirdPartyKeyID = "third-party-ssh-k1"
	portableSpoofSSHID         = "plume.spoof-ssh"
	sshSidebarSlotID           = opsssh.SidebarSlotID
	sshSettingsSlotID          = "settings"

	// portabilityTestSSHPassword 仅用于本地回环测试 SSH 服务端认证与脱敏断言，绝非真实凭据。
	portabilityTestSSHPassword = "PlumePortabilityDummySSHPass!9876"
)

type sshLaunchRecord struct {
	PluginID   string
	Generation string
	PID        int
}

type sshObservingSandboxLauncher struct {
	base     *e2eTrackedLauncher
	mu       sync.Mutex
	launches []sshLaunchRecord
}

func newSSHObservingSandboxLauncher(t *testing.T) *sshObservingSandboxLauncher {
	t.Helper()
	return &sshObservingSandboxLauncher{
		base: newRealSandboxLauncher(t),
	}
}

func (l *sshObservingSandboxLauncher) Available() bool {
	return l.base.Available()
}

func (l *sshObservingSandboxLauncher) Launch(
	ctx context.Context,
	img pluginhost.VerifiedImage,
	policy pluginhost.LaunchPolicy,
) (pluginhost.Child, error) {
	ch, err := l.base.Launch(ctx, img, policy)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.launches = append(l.launches, sshLaunchRecord{
		PluginID:   img.PluginID,
		Generation: img.Generation,
		PID:        ch.PID(),
	})
	l.mu.Unlock()
	return ch, nil
}

func (l *sshObservingSandboxLauncher) launchesFor(pluginID string) []sshLaunchRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []sshLaunchRecord
	for _, rec := range l.launches {
		if rec.PluginID == pluginID {
			out = append(out, rec)
		}
	}
	return out
}

func (l *sshObservingSandboxLauncher) assertZeroResidual(t *testing.T) {
	t.Helper()
	l.base.assertZeroResidual(t)
}

type portabilityCanaryListener struct {
	addr     string
	host     string
	port     int
	ln       net.Listener
	accepted atomic.Int64
}

func startPortabilityCanaryListener(t *testing.T) *portabilityCanaryListener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	e2eMust(t, err, "listen canary tcp port")
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	e2eMust(t, err, "split canary addr")
	port, err := strconv.Atoi(portStr)
	e2eMust(t, err, "parse canary port")

	c := &portabilityCanaryListener{
		addr: ln.Addr().String(),
		host: host,
		port: port,
		ln:   ln,
	}
	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			c.accepted.Add(1)
			_ = conn.Close() // 探针端口仅记录非法直连次数并立即关闭连接
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return c
}

func (c *portabilityCanaryListener) acceptedCount() int64 {
	return c.accepted.Load()
}

type portabilitySSHServer struct {
	addr     string
	host     string
	port     int
	signer   ssh.Signer
	fp       string
	keyType  string
	ln       net.Listener
	sftpRoot string

	accepted atomic.Int64

	mu            sync.Mutex
	activeConns   map[net.Conn]struct{}
	resized       chan [2]int
	execCmds      chan string
	execHandler   func(cmd string, abort <-chan struct{}) (string, int)
	sftpWriteHook func(offset int64, n int)
	sftpReadHook  func(offset int64, n int)
}

func startPortabilitySSHServer(t *testing.T, password string) *portabilitySSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	e2eMust(t, err, "generate loopback ssh host key")
	signer, err := ssh.NewSignerFromKey(priv)
	e2eMust(t, err, "create ssh signer")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	e2eMust(t, err, "listen loopback ssh server")
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	e2eMust(t, err, "split loopback ssh addr")
	port, err := strconv.Atoi(portStr)
	e2eMust(t, err, "parse loopback ssh port")

	srv := &portabilitySSHServer{
		addr:        ln.Addr().String(),
		host:        host,
		port:        port,
		signer:      signer,
		fp:          ssh.FingerprintSHA256(signer.PublicKey()),
		keyType:     signer.PublicKey().Type(),
		ln:          ln,
		sftpRoot:    e2eEvalDir(t.TempDir()),
		activeConns: make(map[net.Conn]struct{}),
		resized:     make(chan [2]int, 32),
		execCmds:    make(chan string, 32),
	}
	passCheck := func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if string(pass) == password {
			return &ssh.Permissions{}, nil
		}
		return nil, errors.New("invalid password")
	}
	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			// 在 Accept 返回后立即递增计数，确保任意完成握手的建连都能稳定观测到精确 TCP 连接数。
			srv.accepted.Add(1)
			go srv.handleConn(conn, passCheck)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		srv.dropActiveConns()
	})
	return srv
}

func (s *portabilitySSHServer) acceptedCount() int64 {
	return s.accepted.Load()
}

func (s *portabilitySSHServer) activeConnCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.activeConns)
}

func (s *portabilitySSHServer) setExecHandler(fn func(cmd string, abort <-chan struct{}) (string, int)) {
	s.mu.Lock()
	s.execHandler = fn
	s.mu.Unlock()
}

func (s *portabilitySSHServer) setSFTPHooks(onWrite, onRead func(offset int64, n int)) {
	s.mu.Lock()
	s.sftpWriteHook = onWrite
	s.sftpReadHook = onRead
	s.mu.Unlock()
}

func (s *portabilitySSHServer) dropActiveConns() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.activeConns))
	for c := range s.activeConns {
		conns = append(conns, c)
	}
	s.activeConns = make(map[net.Conn]struct{})
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close() // 测试清理阶段尽力关闭所有残余回环连接
	}
}

func (s *portabilitySSHServer) handleConn(raw net.Conn, passCheck func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error)) {
	s.mu.Lock()
	signer := s.signer
	s.activeConns[raw] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.activeConns, raw)
		s.mu.Unlock()
	}()

	cfg := &ssh.ServerConfig{PasswordCallback: passCheck}
	cfg.AddHostKey(signer)
	sc, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		_ = raw.Close() // 握手未通过（含 TOFU 首次拒连）时立即关闭底层 TCP 套接字
		return
	}
	defer func() { _ = sc.Close() }()
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		ch, requests, aerr := newChan.Accept()
		if aerr != nil {
			continue
		}
		go s.handleSession(ch, requests)
	}
}

func (s *portabilitySSHServer) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	abortCh := make(chan struct{})
	var abortOnce sync.Once
	closeAbort := func() {
		abortOnce.Do(func() { close(abortCh) })
	}
	defer closeAbort()

	for req := range reqs {
		switch req.Type {
		case "pty-req":
			_ = req.Reply(true, nil)
		case "window-change":
			if len(req.Payload) >= 8 {
				cols := int(binary.BigEndian.Uint32(req.Payload[0:4]))
				rows := int(binary.BigEndian.Uint32(req.Payload[4:8]))
				select {
				case s.resized <- [2]int{cols, rows}:
				default:
				}
			}
			_ = req.Reply(true, nil)
		case "shell":
			_ = req.Reply(true, nil)
			go func() {
				buf := make([]byte, 512)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						_, _ = ch.Write([]byte("echo:" + string(buf[:n])))
					}
					if err != nil {
						return
					}
				}
			}()
		case "signal":
			closeAbort()
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "exec":
			var p struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &p)
			select {
			case s.execCmds <- p.Command:
			default:
			}
			_ = req.Reply(true, nil)
			s.mu.Lock()
			handler := s.execHandler
			s.mu.Unlock()
			go func(cmd string) {
				out, code := "ran:"+cmd, 0
				if handler != nil {
					out, code = handler(cmd, abortCh)
				}
				_, _ = ch.Write([]byte(out))
				var status [4]byte
				binary.BigEndian.PutUint32(status[:], uint32(code))
				_, _ = ch.SendRequest("exit-status", false, status[:])
				_ = ch.Close()
			}(p.Command)
		case "subsystem":
			var p struct{ Name string }
			_ = ssh.Unmarshal(req.Payload, &p)
			if p.Name == "sftp" {
				_ = req.Reply(true, nil)
				s.serveMiniSFTP(ch)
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

func (s *portabilitySSHServer) serveMiniSFTP(rw io.ReadWriteCloser) {
	defer func() { _ = rw.Close() }()
	const (
		fxpInit     byte   = 1
		fxpVersion  byte   = 2
		fxpOpen     byte   = 3
		fxpClose    byte   = 4
		fxpRead     byte   = 5
		fxpWrite    byte   = 6
		fxpOpendir  byte   = 11
		fxpReaddir  byte   = 12
		fxpRemove   byte   = 13
		fxpRmdir    byte   = 15
		fxpRealpath byte   = 16
		fxpStat     byte   = 17
		fxpRename   byte   = 18
		fxpStatus   byte   = 101
		fxpHandle   byte   = 102
		fxpData     byte   = 103
		fxpName     byte   = 104
		fxpAttrs    byte   = 105
		fxOK        uint32 = 0
		fxEOF       uint32 = 1
		fxNoSuch    uint32 = 2
		fxFailure   uint32 = 4
		fxfWrite    uint32 = 0x02
		attrSize    uint32 = 0x01
		attrPerms   uint32 = 0x04
	)

	appendStr := func(dst []byte, v string) []byte {
		dst = binary.BigEndian.AppendUint32(dst, uint32(len(v)))
		return append(dst, v...)
	}
	appendBytes := func(dst, v []byte) []byte {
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

	handles := make(map[string]any)
	dirDone := make(map[string]bool)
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
			mode := uint32(0o100644)
			if info.IsDir() {
				mode = 0o040755
			}
			var b []byte
			b = append(b, fxpAttrs)
			b = binary.BigEndian.AppendUint32(b, id)
			b = binary.BigEndian.AppendUint32(b, attrSize|attrPerms)
			b = binary.BigEndian.AppendUint64(b, uint64(info.Size()))
			b = binary.BigEndian.AppendUint32(b, mode)
			sendPkt(b)
		case fxpOpen:
			pB, off := readBytes(body, 0)
			flags := binary.BigEndian.Uint32(body[off : off+4])
			osFlags := os.O_RDONLY
			if flags&fxfWrite != 0 {
				osFlags = os.O_RDWR | os.O_CREATE | os.O_TRUNC
			}
			f, err := os.OpenFile(resolve(string(pB)), osFlags, 0o644)
			if err != nil {
				sendStatus(id, fxFailure, err.Error())
				continue
			}
			h := strconv.Itoa(nextH)
			nextH++
			handles[h] = f
			var b []byte
			b = append(b, fxpHandle)
			b = binary.BigEndian.AppendUint32(b, id)
			b = appendStr(b, h)
			sendPkt(b)
		case fxpWrite:
			hB, off := readBytes(body, 0)
			fileOff := int64(binary.BigEndian.Uint64(body[off : off+8]))
			data, _ := readBytes(body, off+8)
			s.mu.Lock()
			hook := s.sftpWriteHook
			s.mu.Unlock()
			if hook != nil {
				hook(fileOff, len(data))
			}
			f, ok := handles[string(hB)].(*os.File)
			if !ok {
				sendStatus(id, fxFailure, "invalid handle")
				continue
			}
			if _, err := f.WriteAt(data, fileOff); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		case fxpRead:
			hB, off := readBytes(body, 0)
			fileOff := int64(binary.BigEndian.Uint64(body[off : off+8]))
			want := int(binary.BigEndian.Uint32(body[off+8 : off+12]))
			s.mu.Lock()
			hook := s.sftpReadHook
			s.mu.Unlock()
			if hook != nil {
				hook(fileOff, want)
			}
			f, ok := handles[string(hB)].(*os.File)
			if !ok {
				sendStatus(id, fxFailure, "invalid handle")
				continue
			}
			buf := make([]byte, want)
			n, err := f.ReadAt(buf, fileOff)
			if n == 0 && errors.Is(err, io.EOF) {
				sendStatus(id, fxEOF, "eof")
				continue
			}
			var b []byte
			b = append(b, fxpData)
			b = binary.BigEndian.AppendUint32(b, id)
			b = appendBytes(b, buf[:n])
			sendPkt(b)
		case fxpOpendir:
			pB, _ := readBytes(body, 0)
			h := strconv.Itoa(nextH)
			nextH++
			handles[h] = resolve(string(pB))
			var b []byte
			b = append(b, fxpHandle)
			b = binary.BigEndian.AppendUint32(b, id)
			b = appendStr(b, h)
			sendPkt(b)
		case fxpReaddir:
			hB, _ := readBytes(body, 0)
			hk := string(hB)
			if dirDone[hk] {
				sendStatus(id, fxEOF, "eof")
				continue
			}
			dirDone[hk] = true
			dirPath, ok := handles[hk].(string)
			if !ok {
				sendStatus(id, fxFailure, "invalid dir handle")
				continue
			}
			ents, err := os.ReadDir(dirPath)
			if err != nil {
				sendStatus(id, fxFailure, err.Error())
				continue
			}
			var b []byte
			b = append(b, fxpName)
			b = binary.BigEndian.AppendUint32(b, id)
			b = binary.BigEndian.AppendUint32(b, uint32(len(ents)))
			for _, e := range ents {
				info, _ := e.Info()
				mode := uint32(0o100644)
				if e.IsDir() {
					mode = 0o040755
				}
				var sz uint64
				if info != nil && info.Size() > 0 {
					sz = uint64(info.Size())
				}
				b = appendStr(b, e.Name())
				b = appendStr(b, e.Name())
				b = binary.BigEndian.AppendUint32(b, attrSize|attrPerms)
				b = binary.BigEndian.AppendUint64(b, sz)
				b = binary.BigEndian.AppendUint32(b, mode)
			}
			sendPkt(b)
		case fxpClose:
			hB, _ := readBytes(body, 0)
			if f, ok := handles[string(hB)].(*os.File); ok {
				_ = f.Close()
			}
			delete(handles, string(hB))
			sendStatus(id, fxOK, "ok")
		case fxpRename:
			oldB, off := readBytes(body, 0)
			newB, _ := readBytes(body, off)
			if err := os.Rename(resolve(string(oldB)), resolve(string(newB))); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		case fxpRemove:
			pB, _ := readBytes(body, 0)
			if err := os.Remove(resolve(string(pB))); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		case fxpRmdir:
			pB, _ := readBytes(body, 0)
			target := resolve(string(pB))
			ents, _ := os.ReadDir(target)
			if len(ents) > 0 {
				sendStatus(id, fxFailure, "directory not empty")
				continue
			}
			if err := os.Remove(target); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		}
	}
}

func assertSSHManifestZeroNetwork(t *testing.T, label string, m pluginapi.Manifest) {
	t.Helper()
	hasSSH := false
	for _, capGrant := range m.Capabilities {
		if capGrant.Name == pluginapi.CapSSH {
			hasSSH = true
		}
		if capGrant.Name == pluginapi.CapNetFetch || strings.HasPrefix(string(capGrant.Name), "net.") {
			t.Fatalf("%s manifest must declare zero network capability, found %q", label, capGrant.Name)
		}
		if len(capGrant.Domains) > 0 {
			t.Fatalf("%s manifest capability %q must not declare network domains: %v", label, capGrant.Name, capGrant.Domains)
		}
	}
	if !hasSSH {
		t.Fatalf("%s manifest missing required %q capability", label, pluginapi.CapSSH)
	}
}

func countProcessNetworkConnections(t *testing.T, pid int) int {
	t.Helper()
	if pid <= 0 {
		t.Fatalf("countProcessNetworkConnections requires pid > 0, got %d", pid)
	}
	if lsofPath, err := exec.LookPath("lsof"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, lsofPath, "-nP", "-a", "-p", strconv.Itoa(pid), "-i")
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		outStr := strings.TrimSpace(stdout.String())
		errStr := strings.TrimSpace(stderr.String())
		if runErr != nil {
			var exitErr *exec.ExitError
			// lsof 在目标进程存在但无任何 INET/INET6 套接字时返回退出码 1 且标准输出为空。
			if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 && outStr == "" && errStr == "" {
				return 0
			}
			t.Fatalf("lsof failed for pid=%d: %v (stdout=%q stderr=%q)", pid, runErr, outStr, errStr)
		}
		if outStr == "" {
			return 0
		}
		lines := strings.Split(outStr, "\n")
		count := 0
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "COMMAND") {
				continue
			}
			count++
		}
		return count
	}

	if runtime.GOOS == "linux" {
		return countLinuxProcNetworkSockets(t, pid)
	}
	t.Fatalf("no supported process network socket inspector (lsof or /proc) available on %s", runtime.GOOS)
	return 0
}

func countLinuxProcNetworkSockets(t *testing.T, pid int) int {
	t.Helper()
	fdDir := fmt.Sprintf("/proc/%d/fd", pid)
	entries, err := os.ReadDir(fdDir)
	e2eMust(t, err, "read "+fdDir)
	sockInodes := make(map[string]struct{})
	for _, ent := range entries {
		target, lerr := os.Readlink(filepath.Join(fdDir, ent.Name()))
		if lerr != nil {
			continue
		}
		if strings.HasPrefix(target, "socket:[") && strings.HasSuffix(target, "]") {
			inode := strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")
			sockInodes[inode] = struct{}{}
		}
	}
	if len(sockInodes) == 0 {
		return 0
	}
	count := 0
	for _, table := range []string{"tcp", "tcp6", "udp", "udp6"} {
		raw, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/net/%s", pid, table))
		if rerr != nil {
			continue
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if i == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 10 {
				if _, ok := sockInodes[fields[9]]; ok {
					count++
				}
			}
		}
	}
	return count
}

func assertPluginZeroOutboundNetwork(
	t *testing.T,
	extPID int,
	launcher *sshObservingSandboxLauncher,
	sshSrv *portabilitySSHServer,
	canarySrv *portabilityCanaryListener,
	hostConnects int64,
) {
	t.Helper()
	launches := launcher.launchesFor(opsssh.PluginID)
	if len(launches) == 0 {
		t.Fatalf("expected >=1 real ProcessLauncher launch for %s", opsssh.PluginID)
	}
	if extPID <= 0 || extPID == os.Getpid() || !isDesktopTestPIDAlive(extPID) {
		t.Fatalf("expected live external subprocess PID for %s, got %d", opsssh.PluginID, extPID)
	}
	// 先对宿主测试进程自身自检套接字观测工具，排除 lsof 静默失灵导致假阳性 0。
	hostNetConns := countProcessNetworkConnections(t, os.Getpid())
	if hostNetConns <= 0 {
		t.Fatalf("expected host test process (pid=%d) to have >0 INET sockets (loopback SSH + canary), got %d", os.Getpid(), hostNetConns)
	}
	pluginNetConns := countProcessNetworkConnections(t, extPID)
	if pluginNetConns != 0 {
		t.Fatalf("plugin subprocess pid=%d must have 0 outbound INET/INET6 connections, got %d", extPID, pluginNetConns)
	}
	sshAccepts := sshSrv.acceptedCount()
	if sshAccepts != hostConnects {
		t.Fatalf("loopback SSH TCP accepts (%d) must equal host sshhost Connect count (%d); plugin direct connects must be 0",
			sshAccepts, hostConnects)
	}
	canaryAccepts := canarySrv.acceptedCount()
	if canaryAccepts != 0 {
		t.Fatalf("canary loopback port must receive 0 connections, got %d", canaryAccepts)
	}
	t.Logf(
		"sandbox_allow_network=false plugin_pid=%d plugin_outbound_network_connections=%d host_ssh_connects=%d loopback_ssh_tcp_accepts=%d canary_tcp_accepts=%d host_inet_sockets=%d",
		extPID, pluginNetConns, hostConnects, sshAccepts, canaryAccepts, hostNetConns,
	)
}

func assertPTYEchoAndResize(t *testing.T, pty *sshhost.PTYConn, sshSrv *portabilitySSHServer, input, wantSubstr string, cols, rows int) {
	t.Helper()
	if _, err := pty.Write([]byte(input)); err != nil {
		t.Fatalf("PTY write %q failed: %v", input, err)
	}
	readDone := make(chan error, 1)
	go func() {
		var buf bytes.Buffer
		tmp := make([]byte, 512)
		for {
			n, err := pty.Read(tmp)
			if n > 0 {
				buf.Write(tmp[:n])
				if strings.Contains(buf.String(), wantSubstr) {
					readDone <- nil
					return
				}
			}
			if err != nil {
				readDone <- fmt.Errorf("pty read ended before %q (got %q): %w", wantSubstr, buf.String(), err)
				return
			}
		}
	}()
	tm := time.NewTimer(5 * time.Second)
	defer tm.Stop()
	select {
	case err := <-readDone:
		e2eMust(t, err, "PTY echo verification")
	case <-tm.C:
		t.Fatalf("timed out waiting for PTY echo %q", wantSubstr)
	}

	e2eMust(t, pty.Resize(cols, rows), "PTY.Resize")
	rtm := time.NewTimer(5 * time.Second)
	defer rtm.Stop()
	select {
	case got := <-sshSrv.resized:
		if got != [2]int{cols, rows} {
			t.Fatalf("loopback SSH window-change mismatch: got %v, want [%d %d]", got, cols, rows)
		}
	case <-rtm.C:
		t.Fatalf("timed out waiting for loopback SSH window-change [%d %d]", cols, rows)
	}
}

type sshRunParsedOutput struct {
	ConnectionID    string `json:"connectionId"`
	SessionID       string `json:"sessionId"`
	HostName        string `json:"hostName"`
	User            string `json:"user"`
	Addr            string `json:"addr"`
	ProposedCommand string `json:"proposedCommand"`
	ExecutedCommand string `json:"executedCommand"`
	Edited          bool   `json:"edited"`
	ExitCode        int    `json:"exitCode"`
	Output          string `json:"output"`
	Unknown         bool   `json:"unknown"`
	Denied          bool   `json:"denied"`
}

func assertSSHRunWithEditedApproval(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	agentReg *agent.Registry,
	sshSrv *portabilitySSHServer,
	surfaceID, sessID, workDir, connID, hostID, callID, proposedCmd, editedCmd, stage string,
) {
	t.Helper()
	toolName := opsssh.PluginID + "/" + opsssh.ToolNameRun
	runTool, ok := agentReg.LookupFor(sessID, toolName, rt.ToolFilter())
	if !ok {
		t.Fatalf("%s expected %s registered in agent.Registry", stage, toolName)
	}

	rawInput, err := json.Marshal(map[string]any{
		"session_id":  connID,
		"command":     proposedCmd,
		"timeout_sec": 30,
	})
	e2eMust(t, err, stage+" marshal ssh_run input")

	resCh := make(chan agent.ToolOutput, 1)
	go func() {
		resCh <- runTool.Execute(ctx, &agent.ToolContext{
			CallID:     callID,
			SessionID:  sessID,
			IsTopLevel: true,
			Scope:      workspace.Scope{CWD: workDir},
		}, rawInput)
	}()

	var pending pluginapi.SSHApprovalView
	e2eWaitUntil(t, 5*time.Second, stage+" ssh_run approval visible in terminal_session.state", func() bool {
		st := invokeUIRPCJSON[pluginapi.TerminalSessionStateRequest, pluginapi.TerminalSessionStateResponse](
			t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCState,
			pluginapi.TerminalSessionStateRequest{ConnectionID: connID},
		)
		for _, a := range st.Approvals {
			if a.ConnectionID == connID && a.Command == proposedCmd {
				pending = a
				return true
			}
		}
		return false
	})
	if pending.HostID != hostID || pending.Fingerprint != sshSrv.fp {
		t.Fatalf("%s unexpected pending approval identity: %+v (want hostID=%s fp=%s)", stage, pending, hostID, sshSrv.fp)
	}
	rawPending, err := json.Marshal(pending)
	e2eMust(t, err, stage+" marshal pending approval")
	assertNoSecretLeak(t, stage+" pending approval", string(rawPending), portabilityTestSSHPassword)

	resolveResp := invokeUIRPCJSON[pluginapi.SSHApprovalResolveRequest, pluginapi.TerminalSessionActionResponse](
		t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCResolveApproval,
		pluginapi.SSHApprovalResolveRequest{
			ApprovalID:    pending.ApprovalID,
			Approved:      true,
			EditedCommand: editedCmd,
		},
	)
	if !resolveResp.OK {
		t.Fatalf("%s resolve_approval failed: %+v", stage, resolveResp)
	}

	var out agent.ToolOutput
	tm := time.NewTimer(8 * time.Second)
	defer tm.Stop()
	select {
	case out = <-resCh:
	case <-tm.C:
		t.Fatalf("%s timed out waiting for ssh_run result after approval", stage)
	}
	if out.IsError {
		t.Fatalf("%s ssh_run returned unexpected error: %+v", stage, out)
	}
	assertNoSecretLeak(t, stage+" ssh_run content", out.Content, portabilityTestSSHPassword)
	assertNoSecretLeak(t, stage+" ssh_run details", string(out.Details), portabilityTestSSHPassword)

	var parsed sshRunParsedOutput
	e2eMust(t, json.Unmarshal([]byte(out.Content), &parsed), stage+" unmarshal ssh_run output")
	if parsed.ProposedCommand != proposedCmd || parsed.ExecutedCommand != editedCmd || !parsed.Edited {
		t.Fatalf("%s unexpected ssh_run command fields: %+v", stage, parsed)
	}
	if parsed.ExitCode != 0 || parsed.Denied || parsed.Unknown {
		t.Fatalf("%s unexpected ssh_run execution status: %+v", stage, parsed)
	}
	if !strings.Contains(parsed.Output, "ran:"+editedCmd) {
		t.Fatalf("%s ssh_run output missing edited marker: %q", stage, parsed.Output)
	}

	execTm := time.NewTimer(3 * time.Second)
	defer execTm.Stop()
	select {
	case gotCmd := <-sshSrv.execCmds:
		if gotCmd != editedCmd {
			t.Fatalf("%s loopback SSH executed %q, want edited command %q", stage, gotCmd, editedCmd)
		}
	case <-execTm.C:
		t.Fatalf("%s timed out waiting for loopback SSH exec command record", stage)
	}
}

func assertSSHModelContextIntercept(
	t *testing.T,
	ctx context.Context,
	agentReg *agent.Registry,
	sessID, workDir, connID, hostID, hostName, stage string,
) {
	t.Helper()
	var merged []prompt.Section
	replaced := false
	for _, h := range agentReg.Hooks() {
		if h.TransformModelContext == nil {
			continue
		}
		res, err := h.TransformModelContext(ctx, agent.ModelContextInput{
			SessionID: sessID,
			CWD:       workDir,
		})
		e2eMust(t, err, stage+" TransformModelContext")
		if res.ReplacedSections {
			merged = res.Sections
			replaced = true
		}
	}
	if !replaced {
		t.Fatalf("%s expected plume.ssh InterceptModelContext to inject sections", stage)
	}

	var roleText, liveText string
	for _, sec := range merged {
		assertNoSecretLeak(t, stage+" model.context section "+sec.ID, sec.Text, portabilityTestSSHPassword)
		switch sec.ID {
		case "ssh:ops-assistant-role":
			roleText = sec.Text
		case "ssh:live-sessions":
			liveText = sec.Text
		}
	}
	if !strings.Contains(roleText, "SSH Operations Assistant") ||
		!strings.Contains(roleText, opsssh.ToolNameSessions) ||
		!strings.Contains(roleText, opsssh.ToolNameRun) {
		t.Fatalf("%s unexpected ssh:ops-assistant-role section: %q", stage, roleText)
	}
	if !strings.Contains(liveText, "session_id="+connID) ||
		!strings.Contains(liveText, "host_id="+hostID) ||
		!strings.Contains(liveText, hostName) ||
		!strings.Contains(liveText, "connected=true") {
		t.Fatalf("%s unexpected ssh:live-sessions section: %q", stage, liveText)
	}
}

func assertSSHNonOwnerSessionRejected(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	agentReg *agent.Registry,
	normalSessID, workDir, connID, stage string,
) {
	t.Helper()
	for _, sid := range []string{normalSessID, ""} {
		for _, h := range agentReg.Hooks() {
			if h.TransformModelContext == nil {
				continue
			}
			res, err := h.TransformModelContext(ctx, agent.ModelContextInput{
				SessionID: sid,
				CWD:       workDir,
			})
			e2eMust(t, err, stage+" non-owner TransformModelContext")
			if res.ReplacedSections && len(res.Sections) > 0 {
				t.Fatalf("%s non-ssh session %q must not receive SSH prompt injection, got %+v", stage, sid, res.Sections)
			}
		}

		if sessTool, ok := agentReg.LookupFor(sid, opsssh.PluginID+"/"+opsssh.ToolNameSessions, rt.ToolFilter()); ok {
			out := sessTool.Execute(ctx, &agent.ToolContext{
				CallID:            "call-ssh-sessions-deny-" + stage,
				SessionID:         sid,
				IsTopLevel:        true,
				EffectiveReadOnly: true,
				Scope:             workspace.Scope{CWD: workDir},
			}, json.RawMessage(`{}`))
			if !out.IsError {
				t.Fatalf("%s ssh_sessions must reject non-ssh session %q fail-closed, got %+v", stage, sid, out)
			}
		}

		if runTool, ok := agentReg.LookupFor(sid, opsssh.PluginID+"/"+opsssh.ToolNameRun, rt.ToolFilter()); ok {
			rawArgs, err := json.Marshal(map[string]any{
				"session_id": connID,
				"command":    "uptime",
			})
			e2eMust(t, err, stage+" marshal non-owner ssh_run args")
			out := runTool.Execute(ctx, &agent.ToolContext{
				CallID:     "call-ssh-run-deny-" + stage,
				SessionID:  sid,
				IsTopLevel: true,
				Scope:      workspace.Scope{CWD: workDir},
			}, rawArgs)
			if !out.IsError {
				t.Fatalf("%s ssh_run must reject non-ssh session %q fail-closed, got %+v", stage, sid, out)
			}
		}
	}
}

func assertSFTPEndToEnd(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	sshSvc *sshhost.Service,
	sshSrv *portabilitySSHServer,
	surfaceID, sessID, connID, filePrefix, stage string,
) string {
	t.Helper()
	localBase := e2eEvalDir(t.TempDir())
	uploadName := filePrefix + "-payload.bin"
	uploadPath := filepath.Join(localBase, uploadName)
	uploadData := bytes.Repeat([]byte("plume-ssh-portability-sftp-data-0123456789\n"), 256)
	e2eWriteFile(t, uploadPath, uploadData, 0o600)

	cancelName := filePrefix + "-cancel.bin"
	cancelPath := filepath.Join(localBase, cancelName)
	cancelData := bytes.Repeat([]byte("C"), 128*1024)
	e2eWriteFile(t, cancelPath, cancelData, 0o600)

	downloadDir := filepath.Join(localBase, "downloads")
	e2eMust(t, os.MkdirAll(downloadDir, 0o700), stage+" mkdir download dir")

	// 1. 未授权本地文件/目录必须被严格拒绝（CodePermissionDenied）。
	rawUnauthUp, err := json.Marshal(pluginapi.SSHUploadRequest{
		ConnectionID: connID,
		LocalPath:    uploadPath,
		RemoteDir:    "/",
		Wait:         false,
	})
	e2eMust(t, err, stage+" marshal unauthorized sftp_upload")
	sshGen, sshSeq := ensureTestSurfaceMounted(t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCSFTPUpload)
	if _, uerr := rt.InvokeUIRPC(ctx, opsssh.PluginID, sshGen, sshSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		SessionID: sessID,
		Method:    pluginapi.TerminalSessionRPCSFTPUpload,
		Args:      rawUnauthUp,
	}); uerr == nil {
		t.Fatalf("%s unauthorized sftp_upload must fail with CodePermissionDenied", stage)
	} else {
		var perr *pluginapi.Error
		if !errors.As(uerr, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("%s unauthorized sftp_upload want CodePermissionDenied, got %v", stage, uerr)
		}
	}

	rawUnauthDown, err := json.Marshal(pluginapi.SSHDownloadRequest{
		ConnectionID: connID,
		RemotePath:   "/" + uploadName,
		LocalDir:     downloadDir,
		Wait:         true,
	})
	e2eMust(t, err, stage+" marshal unauthorized sftp_download")
	if _, derr := rt.InvokeUIRPC(ctx, opsssh.PluginID, sshGen, sshSeq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		SessionID: sessID,
		Method:    pluginapi.TerminalSessionRPCSFTPDownload,
		Args:      rawUnauthDown,
	}); derr == nil {
		t.Fatalf("%s unauthorized sftp_download must fail with CodePermissionDenied", stage)
	} else {
		var perr *pluginapi.Error
		if !errors.As(derr, &perr) || perr.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("%s unauthorized sftp_download want CodePermissionDenied, got %v", stage, derr)
		}
	}

	// 2. 经宿主 AuthorizeLocalFile / AuthorizeLocalDir 授权后跑通异步上传、取消另一笔在途上传、列目录与下载。
	e2eMust(t, sshSvc.AuthorizeLocalFile(opsssh.PluginID, uploadPath), stage+" authorize upload file")
	e2eMust(t, sshSvc.AuthorizeLocalFile(opsssh.PluginID, cancelPath), stage+" authorize cancel file")
	e2eMust(t, sshSvc.AuthorizeLocalDir(opsssh.PluginID, downloadDir), stage+" authorize download dir")

	upInit := invokeUIRPCJSON[pluginapi.SSHUploadRequest, pluginapi.SSHTransferView](
		t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCSFTPUpload,
		pluginapi.SSHUploadRequest{
			ConnectionID: connID,
			LocalPath:    uploadPath,
			RemoteDir:    "/",
			Wait:         false,
		},
	)
	if upInit.TransferID == "" || upInit.Direction != "upload" {
		t.Fatalf("%s unexpected async sftp_upload init: %+v", stage, upInit)
	}

	var completedUp pluginapi.SSHTransferView
	e2eWaitUntil(t, 8*time.Second, stage+" async sftp_upload completes", func() bool {
		st := invokeUIRPCJSON[pluginapi.TerminalSessionStateRequest, pluginapi.TerminalSessionStateResponse](
			t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCState,
			pluginapi.TerminalSessionStateRequest{ConnectionID: connID},
		)
		for _, xf := range st.Transfers {
			if xf.TransferID == upInit.TransferID && xf.State == "completed" {
				completedUp = xf
				return true
			}
		}
		return false
	})
	if completedUp.BytesDone != int64(len(uploadData)) {
		t.Fatalf("%s async sftp_upload bytes mismatch: got %d want %d", stage, completedUp.BytesDone, len(uploadData))
	}
	remoteDiskBytes, err := os.ReadFile(filepath.Join(sshSrv.sftpRoot, uploadName))
	e2eMust(t, err, stage+" read uploaded remote file")
	if !bytes.Equal(remoteDiskBytes, uploadData) {
		t.Fatalf("%s uploaded remote file content mismatch", stage)
	}

	// 3. 在途流式上传中途取消（通过 chunk 2 通道门控，零阻塞残留）。
	firstWriteSeen := make(chan struct{})
	releaseWrite := make(chan struct{})
	var writeOnce, releaseOnce sync.Once
	unlockWrite := func() {
		releaseOnce.Do(func() {
			close(releaseWrite)
		})
	}
	defer unlockWrite()
	sshSrv.setSFTPHooks(func(offset int64, _ int) {
		if offset > 0 {
			writeOnce.Do(func() { close(firstWriteSeen) })
			<-releaseWrite
		}
	}, nil)
	defer sshSrv.setSFTPHooks(nil, nil)

	cancelInit := invokeUIRPCJSON[pluginapi.SSHUploadRequest, pluginapi.SSHTransferView](
		t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCSFTPUpload,
		pluginapi.SSHUploadRequest{
			ConnectionID: connID,
			LocalPath:    cancelPath,
			RemoteDir:    "/",
			Wait:         false,
		},
	)
	wtm := time.NewTimer(5 * time.Second)
	defer wtm.Stop()
	select {
	case <-firstWriteSeen:
	case <-wtm.C:
		t.Fatalf("%s timed out waiting for in-flight upload chunk 2", stage)
	}
	cancelRes := invokeUIRPCJSON[pluginapi.SSHCancelTransferRequest, pluginapi.TerminalSessionActionResponse](
		t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCSFTPCancel,
		pluginapi.SSHCancelTransferRequest{TransferID: cancelInit.TransferID},
	)
	if !cancelRes.OK {
		t.Fatalf("%s sftp_cancel returned ok=false: %+v", stage, cancelRes)
	}
	unlockWrite()
	sshSrv.setSFTPHooks(nil, nil)

	cancelWaitCtx, cancelWaitStop := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWaitStop()
	cancelSnap, err := sshSvc.WaitTransfer(cancelWaitCtx, cancelInit.TransferID)
	e2eMust(t, err, stage+" WaitTransfer for cancelled upload")
	if cancelSnap.State != sshhost.TransferCanceled || string(cancelSnap.State) != "cancelled" {
		t.Fatalf("%s expected cancelled upload state, got %+v", stage, cancelSnap)
	}

	// 4. 列举远端目录并下载已上传文件校验字节完全一致。
	listResp := invokeUIRPCJSON[pluginapi.SSHFileListRequest, pluginapi.SSHFileListResponse](
		t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCSFTPList,
		pluginapi.SSHFileListRequest{ConnectionID: connID, Path: "/"},
	)
	foundUploaded := false
	for _, it := range listResp.Items {
		if it.Name == uploadName && it.Size == uint64(len(uploadData)) && !it.IsDir {
			foundUploaded = true
			break
		}
	}
	if !foundUploaded {
		t.Fatalf("%s sftp_list missing %s (size=%d), got %+v", stage, uploadName, len(uploadData), listResp.Items)
	}

	dlResp := invokeUIRPCJSON[pluginapi.SSHDownloadRequest, pluginapi.SSHTransferView](
		t, ctx, rt, opsssh.PluginID, surfaceID, sessID, pluginapi.TerminalSessionRPCSFTPDownload,
		pluginapi.SSHDownloadRequest{
			ConnectionID: connID,
			RemotePath:   "/" + uploadName,
			LocalDir:     downloadDir,
			Wait:         true,
		},
	)
	if dlResp.State != "completed" || dlResp.BytesDone != int64(len(uploadData)) {
		t.Fatalf("%s unexpected sftp_download response: %+v", stage, dlResp)
	}
	dlBytes, err := os.ReadFile(dlResp.LocalPath)
	e2eMust(t, err, stage+" read downloaded local file")
	if !bytes.Equal(dlBytes, uploadData) {
		t.Fatalf("%s downloaded file bytes mismatch original upload", stage)
	}
	return downloadDir
}

func assertSSHSessionsToolSanitized(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	agentReg *agent.Registry,
	sessID, workDir, callID, wantHostID, wantHostName string,
	wantMinSessions int,
	stage string,
) {
	t.Helper()
	toolName := opsssh.PluginID + "/" + opsssh.ToolNameSessions
	sessTool, ok := agentReg.LookupFor(sessID, toolName, rt.ToolFilter())
	if !ok {
		t.Fatalf("%s expected %s active in agent.Registry", stage, toolName)
	}
	out := sessTool.Execute(ctx, &agent.ToolContext{
		CallID:            callID,
		SessionID:         sessID,
		IsTopLevel:        true,
		EffectiveReadOnly: true,
		Scope:             workspace.Scope{CWD: workDir},
	}, json.RawMessage(`{}`))
	if out.IsError {
		t.Fatalf("%s ssh_sessions returned error: %+v", stage, out)
	}
	assertNoSecretLeak(t, stage+" ssh_sessions content", out.Content, portabilityTestSSHPassword)
	assertNoSecretLeak(t, stage+" ssh_sessions details", string(out.Details), portabilityTestSSHPassword)

	var parsed struct {
		ActiveSessions []pluginapi.SSHConnectionRef `json:"activeSessions"`
		SavedHosts     []pluginapi.SSHHostView      `json:"savedHosts"`
		TotalHosts     int                          `json:"totalHosts"`
	}
	e2eMust(t, json.Unmarshal([]byte(out.Content), &parsed), stage+" unmarshal ssh_sessions output")
	if len(parsed.ActiveSessions) < wantMinSessions {
		t.Fatalf("%s expected >=%d active SSH sessions, got %d", stage, wantMinSessions, len(parsed.ActiveSessions))
	}
	found := false
	for _, h := range parsed.SavedHosts {
		if h.ID == wantHostID && h.Name == wantHostName && h.HasPassword {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("%s ssh_sessions missing saved host id=%s name=%s (HasPassword=true), got %+v",
			stage, wantHostID, wantHostName, parsed.SavedHosts)
	}
}

func TestPortabilitySSH(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "")
	ctx := context.Background()
	repoRoot := portabilityRepoRoot(t)

	// 1. 仓库外独立 Go 1.22.0 模块零源码改写编译 plume.ssh@1.1.0。
	sshMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-ssh/ssh"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := ssh.NewServer(pluginapi.Identity{
		ID:      "plume.ssh",
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	sshBin, sshSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-ssh",
		"ssh",
		"internal/plugin/builtin/ops/ssh",
		sshMainSrc,
	)

	// 2. 启动进程内本地回环 SSH/SFTP 服务端与 canary TCP 探测监听端口。
	sshSrv := startPortabilitySSHServer(t, portabilityTestSSHPassword)
	sshSrv.setExecHandler(func(cmd string, _ <-chan struct{}) (string, int) {
		// 刻意在远端输出中回显主机密码，验证宿主 sshhost 双层脱敏确保插件与工具输出零明文泄露。
		return fmt.Sprintf("ran:%s secret_echo=%s\n", cmd, portabilityTestSSHPassword), 0
	})
	canarySrv := startPortabilityCanaryListener(t)

	// 3. 装配隔离 DataDir、特权 sshhost.Service、可观测禁网 SandboxLauncher 与 Runtime。
	dataDir := e2eEvalDir(t.TempDir())
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	workDir := e2eEvalDir(t.TempDir())
	sessStore, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	e2eMust(t, err, "open portability ssh session store")
	t.Cleanup(func() { _ = sessStore.Close() })
	sshSess, err := sessStore.CreateWithOptions(ctx, session.CreateOptions{
		Owner: opsssh.AssistantOwnerID,
		Title: "SSH Ops Assistant",
	})
	e2eMust(t, err, "create plume.ssh assistant session")
	normalSess, err := sessStore.CreateWithOptions(ctx, session.CreateOptions{
		Title: "Regular Chat Session",
	})
	e2eMust(t, err, "create regular chat session")
	testSessID := sshSess.ID
	normalSessID := normalSess.ID

	sshSvc, err := sshhost.NewService(sshhost.ServiceOptions{
		DataDir:                  dataDir,
		MetricsInterval:          time.Hour,
		TransferProgressInterval: 10 * time.Millisecond,
		DialTimeout:              5 * time.Second,
	})
	e2eMust(t, err, "new sshhost.Service")
	t.Cleanup(func() { sshSvc.Close() })

	policy, officialPriv := newOfficialPlumeTrustPolicy(t, portableSSHOfficialKeyID, []string{"plume.", "com.plumeai."})
	thirdPartyPriv := addThirdPartyTrustKey(t, &policy, portableSSHThirdPartyKeyID, []string{"plume.", "thirdparty."})

	// 预装第三方未授权密钥签名的独立伪造包 plume.spoof-ssh@2.0.0（成对剔除空入口大页与 page_sidebar），验证零越权加载。
	_, spoofSeparateManifest := opsssh.NewServer(pluginapi.Identity{
		ID:      portableSpoofSSHID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	})
	spoofSeparateManifest = stripExternalEmptyMountableSlots(spoofSeparateManifest)
	installOfficialSignedPlumePlugin(t, pluginsDir, spoofSeparateManifest, sshBin, sshSHA, nil, portableSSHThirdPartyKeyID, thirdPartyPriv)

	observingLauncher := newSSHObservingSandboxLauncher(t)
	var surfMu sync.Mutex
	surfState := pluginsurface.NewState(nil)
	rt := NewWithConfig(pluginhost.Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		PluginRoots: []pluginhost.PluginRoot{
			{Origin: pluginhost.OriginMarket, Dir: pluginsDir},
		},
		Launcher:    observingLauncher,
		TrustPolicy: policy,
		// 单测连续跑通内置、禁网沙箱与回落三段完整 SSH/SFTP 能力调用，放宽滑动窗口避免触发短时突发限流。
		CapabilityQuota: capgate.QuotaConfig{MaxRequests: 500, Window: time.Minute},
	}, func(fn func()) {
		surfMu.Lock()
		defer surfMu.Unlock()
		fn()
	})
	t.Cleanup(func() {
		_ = rt.Close(context.Background())
		observingLauncher.assertZeroResidual(t)
	})
	rt.Attach(surfState.SetSurfaces)

	var hostSSHConnects atomic.Int64
	capext.RegisterAll(rt.CapRouter(), capext.Deps{
		Store:   sessStore,
		SSHHost: sshSvc,
		DataDir: dataDir,
		RegisterInstanceCleanup: func(pluginID string, instanceGen uint64, key string, cleanup func()) bool {
			return rt.registerLeaseCleanupUnique(pluginID, instanceGen, key, cleanup)
		},
		AuditLog: func(entry capext.AuditEntry) {
			if entry.Capability == string(pluginapi.CapSSH) && entry.Action == pluginapi.SSHActionConnect {
				hostSSHConnects.Add(1)
			}
		},
	})
	rt.SetOnPluginDisabledCallback(func(ev PluginDisabledEvent) {
		sshSvc.RevokePlugin(ev.PluginID)
	})
	rt.SetOnInstanceStoppedCallback(func(pluginID string, instanceGen uint64) {
		sshSvc.RevokeLease(sshhost.Lease{PluginID: pluginID, InstanceGen: instanceGen})
	})

	agentReg := agent.NewRegistry()
	rt.BindAgent(agentReg)

	builtinManifest, builtinRun := opsssh.ContractSpec(pluginapi.Identity{
		ID:      opsssh.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	assertSSHManifestZeroNetwork(t, "builtin v1.0.0", builtinManifest)
	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinManifest,
		RunStream: builtinRun,
	}), "register builtin plume.ssh@1.0.0")
	e2eMust(t, rt.RefreshAndSync(ctx), "initial RefreshAndSync")

	var (
		savedHostID   string
		savedHostName = "prod-loopback"
	)

	// 路径一：进程内 OriginBuiltin v1.0.0 全链路闭环。
	if !t.Run("Path1_BuiltinInProcess_v1_0_0", func(t *testing.T) {
		assertForgedBuiltinNamespaceRejected(t, rt, portableSpoofSSHID)
		if _, leaked := agentReg.LookupFor(testSessID, portableSpoofSSHID+"/"+opsssh.ToolNameRun, rt.ToolFilter()); leaked {
			t.Fatalf("forged %s must never register tools in agent.Registry", portableSpoofSSHID)
		}

		assertCatalogPhaseReady(t, rt, opsssh.PluginID, pluginhost.OriginBuiltin)
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("builtin v1.0.0 must run in-process with 0 external procs, got %+v", stats)
		}
		if pid, running := rt.Host().RunningPID(opsssh.PluginID); !running || pid != 0 {
			t.Fatalf("builtin plume.ssh expected running=true pid=0, got running=%v pid=%d", running, pid)
		}

		_, pageGen, err := rt.MountUI(ctx, opsssh.PluginID, pluginapi.UIMountRequest{
			Kind:      pluginapi.UISlotPage,
			SurfaceID: opsssh.RailPageID,
			SlotID:    opsssh.RailPageID,
			MountSeq:  1,
		})
		e2eMust(t, err, "mount builtin page slot")
		recordTestSurfaceMount(rt, opsssh.PluginID, opsssh.RailPageID, pageGen, 1)
		_, sidebarGen, err := rt.MountUI(ctx, opsssh.PluginID, pluginapi.UIMountRequest{
			Kind:      pluginapi.UISlotPageSidebar,
			SurfaceID: sshSidebarSlotID,
			SlotID:    sshSidebarSlotID,
			MountSeq:  1,
		})
		e2eMust(t, err, "mount builtin page_sidebar slot")
		recordTestSurfaceMount(rt, opsssh.PluginID, sshSidebarSlotID, sidebarGen, 1)

		// 保存目标回环主机与绝不应被自动拨号的 canary/RFC 5737 参考主机。
		savedHost := invokeUIRPCJSON[pluginapi.SSHHostSaveRequest, pluginapi.SSHHostView](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCSaveHost,
			pluginapi.SSHHostSaveRequest{
				Name:     savedHostName,
				Group:    "prod",
				Address:  sshSrv.host,
				Port:     sshSrv.port,
				User:     "ops",
				Password: portabilityTestSSHPassword,
				Tags:     []string{"loopback", "portability"},
				Notes:    "Loopback SSH fixture (doc ref 198.51.100.10)",
			},
		)
		if savedHost.ID == "" || !savedHost.HasPassword {
			t.Fatalf("unexpected saved loopback host: %+v", savedHost)
		}
		// 通过 plume.ssh 私有 KV RPC 置顶主机，验证零公共协议依赖。
		pinArgs, _ := json.Marshal(map[string]any{"op": "toggle_pin", "hostId": savedHost.ID})
		pinResp, pinErr := rt.InvokeUIRPC(ctx, opsssh.PluginID, pageGen, 1, pluginapi.UIRPCRequest{
			SurfaceID: opsssh.RailPageID, SessionID: testSessID, Method: "ssh.ui_prefs", Args: pinArgs,
		})
		e2eMust(t, pinErr, "ssh.ui_prefs toggle_pin")
		if !strings.Contains(string(pinResp.Result), savedHost.ID) {
			t.Fatalf("expected pinned hostId %s in ssh.ui_prefs result, got %s", savedHost.ID, string(pinResp.Result))
		}
		rawSaved, err := json.Marshal(savedHost)
		e2eMust(t, err, "marshal saved host view")
		assertNoSecretLeak(t, "save_host response", string(rawSaved), portabilityTestSSHPassword)
		savedHostID = savedHost.ID

		_ = invokeUIRPCJSON[pluginapi.SSHHostSaveRequest, pluginapi.SSHHostView](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCSaveHost,
			pluginapi.SSHHostSaveRequest{
				Name:     "canary-silent",
				Group:    "audit",
				Address:  canarySrv.host,
				Port:     canarySrv.port,
				User:     "audit",
				Password: portabilityTestSSHPassword,
				Notes:    "Canary listener must never be dialed automatically (198.51.100.20)",
			},
		)

		// 核验磁盘加密 Vault 与密钥文件存在且绝不含明文密码。
		rawVault, err := os.ReadFile(filepath.Join(dataDir, "ssh-hosts.vault"))
		e2eMust(t, err, "read ssh-hosts.vault")
		assertNoSecretLeak(t, "ssh-hosts.vault on disk", string(rawVault), portabilityTestSSHPassword)
		if _, err := os.Stat(filepath.Join(dataDir, "vault.key")); err != nil {
			t.Fatalf("expected isolated vault.key on disk: %v", err)
		}

		// 调用 ssh_sessions 核验脱敏主机视图且零明文密码泄露。
		assertSSHSessionsToolSanitized(t, ctx, rt, agentReg, testSessID, workDir, "call-ssh-sessions-b1", savedHostID, savedHostName, 0, "Path1_Builtin_PreConnect")

		// 首次建连触发 TOFU HostKeyUnknown -> trust_host_key -> 二次建连成功。
		tofuResp := invokeUIRPCJSON[pluginapi.SSHConnectRequest, pluginapi.SSHConnectResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCConnect,
			pluginapi.SSHConnectRequest{HostID: savedHostID, Cols: 100, Rows: 30},
		)
		if !tofuResp.HostKeyUnknown || tofuResp.Addr != sshSrv.addr || tofuResp.Fingerprint != sshSrv.fp {
			t.Fatalf("expected TOFU HostKeyUnknown challenge for %s (%s), got %+v", sshSrv.addr, sshSrv.fp, tofuResp)
		}

		trustResp := invokeUIRPCJSON[pluginapi.SSHTrustHostKeyRequest, pluginapi.TerminalSessionActionResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCTrustHostKey,
			pluginapi.SSHTrustHostKeyRequest{
				HostID:      savedHostID,
				Addr:        tofuResp.Addr,
				KeyType:     tofuResp.KeyType,
				Fingerprint: tofuResp.Fingerprint,
			},
		)
		if !trustResp.OK {
			t.Fatalf("trust_host_key failed: %+v", trustResp)
		}

		connResp := invokeUIRPCJSON[pluginapi.SSHConnectRequest, pluginapi.SSHConnectResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCConnect,
			pluginapi.SSHConnectRequest{HostID: savedHostID, Cols: 100, Rows: 30},
		)
		if connResp.HostKeyUnknown || !connResp.Session.Connected || connResp.Session.ConnectionID == "" {
			t.Fatalf("expected connected SSH session after trust_host_key, got %+v", connResp)
		}
		connID := connResp.Session.ConnectionID

		// 宿主通过 sshSvc.AttachTerminal 直连 PTY，验证读写回显与 PTY.Resize 同步。
		builtinGen, alive := rt.Host().InstanceGen(opsssh.PluginID)
		if !alive || builtinGen == 0 {
			t.Fatalf("expected active builtin InstanceGen > 0, got gen=%d alive=%v", builtinGen, alive)
		}
		att, err := sshSvc.AttachTerminal(ctx, sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: builtinGen}, connID)
		e2eMust(t, err, "AttachTerminal builtin")
		defer att.Detach()
		assertPTYEchoAndResize(t, att.PTY, sshSrv, "ping-builtin\n", "echo:ping-builtin", 120, 38)

		// ssh_run + 并发审批编辑命令执行 + 输出脱敏校验。
		assertSSHRunWithEditedApproval(
			t, ctx, rt, agentReg, sshSrv, opsssh.RailPageID, testSessID, workDir, connID, savedHostID,
			"call-ssh-run-b1",
			"echo proposed-builtin",
			"echo edited-builtin-approved",
			"Path1_Builtin",
		)

		// InterceptModelContext 注入运维助手指令与脱敏活跃连接摘要，并验证普通会话 fail-closed 拒绝。
		assertSSHModelContextIntercept(t, ctx, agentReg, testSessID, workDir, connID, savedHostID, savedHostName, "Path1_Builtin")
		assertSSHNonOwnerSessionRejected(t, ctx, rt, agentReg, normalSessID, workDir, connID, "Path1_Builtin")

		// SFTP 未授权拒绝 + 手势授权后上传（Wait=false）、在途取消、列目录、下载。
		assertSFTPEndToEnd(t, ctx, rt, sshSvc, sshSrv, opsssh.RailPageID, testSessID, connID, "builtin", "Path1_Builtin")

		// terminal_session.visibility 隐藏暂停 / 显示聚焦恢复。
		hideResp := invokeUIRPCJSON[pluginapi.TerminalSessionVisibilityRequest, pluginapi.TerminalSessionActionResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCVisibility,
			pluginapi.TerminalSessionVisibilityRequest{Visible: false, Focused: false, ConnectionID: connID},
		)
		if !hideResp.OK || !sshSvc.MetricsPaused() {
			t.Fatalf("visibility hidden must pause metrics: resp=%+v paused=%v", hideResp, sshSvc.MetricsPaused())
		}
		if sshSvc.PollMetricsOnce(ctx) {
			t.Fatal("PollMetricsOnce must send 0 probes while metrics are paused")
		}
		pausedState := invokeUIRPCJSON[pluginapi.TerminalSessionStateRequest, pluginapi.TerminalSessionStateResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCState,
			pluginapi.TerminalSessionStateRequest{ConnectionID: connID},
		)
		if !pausedState.MetricsPaused {
			t.Fatalf("expected state.MetricsPaused=true when hidden, got %+v", pausedState)
		}

		showResp := invokeUIRPCJSON[pluginapi.TerminalSessionVisibilityRequest, pluginapi.TerminalSessionActionResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCVisibility,
			pluginapi.TerminalSessionVisibilityRequest{Visible: true, Focused: true, ConnectionID: connID},
		)
		if !showResp.OK || sshSvc.MetricsPaused() {
			t.Fatalf("visibility visible+focused must resume metrics: resp=%+v paused=%v", showResp, sshSvc.MetricsPaused())
		}
		activeState := invokeUIRPCJSON[pluginapi.TerminalSessionStateRequest, pluginapi.TerminalSessionStateResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCState,
			pluginapi.TerminalSessionStateRequest{ConnectionID: connID},
		)
		if activeState.MetricsPaused || activeState.ActiveConnectionID != connID {
			t.Fatalf("expected active metrics and ActiveConnectionID=%s, got %+v", connID, activeState)
		}

		// 核验独立的 ssh/settings 偏好设置文档正常发布、旧 page_sidebar 声明式文档绝不再发布，
		// 且 terminal_session.state 完整返回脱敏主机与活跃会话信息。
		e2eWaitUntil(t, 5*time.Second, "builtin ssh native_settings published", func() bool {
			surfMu.Lock()
			defer surfMu.Unlock()
			return len(surfState.NativeSettingsFor(opsssh.PluginID)) > 0
		})
		surfMu.Lock()
		_, hasLegacySidebar := surfState.PageSidebarSurface(opsssh.PluginID, sshSidebarSlotID)
		settingsSurfs := surfState.NativeSettingsFor(opsssh.PluginID)
		surfMu.Unlock()
		if hasLegacySidebar {
			t.Fatal("builtin plume.ssh must not publish legacy declarative page_sidebar document")
		}
		rawSettingsDoc, err := json.Marshal(settingsSurfs[0].Document)
		e2eMust(t, err, "marshal builtin ssh native_settings")
		assertNoSecretLeak(t, "builtin ssh native_settings", string(rawSettingsDoc), portabilityTestSSHPassword)

		rawActiveState, err := json.Marshal(activeState)
		e2eMust(t, err, "marshal builtin activeState")
		assertNoSecretLeak(t, "builtin terminal_session.state", string(rawActiveState), portabilityTestSSHPassword)
		if !strings.Contains(string(rawActiveState), savedHostName) || !strings.Contains(string(rawActiveState), sshSrv.host) || len(activeState.Sessions) != 1 {
			t.Fatalf("unexpected builtin terminal_session.state: %+v", activeState)
		}

		if sshSrv.acceptedCount() != hostSSHConnects.Load() {
			t.Fatalf("builtin loopback SSH accepts (%d) != host Connect count (%d)", sshSrv.acceptedCount(), hostSSHConnects.Load())
		}
		if canarySrv.acceptedCount() != 0 {
			t.Fatalf("canary listener must have 0 connections in builtin path, got %d", canarySrv.acceptedCount())
		}
	}) {
		return
	}

	_, rawOfficialSSHV11 := opsssh.NewServer(pluginapi.Identity{
		ID:      opsssh.PluginID,
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	})
	assertSSHManifestZeroNetwork(t, "official market v1.1.0", rawOfficialSSHV11)
	officialSSHV11 := stripExternalEmptyMountableSlots(rawOfficialSSHV11)

	// 外置无入口大页拒载反例：保留空入口 ssh 页面（以及单删 page 残留 ssh-hosts）必须被严格拒载。
	if !t.Run("Security_ExternalEmptyEntryPageRejected", func(t *testing.T) {
		_, rejectSSH := opsssh.NewServer(pluginapi.Identity{
			ID:      "com.plumeai.reject-empty-ssh",
			Version: "1.1.0",
			API:     pluginapi.V2_2Range,
		})
		assertExternalEmptyEntryPageRejected(t, ctx, rt, pluginsDir, rejectSSH, sshBin, sshSHA, portableSSHOfficialKeyID, officialPriv)
	}) {
		return
	}

	// 路径二：官方 Ed25519 签名市场包 v1.1.0（真实禁网 SandboxLauncher 独立子进程 + 租约回收闭环）。
	if !t.Run("Path2_OfficialSignedSandbox_v1_1_0", func(t *testing.T) {
		installOfficialSignedPlumePlugin(t, pluginsDir, officialSSHV11, sshBin, sshSHA, nil, portableSSHOfficialKeyID, officialPriv)
		e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync for official plume.ssh@1.1.0")

		extPID := assertOfficialMarketSupersedesBuiltin(t, rt, opsssh.PluginID, "1.1.0")
		if extPID <= 0 || extPID == os.Getpid() {
			t.Fatalf("expected independent sandbox subprocess PID, got %d", extPID)
		}
		if sshSnap, ok := findCatalogSnapshotEntry(rt, opsssh.PluginID); ok {
			for _, sl := range sshSnap.UISlots {
				if sl.ID == opsssh.RailPageID || sl.ID == sshSidebarSlotID {
					t.Fatalf("external market ssh must strip empty-entry page & paired page_sidebar, got %+v", sshSnap.UISlots)
				}
			}
		}
		// 路径一内置实例被市场 v1.1.0 热接替停机后，其旧代际活跃 SSH 连接必须经 RevokeLease 自动回收。
		e2eWaitUntil(t, 5*time.Second, "Path1 builtin SSH connection reclaimed on market supersede", func() bool {
			return sshSrv.activeConnCount() == 0
		})

		_, settingsGen, err := rt.MountUI(ctx, opsssh.PluginID, pluginapi.UIMountRequest{
			Kind:      pluginapi.UISlotNativeSettings,
			SurfaceID: sshSettingsSlotID,
			SlotID:    sshSettingsSlotID,
			MountSeq:  1,
		})
		e2eMust(t, err, "mount market v1.1.0 native_settings slot")
		recordTestSurfaceMount(rt, opsssh.PluginID, sshSettingsSlotID, settingsGen, 1)

		// 验证 v1.0.0 写入加密 Vault 的主机无缝承接且零明文密码出线。
		assertSSHSessionsToolSanitized(t, ctx, rt, agentReg, testSessID, workDir, "call-ssh-sessions-m1", savedHostID, savedHostName, 0, "Path2_Market_PreConnect")
		stateBefore := invokeUIRPCJSON[pluginapi.TerminalSessionStateRequest, pluginapi.TerminalSessionStateResponse](
			t, ctx, rt, opsssh.PluginID, sshSettingsSlotID, testSessID, pluginapi.TerminalSessionRPCState,
			pluginapi.TerminalSessionStateRequest{},
		)
		rawStateBefore, err := json.Marshal(stateBefore)
		e2eMust(t, err, "marshal market pre-connect state")
		assertNoSecretLeak(t, "market v1.1.0 state", string(rawStateBefore), portabilityTestSSHPassword)
		if stateBefore.TotalHosts < 2 {
			t.Fatalf("market v1.1.0 must inherit persisted Vault hosts (>=2), got %d", stateBefore.TotalHosts)
		}

		// KnownHosts 已在路径一持久化，外部禁网子进程下直接建连成功（HostKeyUnknown=false）。
		connResp := invokeUIRPCJSON[pluginapi.SSHConnectRequest, pluginapi.SSHConnectResponse](
			t, ctx, rt, opsssh.PluginID, sshSettingsSlotID, testSessID, pluginapi.TerminalSessionRPCConnect,
			pluginapi.SSHConnectRequest{HostID: savedHostID, Cols: 110, Rows: 32},
		)
		if connResp.HostKeyUnknown || !connResp.Session.Connected || connResp.Session.ConnectionID == "" {
			t.Fatalf("expected direct SSH connect in market v1.1.0 with persisted KnownHosts, got %+v", connResp)
		}
		connID := connResp.Session.ConnectionID

		marketGen, alive := rt.Host().InstanceGen(opsssh.PluginID)
		if !alive || marketGen == 0 {
			t.Fatalf("expected active market InstanceGen > 0, got gen=%d alive=%v", marketGen, alive)
		}
		att, err := sshSvc.AttachTerminal(ctx, sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: marketGen}, connID)
		e2eMust(t, err, "AttachTerminal market v1.1.0")
		defer att.Detach()

		assertPTYEchoAndResize(t, att.PTY, sshSrv, "ping-sandbox-v11\n", "echo:ping-sandbox-v11", 136, 44)

		assertSSHRunWithEditedApproval(
			t, ctx, rt, agentReg, sshSrv, sshSettingsSlotID, testSessID, workDir, connID, savedHostID,
			"call-ssh-run-m1",
			"echo proposed-sandbox-v11",
			"echo edited-sandbox-v11-approved",
			"Path2_Sandbox_v1_1_0",
		)

		assertSSHModelContextIntercept(t, ctx, agentReg, testSessID, workDir, connID, savedHostID, savedHostName, "Path2_Sandbox_v1_1_0")
		assertSSHNonOwnerSessionRejected(t, ctx, rt, agentReg, normalSessID, workDir, connID, "Path2_Sandbox_v1_1_0")

		dlDir := assertSFTPEndToEnd(t, ctx, rt, sshSvc, sshSrv, sshSettingsSlotID, testSessID, connID, "sandbox-v11", "Path2_Sandbox_v1_1_0")

		// 在活跃 SSH 连接、PTY 与 SFTP 均已工作时，实测外部插件子进程外出网络连接数严格为 0。
		assertPluginZeroOutboundNetwork(t, extPID, observingLauncher, sshSrv, canarySrv, hostSSHConnects.Load())

		// 租约撤销/停用回收验证：同时构造活跃连接 + TerminalAttachment + 在途 SFTP 下载 + 滞留 ssh_run 审批，
		// 停用 v1.1.0 后断言 5 项资源全部即时回收且零协程/连接泄漏。
		// 为确保 SFTP 下载跨越多个 32 KiB 数据块以便在 chunk 2 门控，先在服务端准备 128 KiB 文件。
		revokeFileName := "sandbox-revoke-stream.bin"
		e2eWriteFile(t, filepath.Join(sshSrv.sftpRoot, revokeFileName), bytes.Repeat([]byte("R"), 128*1024), 0o600)

		firstReadSeen := make(chan struct{})
		releaseRead := make(chan struct{})
		var readOnce, releaseReadOnce sync.Once
		unlockRead := func() {
			releaseReadOnce.Do(func() {
				close(releaseRead)
			})
		}
		defer unlockRead()
		sshSrv.setSFTPHooks(nil, func(offset int64, _ int) {
			if offset > 0 {
				readOnce.Do(func() { close(firstReadSeen) })
				<-releaseRead
			}
		})
		defer sshSrv.setSFTPHooks(nil, nil)

		inflightDL := invokeUIRPCJSON[pluginapi.SSHDownloadRequest, pluginapi.SSHTransferView](
			t, ctx, rt, opsssh.PluginID, sshSettingsSlotID, testSessID, pluginapi.TerminalSessionRPCSFTPDownload,
			pluginapi.SSHDownloadRequest{
				ConnectionID: connID,
				RemotePath:   "/" + revokeFileName,
				LocalDir:     dlDir,
				Wait:         false,
			},
		)
		readTm := time.NewTimer(5 * time.Second)
		defer readTm.Stop()
		select {
		case <-firstReadSeen:
		case <-readTm.C:
			t.Fatal("timed out waiting for in-flight SFTP download to enter chunk 2 before disable")
		}

		// 并发发起一条滞留待审批的 ssh_run 工具调用。
		runTool, ok := agentReg.LookupFor(testSessID, opsssh.PluginID+"/"+opsssh.ToolNameRun, rt.ToolFilter())
		if !ok {
			t.Fatal("expected ssh_run registered before disable cleanup test")
		}
		pendingArgs, err := json.Marshal(map[string]any{
			"session_id":  connID,
			"command":     "echo pending-approval-before-disable",
			"timeout_sec": 30,
		})
		e2eMust(t, err, "marshal pending ssh_run args")
		pendingRunCh := make(chan agent.ToolOutput, 1)
		go func() {
			pendingRunCh <- runTool.Execute(ctx, &agent.ToolContext{
				CallID:     "call-ssh-run-revoke",
				SessionID:  testSessID,
				IsTopLevel: true,
				Scope:      workspace.Scope{CWD: workDir},
			}, pendingArgs)
		}()

		var pendingApprovalID string
		e2eWaitUntil(t, 5*time.Second, "pending ssh_run approval registered in host ApprovalGate", func() bool {
			items := sshSvc.Gate().Pending()
			for _, item := range items {
				if item.ConnectionID == connID && item.ProposedCommand == "echo pending-approval-before-disable" {
					pendingApprovalID = item.ApprovalID
					return true
				}
			}
			return false
		})

		// 停用 v1.1.0：同时触发实例停止 RevokeLease 与停用 RevokePlugin 回收闭环。
		e2eMust(t, rt.SetPluginEnabled(ctx, opsssh.PluginID, false), "disable plume.ssh v1.1.0")

		// 1) 外部子进程 PID 归零且 OS 进程已退出。
		e2eWaitUntil(t, 8*time.Second, "plume.ssh v1.1.0 external PID reclaimed to 0 on disable", func() bool {
			pid, running := rt.Host().RunningPID(opsssh.PluginID)
			return !running && pid == 0 && !isDesktopTestPIDAlive(extPID)
		})

		// 2) TerminalAttachment.Done 立即关闭。
		doneTm := time.NewTimer(3 * time.Second)
		defer doneTm.Stop()
		select {
		case <-att.Done:
		case <-doneTm.C:
			t.Fatal("TerminalAttachment.Done was not closed immediately after disabling v1.1.0")
		}

		// 3) 关联活跃 SSH 连接立即关闭（连接池与回环服务端均归零）。
		if _, stillLive := sshSvc.Pool().Get(connID); stillLive {
			t.Fatalf("SSH connection %s must be removed from Pool on disable", connID)
		}
		e2eWaitUntil(t, 5*time.Second, "loopback SSH server active connections drop to 0 after disable", func() bool {
			return sshSrv.activeConnCount() == 0
		})

		// 4) 在途 SFTP 传输立即取消（客户端先因 context 取消返回 TransferCanceled，随后释放服务端钩子退出）。
		waitXferCtx, waitXferStop := context.WithTimeout(ctx, 5*time.Second)
		defer waitXferStop()
		revokedXfer, err := sshSvc.WaitTransfer(waitXferCtx, inflightDL.TransferID)
		e2eMust(t, err, "WaitTransfer after disable")
		unlockRead()
		sshSrv.setSFTPHooks(nil, nil)
		if revokedXfer.State != sshhost.TransferCanceled || string(revokedXfer.State) != "cancelled" {
			t.Fatalf("in-flight SFTP transfer must transition to cancelled on disable, got %+v", revokedXfer)
		}

		// 5) 滞留 ssh_run 审批立即被拒绝并返回。
		runTm := time.NewTimer(5 * time.Second)
		defer runTm.Stop()
		select {
		case out := <-pendingRunCh:
			if !out.IsError {
				t.Fatalf("pending ssh_run must return error/denied on disable, got %+v", out)
			}
		case <-runTm.C:
			t.Fatal("pending ssh_run goroutine leaked and did not return after disable")
		}
		if cnt := sshSvc.Gate().PendingCount(); cnt != 0 {
			t.Fatalf("ApprovalGate must have 0 pending approvals after disable, got %d", cnt)
		}
		if rec, found := sshSvc.Gate().Record(pendingApprovalID); !found ||
			(rec.Status != sshhost.ApprovalDenied && rec.Status != sshhost.ApprovalCanceled) ||
			rec.FinalCommand != "" {
			// 因为停用插件会并发取消在途 capability RPC 与执行 RevokeLease/RevokePlugin，
			// 所以滞留审批终态在 ApprovalDenied 与 ApprovalCanceled 之间合法收敛，且绝不可进入批准或执行态。
			t.Fatalf("expected approval %s rejected/canceled with empty FinalCommand after disable, got found=%v rec=%+v", pendingApprovalID, found, rec)
		}
		select {
		case leakedCmd := <-sshSrv.execCmds:
			t.Fatalf("disabled pending ssh_run must never execute remotely, got %q", leakedCmd)
		default:
		}
		if !sshSvc.IsLeaseRevoked(sshhost.Lease{PluginID: opsssh.PluginID, InstanceGen: marketGen}) {
			t.Fatalf("expected market generation %d lease to be marked revoked after disable", marketGen)
		}
	}) {
		return
	}

	// 路径三：第三方未授权密钥伪造 v2.0.0 拒载 + 卸载官方市场包后无损回落内置 v1.0.0。
	t.Run("Path3_ThirdPartyRejectAndBuiltinFallback", func(t *testing.T) {
		e2eMust(t, rt.SetPluginEnabled(ctx, opsssh.PluginID, true), "re-enable plume.ssh before Path 3")
		assertOfficialMarketSupersedesBuiltin(t, rt, opsssh.PluginID, "1.1.0")

		// 安装第三方未授权密钥（AllowReservedPlume=false）签名的伪造 plume.ssh@2.0.0（成对剔除空入口大页与侧栏），断言拒绝接替并回落内置 v1.0.0。
		_, spoofSSHV2 := opsssh.NewServer(pluginapi.Identity{
			ID:      opsssh.PluginID,
			Version: "2.0.0",
			API:     pluginapi.V2_2Range,
		})
		spoofSSHV2 = stripExternalEmptyMountableSlots(spoofSSHV2)
		installOfficialSignedPlumePlugin(t, pluginsDir, spoofSSHV2, sshBin, sshSHA, nil, portableSSHThirdPartyKeyID, thirdPartyPriv)
		e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after installing third-party forged v2.0.0")

		assertFallbackToBuiltinInProcess(t, rt, opsssh.PluginID, "1.0.0")
		assertForgedBuiltinNamespaceRejected(t, rt, portableSpoofSSHID)
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("third-party forged v2.0.0 must launch 0 external procs, got %+v", stats)
		}

		// 重装官方 v1.1.0 验证恢复接替且仍严格 AllowNetwork=false，随后卸载市场包验证无损回落内置 v1.0.0。
		installOfficialSignedPlumePlugin(t, pluginsDir, officialSSHV11, sshBin, sshSHA, nil, portableSSHOfficialKeyID, officialPriv)
		e2eMust(t, rt.RefreshAndSync(ctx), "re-install official v1.1.0 before uninstall fallback")
		reinstalledPID := assertOfficialMarketSupersedesBuiltin(t, rt, opsssh.PluginID, "1.1.0")
		assertPluginZeroOutboundNetwork(t, reinstalledPID, observingLauncher, sshSrv, canarySrv, hostSSHConnects.Load())

		e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, opsssh.PluginID)), "uninstall official market plume.ssh")
		e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, portableSpoofSSHID)), "remove forged spoof plugin dir")
		e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after uninstalling market packages")

		assertFallbackToBuiltinInProcess(t, rt, opsssh.PluginID, "1.0.0")
		assertCatalogPhaseReady(t, rt, opsssh.PluginID, pluginhost.OriginBuiltin)
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("expected 0 external RunningProcs after uninstall fallback, got %+v", stats)
		}
		entry, found := e2eFindEntry(rt, opsssh.PluginID)
		if !found || len(entry.Shadows) != 0 {
			t.Fatalf("expected plume.ssh Shadows cleared after uninstall, found=%v shadows=%v", found, entry.Shadows)
		}

		// 验证回落内置 v1.0.0 后 ssh_sessions 与建连/断开主链路持续可用且零密码泄露。
		assertSSHSessionsToolSanitized(t, ctx, rt, agentReg, testSessID, workDir, "call-ssh-sessions-fb", savedHostID, savedHostName, 0, "Path3_Fallback_Builtin")

		fbConn := invokeUIRPCJSON[pluginapi.SSHConnectRequest, pluginapi.SSHConnectResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCConnect,
			pluginapi.SSHConnectRequest{HostID: savedHostID, Cols: 100, Rows: 30},
		)
		if fbConn.HostKeyUnknown || !fbConn.Session.Connected || fbConn.Session.ConnectionID == "" {
			t.Fatalf("fallback builtin v1.0.0 connect failed: %+v", fbConn)
		}
		assertSSHSessionsToolSanitized(t, ctx, rt, agentReg, testSessID, workDir, "call-ssh-sessions-fb-live", savedHostID, savedHostName, 1, "Path3_Fallback_Builtin_Live")

		discResp := invokeUIRPCJSON[pluginapi.SSHDisconnectRequest, pluginapi.TerminalSessionActionResponse](
			t, ctx, rt, opsssh.PluginID, opsssh.RailPageID, testSessID, pluginapi.TerminalSessionRPCDisconnect,
			pluginapi.SSHDisconnectRequest{ConnectionID: fbConn.Session.ConnectionID},
		)
		if !discResp.OK {
			t.Fatalf("fallback builtin v1.0.0 disconnect failed: %+v", discResp)
		}

		// 最终全链路总核：回环连接全归宿主，canary 零连接。
		if len(observingLauncher.launchesFor(opsssh.PluginID)) == 0 {
			t.Fatal("final audit failed: expected external process launches")
		}
		if sshSrv.acceptedCount() != hostSSHConnects.Load() {
			t.Fatalf("final audit mismatch: loopback SSH accepts (%d) != host Connect count (%d)", sshSrv.acceptedCount(), hostSSHConnects.Load())
		}
		if canarySrv.acceptedCount() != 0 {
			t.Fatalf("final audit failed: canary listener received %d connections", canarySrv.acceptedCount())
		}
	})
}
