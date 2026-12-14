package capext

import (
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"golang.org/x/crypto/ssh"

	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/plugin/runtime/capimpl"
)

type capTestSSHServer struct {
	addr     string
	host     string
	port     int
	signer   ssh.Signer
	fp       string
	ln       net.Listener
	sftpRoot string

	mu            sync.Mutex
	execCmds      chan string
	execHandler   func(cmd string) (string, int)
	sftpWriteHook func(offset int64, n int)
}

func startCapTestSSHServer(t *testing.T, password string) *capTestSSHServer {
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
	srv := &capTestSSHServer{
		addr:     ln.Addr().String(),
		host:     host,
		port:     port,
		signer:   signer,
		fp:       ssh.FingerprintSHA256(signer.PublicKey()),
		ln:       ln,
		sftpRoot: t.TempDir(),
		execCmds: make(chan string, 32),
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

func (s *capTestSSHServer) rotateHostKey(t *testing.T) {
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

func (s *capTestSSHServer) setExecHandler(fn func(cmd string) (string, int)) {
	s.mu.Lock()
	s.execHandler = fn
	s.mu.Unlock()
}

func (s *capTestSSHServer) setSFTPWriteHook(fn func(offset int64, n int)) {
	s.mu.Lock()
	s.sftpWriteHook = fn
	s.mu.Unlock()
}

func (s *capTestSSHServer) handleConn(raw net.Conn, passCheck func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error)) {
	s.mu.Lock()
	signer := s.signer
	s.mu.Unlock()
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

func (s *capTestSSHServer) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	for req := range reqs {
		switch req.Type {
		case "pty-req", "window-change":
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
					out, code = handler(cmd)
				}
				_, _ = ch.Write([]byte(out))
				var st [4]byte
				binary.BigEndian.PutUint32(st[:], uint32(code))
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

func (s *capTestSSHServer) serveSFTP(rw io.ReadWriteCloser) {
	defer func() { _ = rw.Close() }()
	const (
		fxpInit     = 1
		fxpVersion  = 2
		fxpOpen     = 3
		fxpClose    = 4
		fxpRead     = 5
		fxpWrite    = 6
		fxpOpendir  = 11
		fxpReaddir  = 12
		fxpRemove   = 13
		fxpRmdir    = 15
		fxpRealpath = 16
		fxpStat     = 17
		fxpRename   = 18
		fxpStatus   = 101
		fxpHandle   = 102
		fxpData     = 103
		fxpName     = 104
		fxpAttrs    = 105
		fxOK        = 0
		fxEOF       = 1
		fxNoSuch    = 2
		fxFailure   = 4
		fxfWrite    = 0x02
		attrSize    = 0x01
		attrPerms   = 0x04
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
			f := handles[string(hB)].(*os.File)
			if _, err := f.WriteAt(data, fileOff); err != nil {
				sendStatus(id, fxFailure, err.Error())
			} else {
				sendStatus(id, fxOK, "ok")
			}
		case fxpRead:
			hB, off := readBytes(body, 0)
			fileOff := int64(binary.BigEndian.Uint64(body[off : off+8]))
			want := int(binary.BigEndian.Uint32(body[off+8 : off+12]))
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
			b = binary.BigEndian.AppendUint32(b, uint32(n))
			b = append(b, buf[:n]...)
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
				b = binary.BigEndian.AppendUint32(b, attrSize|attrPerms)
				b = binary.BigEndian.AppendUint64(b, uint64(info.Size()))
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

func invokeSSH(
	t *testing.T,
	r *capimpl.Router,
	caller capgate.CallerIdentity,
	action string,
	payload any,
) (json.RawMessage, error) {
	t.Helper()
	return invokeSSHWithMeta(t, r, caller, action, "", "", payload)
}

func invokeSSHWithMeta(
	t *testing.T,
	r *capimpl.Router,
	caller capgate.CallerIdentity,
	action, callID, sessionID string,
	payload any,
) (json.RawMessage, error) {
	t.Helper()
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s payload: %v", action, err)
		}
		raw = b
	}
	return r.Invoke(context.Background(), capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapSSH,
		Action:     action,
		CallID:     callID,
		SessionID:  sessionID,
		Payload:    raw,
	})
}

func assertAPIErrorCode(t *testing.T, err error, want pluginapi.Code) {
	t.Helper()
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != want {
		t.Fatalf("expected pluginapi error code %q, got %v", want, err)
	}
}

func waitSSHCond(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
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
			t.Fatalf("timeout waiting for %s", desc)
		case <-tick.C:
			if cond() {
				return
			}
		}
	}
}

func newCapSSHTestEnv(t *testing.T) (*capimpl.Router, *sshhost.Service, *capTestSSHServer, *[]AuditEntry) {
	t.Helper()
	srv := startCapTestSSHServer(t, "s3cr3t-pass!")
	svc, err := sshhost.NewService(sshhost.ServiceOptions{
		DataDir:                  t.TempDir(),
		MetricsInterval:          10 * time.Millisecond,
		TransferProgressInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	t.Cleanup(svc.Close)

	var auditMu sync.Mutex
	var audits []AuditEntry
	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{
		SSHHost: svc,
		AuditLog: func(e AuditEntry) {
			auditMu.Lock()
			audits = append(audits, e)
			auditMu.Unlock()
		},
	})
	return r, svc, srv, &audits
}

func TestCapSSHCoreActionsTOFUApprovalEditAndSFTP(t *testing.T) {
	r, svc, srv, audits := newCapSSHTestEnv(t)
	caller := capgate.CallerIdentity{PluginID: "com.demo.ops", InstanceGen: 1}

	// 1. save_host / toggle_favorite / list_hosts 分页与上限校验 / remove_host
	raw, err := invokeSSH(t, r, caller, pluginapi.SSHActionSaveHost, pluginapi.SSHHostSaveRequest{
		Name:     "prod-01",
		Group:    "prod",
		Address:  srv.host,
		Port:     srv.port,
		User:     "ops",
		Password: "s3cr3t-pass!",
		Tags:     []string{"web"},
	})
	if err != nil {
		t.Fatalf("save_host failed: %v", err)
	}
	var hostView pluginapi.SSHHostView
	if err := json.Unmarshal(raw, &hostView); err != nil || hostView.ID == "" || !hostView.HasPassword {
		t.Fatalf("unexpected save_host response: %s err=%v", raw, err)
	}
	if strings.Contains(string(raw), "s3cr3t-pass!") {
		t.Fatalf("save_host response must never leak password: %s", raw)
	}

	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionToggleFavorite, pluginapi.SSHHostFavoriteRequest{HostID: hostView.ID})
	if err != nil {
		t.Fatalf("toggle_favorite failed: %v", err)
	}
	var favView pluginapi.SSHHostView
	_ = json.Unmarshal(raw, &favView)
	if !favView.Favorite {
		t.Fatalf("expected Favorite=true after toggle")
	}

	// 新增 2 台辅助主机验证 list_hosts 分页
	var extraHostID string
	for i := 0; i < 2; i++ {
		raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionSaveHost, pluginapi.SSHHostSaveRequest{
			Name:     fmt.Sprintf("aux-%d", i),
			Group:    "staging",
			Address:  "127.0.0.1",
			Port:     2200 + i,
			User:     "ops",
			Password: "p2",
		})
		if err != nil {
			t.Fatalf("save aux host: %v", err)
		}
		var hv pluginapi.SSHHostView
		_ = json.Unmarshal(raw, &hv)
		extraHostID = hv.ID
	}

	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionListHosts, pluginapi.SSHHostListRequest{Offset: 0, Limit: 2})
	if err != nil {
		t.Fatalf("list_hosts page 0 failed: %v", err)
	}
	var hostList pluginapi.SSHHostListResponse
	_ = json.Unmarshal(raw, &hostList)
	if hostList.Total != 3 || len(hostList.Items) != 2 || !hostList.HasMore || hostList.Items[0].ID != hostView.ID {
		t.Fatalf("unexpected paginated list_hosts: %+v", hostList)
	}
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionListHosts, pluginapi.SSHHostListRequest{Limit: pluginapi.MaxViewListLimit + 1})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument)

	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionRemoveHost, pluginapi.SSHHostRemoveRequest{HostID: extraHostID}); err != nil {
		t.Fatalf("remove_host failed: %v", err)
	}
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionRemoveHost, pluginapi.SSHHostRemoveRequest{HostID: "host-missing"})
	assertAPIErrorCode(t, err, pluginapi.CodeNotFound)

	// 2. TOFU 未知公钥 -> SSHConnectResponse{HostKeyUnknown: true}（无 error）-> trust_host_key -> 建连成功
	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{
		HostID: hostView.ID, Cols: 100, Rows: 30,
	})
	if err != nil {
		t.Fatalf("connect on unknown host key must return TOFU challenge without error, got: %v", err)
	}
	var connResp pluginapi.SSHConnectResponse
	if err := json.Unmarshal(raw, &connResp); err != nil {
		t.Fatalf("decode connect TOFU response: %v", err)
	}
	if !connResp.HostKeyUnknown || connResp.Fingerprint != srv.fp || connResp.Addr != srv.addr || connResp.KeyType == "" {
		t.Fatalf("unexpected TOFU challenge: %+v (want fp=%s addr=%s)", connResp, srv.fp, srv.addr)
	}

	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionTrustHostKey, pluginapi.SSHTrustHostKeyRequest{
		HostID:      hostView.ID,
		Addr:        connResp.Addr,
		KeyType:     connResp.KeyType,
		Fingerprint: connResp.Fingerprint,
	}); err != nil {
		t.Fatalf("trust_host_key failed: %v", err)
	}

	// 同地址试图用不同指纹覆盖须拒绝（CodePermissionDenied）
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionTrustHostKey, pluginapi.SSHTrustHostKeyRequest{
		HostID:      hostView.ID,
		Addr:        connResp.Addr,
		KeyType:     connResp.KeyType,
		Fingerprint: "SHA256:tampered-fingerprint",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{
		HostID: hostView.ID, Cols: 100, Rows: 30,
	})
	if err != nil {
		t.Fatalf("connect after trust failed: %v", err)
	}
	connResp = pluginapi.SSHConnectResponse{}
	_ = json.Unmarshal(raw, &connResp)
	if connResp.HostKeyUnknown || !connResp.Session.Connected || connResp.Session.ConnectionID == "" {
		t.Fatalf("unexpected connected response: %+v", connResp)
	}
	connID := connResp.Session.ConnectionID

	// list_sessions
	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionListSessions, map[string]any{})
	if err != nil {
		t.Fatalf("list_sessions failed: %v", err)
	}
	var sessList pluginapi.SSHSessionListResponse
	_ = json.Unmarshal(raw, &sessList)
	if len(sessList.Sessions) != 1 || sessList.Sessions[0].ConnectionID != connID {
		t.Fatalf("unexpected list_sessions: %+v", sessList)
	}

	// 3. run + list_approvals + resolve_approval（编辑命令二次核验 + CallID/SessionID 透传 + 输出脱敏）
	srv.setExecHandler(func(cmd string) (string, int) {
		return "executed=" + cmd + " leak=s3cr3t-pass!", 0
	})
	runDone := make(chan struct {
		raw json.RawMessage
		err error
	}, 1)
	go func() {
		out, rerr := invokeSSHWithMeta(t, r, caller, pluginapi.SSHActionRun, "call-ssh-1", "sess-root-1", pluginapi.SSHRunRequest{
			ConnectionID: connID,
			Command:      "echo original-cmd",
			TimeoutSec:   15,
			CallID:       "call-ssh-1",
		})
		runDone <- struct {
			raw json.RawMessage
			err error
		}{out, rerr}
	}()

	var approval pluginapi.SSHApprovalView
	waitSSHCond(t, 2*time.Second, "pending approval visible", func() bool {
		out, lerr := invokeSSH(t, r, caller, pluginapi.SSHActionListApprovals, map[string]any{})
		if lerr != nil {
			return false
		}
		var list pluginapi.SSHApprovalListResponse
		_ = json.Unmarshal(out, &list)
		if len(list.Approvals) == 1 {
			approval = list.Approvals[0]
			return true
		}
		return false
	})
	if approval.CallID != "call-ssh-1" || approval.SessionID != "sess-root-1" || approval.Command != "echo original-cmd" {
		t.Fatalf("unexpected approval view: %+v", approval)
	}

	// 跨租约尝试审批必须原子拒绝（CodePermissionDenied）
	otherCaller := capgate.CallerIdentity{PluginID: "com.other.plugin", InstanceGen: 1}
	_, err = invokeSSH(t, r, otherCaller, pluginapi.SSHActionResolveApproval, pluginapi.SSHApprovalResolveRequest{
		ApprovalID: approval.ApprovalID, Approved: true, EditedCommand: "echo hijacked",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	staleGenCaller := capgate.CallerIdentity{PluginID: caller.PluginID, InstanceGen: 2}
	_, err = invokeSSH(t, r, staleGenCaller, pluginapi.SSHActionResolveApproval, pluginapi.SSHApprovalResolveRequest{
		ApprovalID: approval.ApprovalID, Approved: true, EditedCommand: "echo stale",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	// 本租约改写命令并批准放行
	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionResolveApproval, pluginapi.SSHApprovalResolveRequest{
		ApprovalID:    approval.ApprovalID,
		Approved:      true,
		EditedCommand: "echo edited-safe-cmd",
	}); err != nil {
		t.Fatalf("resolve_approval failed: %v", err)
	}

	runRes := <-runDone
	if runRes.err != nil {
		t.Fatalf("run failed: %v", runRes.err)
	}
	var runResp pluginapi.SSHRunResponse
	_ = json.Unmarshal(runRes.raw, &runResp)
	if runResp.ProposedCommand != "echo original-cmd" || runResp.ExecutedCommand != "echo edited-safe-cmd" || runResp.Denied {
		t.Fatalf("unexpected run response: %+v", runResp)
	}
	if strings.Contains(runResp.Output, "s3cr3t-pass!") || !strings.Contains(runResp.Output, "[REDACTED]") {
		t.Fatalf("run output must redact host password, got: %q", runResp.Output)
	}
	if gotCmd := <-srv.execCmds; gotCmd != "echo edited-safe-cmd" {
		t.Fatalf("remote executed command mismatch: got=%q want=%q", gotCmd, "echo edited-safe-cmd")
	}

	// 拒绝审批返回 Denied=true（无 error）
	denyDone := make(chan struct {
		raw json.RawMessage
		err error
	}, 1)
	go func() {
		out, rerr := invokeSSH(t, r, caller, pluginapi.SSHActionRun, pluginapi.SSHRunRequest{
			ConnectionID: connID, Command: "rm -rf /tmp/demo",
		})
		denyDone <- struct {
			raw json.RawMessage
			err error
		}{out, rerr}
	}()
	var denyAprID string
	waitSSHCond(t, 2*time.Second, "second approval visible", func() bool {
		out, _ := invokeSSH(t, r, caller, pluginapi.SSHActionListApprovals, map[string]any{})
		var list pluginapi.SSHApprovalListResponse
		_ = json.Unmarshal(out, &list)
		if len(list.Approvals) == 1 {
			denyAprID = list.Approvals[0].ApprovalID
			return true
		}
		return false
	})
	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionResolveApproval, pluginapi.SSHApprovalResolveRequest{
		ApprovalID: denyAprID, Approved: false, RejectReason: "too risky",
	}); err != nil {
		t.Fatalf("deny approval failed: %v", err)
	}
	denyRes := <-denyDone
	if denyRes.err != nil {
		t.Fatalf("denied run must return SSHRunResponse{Denied:true}, got err=%v", denyRes.err)
	}
	var denyResp pluginapi.SSHRunResponse
	_ = json.Unmarshal(denyRes.raw, &denyResp)
	if !denyResp.Denied || !strings.Contains(denyResp.DenyReason, "too risky") {
		t.Fatalf("unexpected denied run response: %+v", denyResp)
	}

	// 4. SFTP list_files / upload / download / list_transfers / rename / delete + 路径手势守卫
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("f%d.txt", i)
		if err := os.WriteFile(filepath.Join(srv.sftpRoot, name), []byte("hello-"+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionListFiles, pluginapi.SSHFileListRequest{
		ConnectionID: connID, Path: "", Offset: 0, Limit: 2,
	})
	if err != nil {
		t.Fatalf("list_files failed: %v", err)
	}
	var fileList pluginapi.SSHFileListResponse
	_ = json.Unmarshal(raw, &fileList)
	if fileList.Total != 3 || len(fileList.Items) != 2 || !fileList.HasMore || fileList.HomeDir != "/" {
		t.Fatalf("unexpected list_files response: %+v", fileList)
	}

	localDir := t.TempDir()
	uploadFile := filepath.Join(localDir, "upload.bin")
	if err := os.WriteFile(uploadFile, []byte("payload-upload-123"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 未经手势授权的上传/下载路径必须返回 CodePermissionDenied
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionUpload, pluginapi.SSHUploadRequest{
		ConnectionID: connID, LocalPath: uploadFile, RemoteDir: "/", Wait: true,
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionDownload, pluginapi.SSHDownloadRequest{
		ConnectionID: connID, RemotePath: "/f0.txt", LocalDir: localDir, Wait: true,
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	// 授权后上传与下载（含 Wait=true 同步返回终态）
	if err := svc.AuthorizeLocalFile(caller.PluginID, uploadFile); err != nil {
		t.Fatal(err)
	}
	if err := svc.AuthorizeLocalDir(caller.PluginID, localDir); err != nil {
		t.Fatal(err)
	}
	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionUpload, pluginapi.SSHUploadRequest{
		ConnectionID: connID, LocalPath: uploadFile, RemoteDir: "/", Wait: true,
	})
	if err != nil {
		t.Fatalf("authorized upload failed: %v", err)
	}
	var upView pluginapi.SSHTransferView
	_ = json.Unmarshal(raw, &upView)
	if upView.State != "completed" || upView.BytesDone != int64(len("payload-upload-123")) {
		t.Fatalf("unexpected upload view: %+v", upView)
	}

	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionDownload, pluginapi.SSHDownloadRequest{
		ConnectionID: connID, RemotePath: "/upload.bin", LocalDir: localDir, Wait: true,
	})
	if err != nil {
		t.Fatalf("authorized download failed: %v", err)
	}
	var dlView pluginapi.SSHTransferView
	_ = json.Unmarshal(raw, &dlView)
	if dlView.State != "completed" || dlView.Direction != "download" {
		t.Fatalf("unexpected download view: %+v", dlView)
	}

	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionListTransfers, pluginapi.SSHTransferListRequest{ConnectionID: connID})
	if err != nil {
		t.Fatalf("list_transfers failed: %v", err)
	}
	var xferList pluginapi.SSHTransferListResponse
	_ = json.Unmarshal(raw, &xferList)
	if len(xferList.Transfers) != 2 {
		t.Fatalf("expected 2 transfers, got %+v", xferList.Transfers)
	}

	// rename & delete
	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionRename, pluginapi.SSHRenameRequest{
		ConnectionID: connID, OldPath: "/upload.bin", NewPath: "/renamed.bin",
	}); err != nil {
		t.Fatalf("rename failed: %v", err)
	}
	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionDelete, pluginapi.SSHDeleteRequest{
		ConnectionID: connID, RemotePath: "/renamed.bin",
	}); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	// 删除根目录 "/" 被 DTO Validate 拒绝
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionDelete, pluginapi.SSHDeleteRequest{
		ConnectionID: connID, RemotePath: "/", IsDir: true,
	})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument)

	// 5. set_metrics_active + disconnect
	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionSetMetricsActive, pluginapi.SSHMetricsActiveRequest{
		Active: true, ConnectionID: connID,
	}); err != nil {
		t.Fatalf("set_metrics_active(true) failed: %v", err)
	}
	if svc.MetricsPaused() {
		t.Fatalf("expected metrics active after set_metrics_active(true)")
	}
	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionSetMetricsActive, pluginapi.SSHMetricsActiveRequest{
		Active: false, ConnectionID: connID,
	}); err != nil {
		t.Fatalf("set_metrics_active(false) failed: %v", err)
	}
	if !svc.MetricsPaused() {
		t.Fatalf("expected metrics paused after set_metrics_active(false)")
	}

	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionDisconnect, pluginapi.SSHDisconnectRequest{ConnectionID: connID}); err != nil {
		t.Fatalf("disconnect failed: %v", err)
	}

	// 6. 主机密钥轮换后重新建连必须返回 CodePermissionDenied
	srv.rotateHostKey(t)
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{HostID: hostView.ID})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	// 7. 审计记录必须存在且不含明文密码
	if len(*audits) == 0 {
		t.Fatalf("expected audit entries for CapSSH")
	}
	for _, e := range *audits {
		if strings.Contains(FormatAuditEntry(e), "s3cr3t-pass!") {
			t.Fatalf("audit entry leaked password: %+v", e)
		}
	}
}

