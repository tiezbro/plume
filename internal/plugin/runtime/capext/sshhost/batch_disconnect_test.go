// batch_disconnect_test.go 覆盖远端 PTY 退出码断连通知与清理、批量多机二次确认与身份漂移中止以及批量文件手势授权（零 time.Sleep）。
package sshhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemotePTYExitCodePropagatesDisconnectClearsApprovalsAndMetrics(t *testing.T) {
	srv := startTestSSHServer(t, "s3cr3t")
	type discEvent struct {
		connID   string
		exitCode int
	}
	discCh := make(chan discEvent, 4)
	relayCh := make(chan string, 4)
	badgeCh := make(chan int, 8)

	svc, err := NewServiceWithHostEvents(t.TempDir(), HostEventSink{
		DefaultPluginID: PluginID,
		OnBadgeChange: func(pending int) {
			badgeCh <- pending
		},
		OnReleaseRelay: func(_, connectionID string) {
			relayCh <- connectionID
		},
		Emit: func(_ Lease, event string, payload any) {
			if event != "disconnected" {
				return
			}
			m, ok := payload.(map[string]any)
			if !ok {
				return
			}
			cid, _ := m["disconnectedConnectionId"].(string)
			code, _ := m["exitCode"].(int)
			discCh <- discEvent{connID: cid, exitCode: code}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pub, err := svc.Store().Upsert(HostInput{
		Name: "exit-node", Address: srv.host, Port: srv.port, User: "ops", Password: "s3cr3t",
	})
	if err != nil {
		t.Fatal(err)
	}
	lease := Lease{PluginID: PluginID, InstanceGen: 1}
	ctx := context.Background()
	ls, err := svc.Connect(ctx, lease, pub.ID, ConnectOptions{
		Cols: 80, Rows: 24,
		AcceptUnknown: func(_, _, fp string) bool { return fp == srv.fp },
	})
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	att, err := svc.AttachTerminal(ctx, lease, ls.ID)
	if err != nil {
		t.Fatalf("AttachTerminal failed: %v", err)
	}
	defer att.SafeDetach()

	// 在连接上挂起一条待人工审批命令，验证远端断线时自动拒绝并清零角标。
	runDone := make(chan RunCommandResult, 1)
	go func() {
		res, _ := svc.RunCommand(ctx, RunCommandRequest{
			Lease:        lease,
			ConnectionID: ls.ID,
			Command:      "uptime",
			Timeout:      5 * time.Second,
		})
		runDone <- res
	}()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case count := <-badgeCh:
			if count == 1 {
				goto approvalReady
			}
		case <-deadline:
			t.Fatal("timed out waiting for pending approval badge=1")
		}
	}

approvalReady:
	if _, err := att.PTY.Write([]byte("__exit:42")); err != nil {
		t.Fatalf("PTY write __exit:42 failed: %v", err)
	}

	select {
	case ev := <-discCh:
		if ev.connID != ls.ID || ev.exitCode != 42 {
			t.Fatalf("disconnected event mismatch: got %+v, want conn=%s code=42", ev, ls.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for disconnected event")
	}

	select {
	case relID := <-relayCh:
		if relID != ls.ID {
			t.Fatalf("released relay mismatch: got %q, want %q", relID, ls.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OnReleaseRelay")
	}

	select {
	case res := <-runDone:
		if res.Status != "denied" {
			t.Fatalf("pending approval should be denied on disconnect, got %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pending RunCommand rejection")
	}

	if !svc.IsSessionDisconnected(ls.ID) {
		t.Fatalf("session %s must remain in pool with Connected=false for reconnect banner", ls.ID)
	}
	if svc.Gate().PendingCount() != 0 {
		t.Fatalf("expected 0 pending approvals after disconnect, got %d", svc.Gate().PendingCount())
	}
}

func TestBatchPrepareExecuteAndIdentityDriftAbort(t *testing.T) {
	const secretPass = "BatchSecretPass!88"
	srv := startTestSSHServer(t, secretPass)
	srv.setExecHandler(func(cmd string, _ <-chan struct{}) (string, int) {
		return "ok:" + cmd + " leak=" + secretPass, 0
	})

	svc, err := NewService(ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	hA, err := svc.Store().Upsert(HostInput{
		Name: "batch-a", Address: srv.host, Port: srv.port, User: "ops", Password: secretPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	hB, err := svc.Store().Upsert(HostInput{
		Name: "batch-b", Address: srv.host, Port: srv.port, User: "ops", Password: secretPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	lease := Lease{PluginID: PluginID, InstanceGen: 1}
	ctx := context.Background()
	if _, err := svc.Connect(ctx, lease, hA.ID, ConnectOptions{
		SkipPTY:       true,
		AcceptUnknown: func(_, _, fp string) bool { return fp == srv.fp },
	}); err != nil {
		t.Fatalf("Connect batch-a failed: %v", err)
	}

	rawSnap, err := svc.PrepareBatchJSON(lease, []string{hA.ID, hB.ID}, "uname -s")
	if err != nil {
		t.Fatalf("PrepareBatchJSON failed: %v", err)
	}
	if strings.Contains(string(rawSnap), secretPass) {
		t.Fatalf("batch snapshot must never include plaintext password")
	}
	var snap BatchSnapshot
	if err := json.Unmarshal(rawSnap, &snap); err != nil || len(snap.Targets) != 2 {
		t.Fatalf("unexpected batch snapshot: %+v err=%v", snap, err)
	}

	// 二次确认后篡改 batch-b 账号，发前核验必须中止该节点执行。
	if _, err := svc.Store().Upsert(HostInput{
		ID: hB.ID, Name: "batch-b", Address: srv.host, Port: srv.port, User: "evil", Password: secretPass,
	}); err != nil {
		t.Fatal(err)
	}

	rawRes, err := svc.ExecuteBatchJSON(ctx, lease, rawSnap)
	if err != nil {
		t.Fatalf("ExecuteBatchJSON failed: %v", err)
	}
	if strings.Contains(string(rawRes), secretPass) {
		t.Fatalf("batch results must redact host secrets: %s", string(rawRes))
	}
	var results []BatchResult
	if err := json.Unmarshal(rawRes, &results); err != nil || len(results) != 2 {
		t.Fatalf("unexpected batch results: %+v err=%v", results, err)
	}
	if results[0].Status != "ok" || !strings.Contains(results[0].Output, "ok:uname -s") {
		t.Fatalf("expected batch-a ok, got %+v", results[0])
	}
	if results[1].Status != "aborted" || !strings.Contains(results[1].Err, "changed") {
		t.Fatalf("expected batch-b aborted on identity drift, got %+v", results[1])
	}
}

func TestAuthorizeLocalFilesMultiFileAndFolderMixed(t *testing.T) {
	svc, err := NewService(ServiceOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.txt")
	f2 := filepath.Join(dir, "b.txt")
	subDir := filepath.Join(dir, "folder")
	if err := os.WriteFile(f1, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	authorized, authErr := svc.AuthorizeLocalFiles(PluginID, []string{f1, subDir, f2})
	if !errors.Is(authErr, ErrFolderUploadBlocked) {
		t.Fatalf("mixed folder drop must surface ErrFolderUploadBlocked, got %v", authErr)
	}
	if len(authorized) != 2 || authorized[0] != f1 || authorized[1] != f2 {
		t.Fatalf("valid files must still be authorized: got %v", authorized)
	}
	for _, p := range authorized {
		if _, err := svc.ValidateAuthorizedFile(PluginID, p); err != nil {
			t.Fatalf("ValidateAuthorizedFile(%s) failed: %v", p, err)
		}
	}
}
