// managed_transport_test.go 回归 MCP 与受控子进程通道的真实协议帧、隔离与退出回收。
package mcpbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/agent/runtime/mcp/transport"
	"plume/internal/plugin/runtime/procstdio"
)

func TestManagedTransportReassemblesLines(t *testing.T) {
	var methods []string
	tr := &ManagedTransport{onMessage: func(msg transport.Message) { methods = append(methods, msg.Method) }}
	for _, chunk := range []string{"\r\n\xef\xbb\xbf{\"method\":\"fir", "st\"}\r\n\n{\"method\":\"second\"}\n"} {
		tr.event("fixture", pluginapi.ProcessStdioEvent{Kind: "stdout", DataBase64: base64.StdEncoding.EncodeToString([]byte(chunk))})
	}
	if len(methods) != 2 || methods[0] != "first" || methods[1] != "second" {
		t.Fatalf("分片合并后的消息顺序错误：%v", methods)
	}
}

func TestManagedTransportUsesControlledProcess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("当前平台无 procstdio 硬隔离后端")
	}
	root := t.TempDir()
	source := `package main
import("bufio";"encoding/json";"os")
func main(){s:=bufio.NewScanner(os.Stdin);for s.Scan(){var v map[string]interface{};if json.Unmarshal(s.Bytes(),&v)!=nil{os.Exit(2)};json.NewEncoder(os.Stdout).Encode(map[string]interface{}{"jsonrpc":"2.0","id":v["id"],"result":map[string]interface{}{"ok":true}})}}`
	src := filepath.Join(root, "main.go")
	if err := os.WriteFile(src, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "mcp-fixture")
	cmd := exec.Command("go", "build", "-trimpath=false", "-o", binary, src)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建合成 MCP 服务 %s %v", out, err)
	}
	manager := procstdio.New(procstdio.Config{DataDir: root})
	t.Cleanup(manager.CloseAll)
	managed := NewManagedTransport(manager, "com.example.fixture", store.ServerConfig{Command: binary})
	received := make(chan transport.Message, 1)
	closed := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := managed.Start(ctx, func(message transport.Message) { received <- message }, func(err error) { closed <- err }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := managed.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := managed.Send(ctx, transport.Message{JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "fixture"}); err != nil {
		t.Fatal(err)
	}
	select {
	case message := <-received:
		if string(message.Result) != `{"ok":true}` {
			t.Fatalf("协议输出错误 %+v", message)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := managed.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("进程未退出")
	}
}