func TestCapSSHImportHostsAndTransferCancel(t *testing.T) {
	r, svc, srv, _ := newCapSSHTestEnv(t)
	caller := capgate.CallerIdentity{PluginID: "com.demo.import", InstanceGen: 3}

	// 构造含合法行、公式风险行与重复行的 .xlsx 文件
	xlsxBytes, err := sshhost.BuildXLSXBytes([][]string{
		{"名称", "主机地址", "端口", "用户名", "密码", "分组", "标签", "备注"},
		{"app-01", srv.host, strconv.Itoa(srv.port), "ops", "s3cr3t-pass!", "prod", "api", "ok"},
		{"=CMD()", "10.0.0.2", "22", "root", "pass", "prod", "", "formula"},
	})
	if err != nil {
		t.Fatal(err)
	}
	xlsxPath := filepath.Join(t.TempDir(), "hosts.xlsx")
	if err := os.WriteFile(xlsxPath, xlsxBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// 未授权路径导入必须被拒绝（CodePermissionDenied）
	_, err = invokeSSH(t, r, caller, pluginapi.SSHActionImportHosts, pluginapi.SSHHostImportRequest{
		FilePath: xlsxPath, Commit: false,
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	// 授权后预览 + 提交，响应绝不含密码
	if err := svc.AuthorizeLocalFile(caller.PluginID, xlsxPath); err != nil {
		t.Fatal(err)
	}
	raw, err := invokeSSH(t, r, caller, pluginapi.SSHActionImportHosts, pluginapi.SSHHostImportRequest{
		FilePath: xlsxPath, Commit: true,
	})
	if err != nil {
		t.Fatalf("authorized import_hosts failed: %v", err)
	}
	if strings.Contains(string(raw), "s3cr3t-pass!") {
		t.Fatalf("import_hosts response leaked password: %s", raw)
	}
	var impResp pluginapi.SSHHostImportResponse
	_ = json.Unmarshal(raw, &impResp)
	if impResp.ValidCount != 1 || impResp.FormulaCount != 1 || impResp.Imported != 1 || impResp.Skipped != 1 {
		t.Fatalf("unexpected import_hosts response: %+v", impResp)
	}

	// 结构化行导入预览与提交（重复端点自动跳过）
	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionImportHosts, pluginapi.SSHHostImportRequest{
		Rows: []pluginapi.SSHHostImportRow{
			{Name: "dup-app", Address: srv.host, Port: srv.port, User: "ops", Password: "p1"},
			{Name: "fresh-02", Address: "198.51.100.22", Port: 22, User: "admin", Password: "p2"},
		},
		Commit: true,
	})
	if err != nil {
		t.Fatalf("structured import_hosts failed: %v", err)
	}
	impResp = pluginapi.SSHHostImportResponse{}
	_ = json.Unmarshal(raw, &impResp)
	if impResp.DuplicateCount != 1 || impResp.ValidCount != 1 || impResp.Imported != 1 || impResp.Skipped != 1 {
		t.Fatalf("unexpected structured import response: %+v", impResp)
	}

	// 测试在途 SFTP 上传 cancel_transfer
	hosts := svc.Store().ListPublic("", "app-01")
	if len(hosts) != 1 {
		t.Fatalf("expected imported app-01 host, got %+v", hosts)
	}
	if err := svc.Store().TrustHostKeyIfAbsent(srv.addr, srv.signer.PublicKey().Type(), srv.fp); err != nil {
		t.Fatal(err)
	}
	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{HostID: hosts[0].ID})
	if err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	var connResp pluginapi.SSHConnectResponse
	_ = json.Unmarshal(raw, &connResp)
	connID := connResp.Session.ConnectionID

	bigFile := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(bigFile, make([]byte, 128*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.AuthorizeLocalFile(caller.PluginID, bigFile); err != nil {
		t.Fatal(err)
	}
	firstChunkStarted := make(chan struct{})
	releaseWrite := make(chan struct{})
	var once sync.Once
	srv.setSFTPWriteHook(func(_ int64, _ int) {
		once.Do(func() { close(firstChunkStarted) })
		<-releaseWrite
	})
	defer close(releaseWrite)

	raw, err = invokeSSH(t, r, caller, pluginapi.SSHActionUpload, pluginapi.SSHUploadRequest{
		ConnectionID: connID, LocalPath: bigFile, RemoteDir: "/", Wait: false,
	})
	if err != nil {
		t.Fatalf("async upload failed: %v", err)
	}
	var upView pluginapi.SSHTransferView
	_ = json.Unmarshal(raw, &upView)
	<-firstChunkStarted

	// 跨租约取消必须返回 CodePermissionDenied
	_, err = invokeSSH(t, r, capgate.CallerIdentity{PluginID: "com.other", InstanceGen: 1}, pluginapi.SSHActionCancelTransfer, pluginapi.SSHCancelTransferRequest{
		TransferID: upView.TransferID,
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	// 本租约取消成功且状态变为 cancelled
	if _, err := invokeSSH(t, r, caller, pluginapi.SSHActionCancelTransfer, pluginapi.SSHCancelTransferRequest{
		TransferID: upView.TransferID,
	}); err != nil {
		t.Fatalf("cancel_transfer failed: %v", err)
	}
	waitSSHCond(t, 2*time.Second, "transfer cancelled", func() bool {
		out, _ := invokeSSH(t, r, caller, pluginapi.SSHActionListTransfers, pluginapi.SSHTransferListRequest{TransferID: upView.TransferID})
		var list pluginapi.SSHTransferListResponse
		_ = json.Unmarshal(out, &list)
		return len(list.Transfers) == 1 && list.Transfers[0].State == "cancelled"
	})
}

func TestCapSSHLeasePreCheckInFlightRollbackAndRevokeCleanup(t *testing.T) {
	srv := startCapTestSSHServer(t, "pass-lease")
	caller := capgate.CallerIdentity{PluginID: "com.demo.lease", InstanceGen: 9}

	setupHost := func(t *testing.T, svc *sshhost.Service) string {
		t.Helper()
		pub, err := svc.Store().Upsert(sshhost.HostInput{
			Name: "lease-host", Address: srv.host, Port: srv.port, User: "ops", Password: "pass-lease",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Store().TrustHostKeyIfAbsent(srv.addr, srv.signer.PublicKey().Type(), srv.fp); err != nil {
			t.Fatal(err)
		}
		return pub.ID
	}

	// 1. 缺省空 PluginID 返回 CodePermissionDenied
	svc0, err := sshhost.NewService(sshhost.ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc0.Close()
	r0 := capimpl.New(capimpl.Config{})
	RegisterAll(r0, Deps{SSHHost: svc0})
	_, err = invokeSSH(t, r0, capgate.CallerIdentity{}, pluginapi.SSHActionListHosts, map[string]any{})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied)

	// 2. 前置准入登记返回 false -> CodeProcessExited 且零连接残留
	svcPre, err := sshhost.NewService(sshhost.ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svcPre.Close()
	hidPre := setupHost(t, svcPre)
	rPre := capimpl.New(capimpl.Config{})
	RegisterAll(rPre, Deps{
		SSHHost: svcPre,
		RegisterInstanceCleanup: func(string, uint64, string, func()) bool {
			return false
		},
	})
	_, err = invokeSSH(t, rPre, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{HostID: hidPre})
	assertAPIErrorCode(t, err, pluginapi.CodeProcessExited)
	if len(svcPre.Pool().ListSnapshots()) != 0 {
		t.Fatalf("pre-check rejected connect must leave 0 live sessions")
	}

	// 3. 建连在途期间实例被撤销：第一次准入返回 true、第二次复检返回 false -> 立即回滚断开并返 CodeProcessExited
	svcFlight, err := sshhost.NewService(sshhost.ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svcFlight.Close()
	hidFlight := setupHost(t, svcFlight)
	var regCalls atomic.Int32
	rFlight := capimpl.New(capimpl.Config{})
	RegisterAll(rFlight, Deps{
		SSHHost: svcFlight,
		RegisterInstanceCleanup: func(_ string, _ uint64, key string, _ func()) bool {
			if key != sshLeaseCleanupKey {
				t.Errorf("unexpected cleanup key %q", key)
			}
			return regCalls.Add(1) == 1
		},
	})
	_, err = invokeSSH(t, rFlight, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{HostID: hidFlight})
	assertAPIErrorCode(t, err, pluginapi.CodeProcessExited)
	if len(svcFlight.Pool().ListSnapshots()) != 0 {
		t.Fatalf("in-flight revoke rollback must close live sessions immediately")
	}

	// 4. 活跃连接后触发已登记的 sshhost.lease 清理闭包：立即回收连接、审批与指标，后续调用返回 CodeProcessExited
	svcActive, err := sshhost.NewService(sshhost.ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svcActive.Close()
	hidActive := setupHost(t, svcActive)
	var cleanupFn func()
	var cleanupKey string
	rActive := capimpl.New(capimpl.Config{})
	RegisterAll(rActive, Deps{
		SSHHost: svcActive,
		RegisterInstanceCleanup: func(_ string, _ uint64, key string, fn func()) bool {
			cleanupKey = key
			cleanupFn = fn
			return true
		},
	})
	raw, err := invokeSSH(t, rActive, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{HostID: hidActive})
	if err != nil {
		t.Fatalf("active connect failed: %v", err)
	}
	if cleanupKey != sshLeaseCleanupKey || cleanupFn == nil {
		t.Fatalf("expected sshhost.lease cleanup registered, got key=%q fnNil=%v", cleanupKey, cleanupFn == nil)
	}
	var connResp pluginapi.SSHConnectResponse
	_ = json.Unmarshal(raw, &connResp)
	connID := connResp.Session.ConnectionID

	if _, err := invokeSSH(t, rActive, caller, pluginapi.SSHActionSetMetricsActive, pluginapi.SSHMetricsActiveRequest{
		Active: true, ConnectionID: connID,
	}); err != nil {
		t.Fatalf("set_metrics_active failed: %v", err)
	}

	// 发起一条挂起审批的 run
	runErrCh := make(chan error, 1)
	go func() {
		_, rerr := invokeSSH(t, rActive, caller, pluginapi.SSHActionRun, pluginapi.SSHRunRequest{
			ConnectionID: connID, Command: "echo wait-revoke",
		})
		runErrCh <- rerr
	}()
	waitSSHCond(t, 2*time.Second, "pending approval before revoke", func() bool {
		return svcActive.Gate().PendingCount() == 1
	})

	// 触发清理闭包（模拟插件热停用/重启）
	cleanupFn()

	assertAPIErrorCode(t, <-runErrCh, pluginapi.CodeProcessExited)
	if len(svcActive.Pool().ListSnapshots()) != 0 {
		t.Fatalf("cleanup must close all live sessions")
	}
	if !svcActive.MetricsPaused() {
		t.Fatalf("cleanup must pause metrics")
	}
	_, err = invokeSSH(t, rActive, caller, pluginapi.SSHActionListSessions, map[string]any{})
	assertAPIErrorCode(t, err, pluginapi.CodeProcessExited)
}

func TestCapSSHAsyncTransferSurvivesRequestCancelAndMapErrRedactsSecrets(t *testing.T) {
	const secretPass = "SuperSecret-AsyncSFTP-Pass99!"
	srv := startCapTestSSHServer(t, secretPass)
	svc, err := sshhost.NewService(sshhost.ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub, err := svc.Store().Upsert(sshhost.HostInput{
		Name: "async-node", Address: srv.host, Port: srv.port, User: "ops", Password: secretPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store().TrustHostKey(srv.addr, srv.signer.PublicKey().Type(), srv.fp); err != nil {
		t.Fatal(err)
	}

	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{SSHHost: svc})
	caller := capgate.CallerIdentity{PluginID: "com.acme.ssh-async", InstanceGen: 1}

	rawConn, err := invokeSSH(t, r, caller, pluginapi.SSHActionConnect, pluginapi.SSHConnectRequest{HostID: pub.ID})
	if err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	var connResp pluginapi.SSHConnectResponse
	_ = json.Unmarshal(rawConn, &connResp)
	connID := connResp.Session.ConnectionID

	// 1. 异步上传（Wait=false）：RPC 返回后立即取消 reqCtx（模拟 HostTransport.releaseInbound），后台任务仍须顺利完成。
	localFile := filepath.Join(t.TempDir(), "async-up.txt")
	if err := os.WriteFile(localFile, []byte("async-upload-body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.AuthorizeLocalFile(caller.PluginID, localFile); err != nil {
		t.Fatal(err)
	}
	writeEntered := make(chan struct{})
	releaseWrite := make(chan struct{})
	var upOnce sync.Once
	srv.setSFTPWriteHook(func(_ int64, _ int) {
		upOnce.Do(func() {
			close(writeEntered)
			<-releaseWrite
		})
	})

	upPayload, _ := json.Marshal(pluginapi.SSHUploadRequest{
		ConnectionID: connID, LocalPath: localFile, RemoteDir: "/", Wait: false,
	})
	upCtx, upCancel := context.WithCancel(context.Background())
	upRaw, err := r.Invoke(upCtx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapSSH, Action: pluginapi.SSHActionUpload, Payload: upPayload,
	})
	// 立即取消单次能力请求上下文，确保后台上传与请求生命周期解耦。
	upCancel()
	if err != nil {
		close(releaseWrite)
		t.Fatalf("async upload invoke failed: %v", err)
	}
	var upView pluginapi.SSHTransferView
	_ = json.Unmarshal(upRaw, &upView)

	select {
	case <-writeEntered:
	case <-time.After(3 * time.Second):
		close(releaseWrite)
		t.Fatalf("timed out waiting for async upload write hook")
	}
	srv.setSFTPWriteHook(nil)
	close(releaseWrite)

	upSnap, err := svc.WaitTransfer(context.Background(), upView.TransferID)
	if err != nil || upSnap.State != sshhost.TransferCompleted {
		t.Fatalf("async upload must complete after reqCtx cancel, got snap=%+v err=%v", upSnap, err)
	}
	gotUp, err := os.ReadFile(filepath.Join(srv.sftpRoot, "async-up.txt"))
	if err != nil || string(gotUp) != "async-upload-body" {
		t.Fatalf("remote uploaded file mismatch: content=%q err=%v", string(gotUp), err)
	}

	// 2. 异步下载（Wait=false）：RPC 返回后立即取消 reqCtx，后台下载仍须顺利完成。
	dlDir := t.TempDir()
	if err := svc.AuthorizeLocalDir(caller.PluginID, dlDir); err != nil {
		t.Fatal(err)
	}
	dlPayload, _ := json.Marshal(pluginapi.SSHDownloadRequest{
		ConnectionID: connID, RemotePath: "/async-up.txt", LocalDir: dlDir, Wait: false,
	})
	dlCtx, dlCancel := context.WithCancel(context.Background())
	dlRaw, err := r.Invoke(dlCtx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapSSH, Action: pluginapi.SSHActionDownload, Payload: dlPayload,
	})
	dlCancel()
	if err != nil {
		t.Fatalf("async download invoke failed: %v", err)
	}
	var dlView pluginapi.SSHTransferView
	_ = json.Unmarshal(dlRaw, &dlView)

	dlSnap, err := svc.WaitTransfer(context.Background(), dlView.TransferID)
	if err != nil || dlSnap.State != sshhost.TransferCompleted {
		t.Fatalf("async download must complete after reqCtx cancel, got snap=%+v err=%v", dlSnap, err)
	}
	gotDl, err := os.ReadFile(filepath.Join(dlDir, "async-up.txt"))
	if err != nil || string(gotDl) != "async-upload-body" {
		t.Fatalf("local downloaded file mismatch: content=%q err=%v", string(gotDl), err)
	}

	// 3. mapErr 兜底与 *pluginapi.Error 路径均须执行主机密码脱敏，杜绝明文凭据泄漏。
	h := &sshCapHandler{svc: svc}
	for _, rawErr := range []error{
		errors.New("dial error with leaked " + secretPass),
		pluginapi.NewError(pluginapi.CodePermissionDenied, "denied with leaked "+secretPass),
	} {
		mapped := h.mapErr(context.Background(), rawErr)
		if strings.Contains(mapped.Error(), secretPass) {
			t.Fatalf("mapErr leaked host password: %v", mapped)
		}
	}
}

func TestDeviceSSHOpsImportSelectedRowNumsAndRecoveredNotice(t *testing.T) {
	dataDir := t.TempDir()
	// 1. 构造损坏的主机密文库文件，验证自动恢复后 list_hosts 仅回传脱敏文件名 RecoveredNotice（不含本机绝对路径）。
	corruptPath := filepath.Join(dataDir, "ssh-hosts.vault")
	if err := os.WriteFile(corruptPath, []byte("not-valid-ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := sshhost.NewService(sshhost.ServiceOptions{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	r := capimpl.New(capimpl.Config{})
	RegisterAll(r, Deps{SSHHost: svc})
	caller := capgate.CallerIdentity{PluginID: sshhost.PluginID, InstanceGen: 1}

	listRaw, err := invokeSSH(t, r, caller, pluginapi.SSHActionListHosts, map[string]any{})
	if err != nil {
		t.Fatalf("list_hosts failed: %v", err)
	}
	var listResp pluginapi.SSHHostListResponse
	if err := json.Unmarshal(listRaw, &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.RecoveredNotice == "" || strings.Contains(listResp.RecoveredNotice, dataDir) || !strings.Contains(listResp.RecoveredNotice, ".bad-") {
		t.Fatalf("RecoveredNotice must be non-empty .bad-* basename without local dir: got %q", listResp.RecoveredNotice)
	}

	// 2. 验证结构化导入透传 SelectedRowNums 只导入已勾选行。
	impRaw, err := invokeSSH(t, r, caller, pluginapi.SSHActionImportHosts, pluginapi.SSHHostImportRequest{
		SelectedRowNums: []int{2},
		Commit:          true,
		Rows: []pluginapi.SSHHostImportRow{
			{Name: "skip-node", Address: "10.0.1.1", Port: 22, User: "ops", Password: "pw1"},
			{Name: "keep-node", Address: "10.0.1.2", Port: 22, User: "ops", Password: "pw2"},
		},
	})
	if err != nil {
		t.Fatalf("structured import with SelectedRowNums failed: %v", err)
	}
	var impResp pluginapi.SSHHostImportResponse
	if err := json.Unmarshal(impRaw, &impResp); err != nil {
		t.Fatal(err)
	}
	if impResp.Imported != 1 || impResp.Skipped != 1 {
		t.Fatalf("expected imported=1 skipped=1, got %+v", impResp)
	}
	hosts := svc.Store().ListPublic("", "")
	if len(hosts) != 1 || hosts[0].Name != "keep-node" {
		t.Fatalf("expected only keep-node persisted, got %+v", hosts)
	}

	// 3. 验证 .xlsx 模板导出并按 SelectedRowNums 仅导入勾选行。
	tplDir := t.TempDir()
	if err := svc.AuthorizeLocalDir(caller.PluginID, tplDir); err != nil {
		t.Fatal(err)
	}
	tplPath, err := svc.ExportTemplateToAuthorizedDir(sshhost.Lease{PluginID: caller.PluginID, InstanceGen: 1}, tplDir, "hosts.xlsx")
	if err != nil {
		t.Fatalf("ExportTemplateToAuthorizedDir failed: %v", err)
	}
	if err := svc.AuthorizeLocalFile(caller.PluginID, tplPath); err != nil {
		t.Fatal(err)
	}
	prevRaw, err := invokeSSH(t, r, caller, pluginapi.SSHActionImportHosts, pluginapi.SSHHostImportRequest{
		FilePath: tplPath, Commit: false,
	})
	if err != nil {
		t.Fatalf("preview import failed: %v", err)
	}
	var prev pluginapi.SSHHostImportResponse
	if err := json.Unmarshal(prevRaw, &prev); err != nil || len(prev.Rows) == 0 {
		t.Fatalf("unexpected template preview: %+v err=%v", prev, err)
	}
	firstRowNum := prev.Rows[0].RowNum
	xlsxRaw, err := invokeSSH(t, r, caller, pluginapi.SSHActionImportHosts, pluginapi.SSHHostImportRequest{
		FilePath:        tplPath,
		SelectedRowNums: []int{firstRowNum},
		Commit:          true,
	})
	if err != nil {
		t.Fatalf("xlsx import with SelectedRowNums failed: %v", err)
	}
	var xlsxResp pluginapi.SSHHostImportResponse
	if err := json.Unmarshal(xlsxRaw, &xlsxResp); err != nil {
		t.Fatal(err)
	}
	if xlsxResp.Imported != 1 {
		t.Fatalf("expected 1 selected xlsx row imported, got %+v", xlsxResp)
	}
}
