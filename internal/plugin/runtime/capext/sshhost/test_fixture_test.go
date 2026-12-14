// test_fixture_test.go 提供基于 golang.org/x/crypto/ssh 的本地回环 SSH 与 SFTP v3 测试服务端夹具（零 time.Sleep）。
package sshhost

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type testSSHServer struct {
	addr     string
	host     string
	port     int
	signer   ssh.Signer
	fp       string
	ln       net.Listener
	sftpRoot string

	mu            sync.Mutex
	activeConns   map[net.Conn]struct{}
	resized       chan [2]int
	execCmds      chan string
	execHandler   func(cmd string, abort <-chan struct{}) (string, int)
	sftpWriteHook func(offset int64, n int)
	sftpReadHook  func(offset int64, n int)
}

func startTestSSHServer(t *testing.T, password string) *testSSHServer {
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
	srv := &testSSHServer{
		addr:        ln.Addr().String(),
		host:        host,
		port:        port,
		signer:      signer,
		fp:          ssh.FingerprintSHA256(signer.PublicKey()),
		ln:          ln,
		sftpRoot:    t.TempDir(),
		activeConns: map[net.Conn]struct{}{},
		resized:     make(chan [2]int, 16),
		execCmds:    make(chan string, 32),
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

func (s *testSSHServer) rotateHostKey(t *testing.T) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.signer = signer
	s.fp = ssh.FingerprintSHA256(signer.PublicKey())
	s.mu.Unlock()
}

func (s *testSSHServer) setExecHandler(fn func(cmd string, abort <-chan struct{}) (string, int)) {
	s.mu.Lock()
	s.execHandler = fn
	s.mu.Unlock()
}

func (s *testSSHServer) setSFTPHooks(onWrite, onRead func(offset int64, n int)) {
	s.mu.Lock()
	s.sftpWriteHook = onWrite
	s.sftpReadHook = onRead
	s.mu.Unlock()
}

func (s *testSSHServer) dropActiveConns() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.activeConns))
	for c := range s.activeConns {
		conns = append(conns, c)
	}
	s.activeConns = map[net.Conn]struct{}{}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (s *testSSHServer) handleConn(raw net.Conn, passCheck func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error)) {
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

func (s *testSSHServer) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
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
						chunk := string(buf[:n])
						if rawCode, ok := strings.CutPrefix(strings.TrimSpace(chunk), "__exit:"); ok {
							code, _ := strconv.Atoi(rawCode)
							var status [4]byte
							binary.BigEndian.PutUint32(status[:], uint32(code))
							_, _ = ch.SendRequest("exit-status", false, status[:])
							_ = ch.Close()
							return
						}
						_, _ = ch.Write([]byte("echo:" + chunk))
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

func (s *testSSHServer) serveMiniSFTP(rw io.ReadWriteCloser) {
	defer func() { _ = rw.Close() }()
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
			pB, _, _ := readBytes(body, 0)
			info, err := os.Stat(resolve(string(pB)))
			if err != nil {
				sendStatus(id, fxNoSuchFile, err.Error())
				continue
			}
			mode := uint32(0o100644)
			if info.IsDir() {
				mode = 0o040755
			}
			var b []byte
			b = append(b, fxpAttrs)
			b = binary.BigEndian.AppendUint32(b, id)
			b = binary.BigEndian.AppendUint32(b, attrSize|attrPermissions)
			b = binary.BigEndian.AppendUint64(b, uint64(info.Size()))
			b = binary.BigEndian.AppendUint32(b, mode)
			sendPkt(b)
		case fxpOpen:
			pB, off, _ := readBytes(body, 0)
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
			hB, off, _ := readBytes(body, 0)
			fileOff := int64(binary.BigEndian.Uint64(body[off : off+8]))
			data, _, _ := readBytes(body, off+8)
			s.mu.Lock()
			hook := s.sftpWriteHook
			s.mu.Unlock()
			if hook != nil {
				hook(fileOff, len(data))
			}
			f := handles[string(hB)].(*os.File)
			if _, err := f.WriteAt(data, fileOff); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		case fxpRead:
			hB, off, _ := readBytes(body, 0)
			fileOff := int64(binary.BigEndian.Uint64(body[off : off+8]))
			want := int(binary.BigEndian.Uint32(body[off+8 : off+12]))
			s.mu.Lock()
			hook := s.sftpReadHook
			s.mu.Unlock()
			if hook != nil {
				hook(fileOff, want)
			}
			f := handles[string(hB)].(*os.File)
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
			pB, _, _ := readBytes(body, 0)
			h := strconv.Itoa(nextH)
			nextH++
			handles[h] = resolve(string(pB))
			var b []byte
			b = append(b, fxpHandle)
			b = binary.BigEndian.AppendUint32(b, id)
			b = appendStr(b, h)
			sendPkt(b)
		case fxpReaddir:
			hB, _, _ := readBytes(body, 0)
			hk := string(hB)
			if dirDone[hk] {
				sendStatus(id, fxEOF, "eof")
				continue
			}
			dirDone[hk] = true
			ents, err := os.ReadDir(handles[hk].(string))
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
				b = appendStr(b, e.Name())
				b = appendStr(b, e.Name())
				b = binary.BigEndian.AppendUint32(b, attrSize|attrPermissions)
				b = binary.BigEndian.AppendUint64(b, uint64(info.Size()))
				b = binary.BigEndian.AppendUint32(b, mode)
			}
			sendPkt(b)
		case fxpClose:
			hB, _, _ := readBytes(body, 0)
			if f, ok := handles[string(hB)].(*os.File); ok {
				_ = f.Close()
			}
			delete(handles, string(hB))
			sendStatus(id, fxOK, "ok")
		case fxpRename:
			oldB, off, _ := readBytes(body, 0)
			newB, _, _ := readBytes(body, off)
			if err := os.Rename(resolve(string(oldB)), resolve(string(newB))); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		case fxpRemove:
			pB, _, _ := readBytes(body, 0)
			if err := os.Remove(resolve(string(pB))); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		case fxpRmdir:
			pB, _, _ := readBytes(body, 0)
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

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	if cond() {
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatalf("等待条件超时: %s", desc)
		case <-tick.C:
			if cond() {
				return
			}
		}
	}
}
