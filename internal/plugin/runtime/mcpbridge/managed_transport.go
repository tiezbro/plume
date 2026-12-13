// managed_transport.go 将插件声明的 MCP stdio 接入既有受控子进程引擎，复用沙箱、环境消毒与进程树回收。
package mcpbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/agent/runtime/mcp/transport"
	"plume/internal/plugin/runtime/procstdio"
)

// ManagedTransport 将 MCP 协议帧与 process.stdio 的分块流相互转换。
type ManagedTransport struct {
	manager   *procstdio.Manager
	owner     string
	config    store.ServerConfig
	mu        sync.Mutex
	procID    string
	buffer    []byte
	onMessage func(transport.Message)
	onClose   func(error)
	closeOnce sync.Once
	closed    bool
	exited    bool
}

// NewManagedTransport 构造未启动的受控 MCP 传输，所有连接共享宿主配额并强制只读空目录沙箱。
func NewManagedTransport(manager *procstdio.Manager, owner string, config store.ServerConfig) *ManagedTransport {
	return &ManagedTransport{manager: manager, owner: owner, config: config}
}

// Start 启动既有受控通道，所有 stdin/stdout 与回收均由 process.stdio 管理。
func (t *ManagedTransport) Start(ctx context.Context, onMessage func(transport.Message), onClose func(error)) error {
	t.mu.Lock()
	t.onMessage, t.onClose = onMessage, onClose
	t.mu.Unlock()
	binary := filepath.Base(t.config.Command)
	override := ""
	if filepath.IsAbs(t.config.Command) {
		override = t.config.Command
	}
	out, err := t.manager.SpawnWithEvents(ctx, t.owner, procstdio.SpawnRequest{
		Binary: binary, OverridePath: override, Args: t.config.Args, Env: t.config.Env,
		CWDMode: procstdio.CWDModeIsolatedEmpty, SandboxMode: procstdio.SandboxModeReadOnly, RequireIsolation: true,
	}, t.event)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if !t.exited {
		t.procID = out.ProcID
	}
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return t.Close()
	}
	return nil
}

func (t *ManagedTransport) event(_ string, event pluginapi.ProcessStdioEvent) {
	if event.Kind == "stdout" {
		data, err := base64.StdEncoding.DecodeString(event.DataBase64)
		if err != nil {
			t.finish(err)
			return
		}
		t.mu.Lock()
		if t.closed || t.exited {
			t.mu.Unlock()
			return
		}
		t.buffer = append(t.buffer, data...)
		var messages []transport.Message
		for {
			at := bytes.IndexByte(t.buffer, '\n')
			if at < 0 {
				break
			}
			if at > transport.MaxRPCFrameBytes {
				err = errors.New("mcp frame exceeds limit")
				break
			}
			line := bytes.TrimSpace(bytes.TrimPrefix(t.buffer[:at], []byte{0xef, 0xbb, 0xbf}))
			t.buffer = t.buffer[at+1:]
			if len(line) == 0 {
				continue
			}
			var message transport.Message
			if err = json.Unmarshal(line, &message); err != nil {
				break
			}
			messages = append(messages, message)
		}
		if len(t.buffer) > transport.MaxRPCFrameBytes {
			err = errors.New("mcp frame exceeds limit")
		}
		if err != nil {
			t.buffer = nil
			t.closed = true
		}
		callback := t.onMessage
		t.mu.Unlock()
		if err != nil {
			t.finish(err)
			return
		}
		for _, message := range messages {
			if callback != nil {
				callback(message)
			}
		}
	} else if event.Kind == "error" {
		t.finish(fmt.Errorf("mcp process: %s", event.Message))
	} else if event.Kind == "exit" {
		t.mu.Lock()
		t.exited = true
		t.procID = ""
		t.mu.Unlock()
		t.finish(fmt.Errorf("mcp process exited: %d", event.ExitCode))
	}
}

func (t *ManagedTransport) finish(err error) {
	t.closeOnce.Do(func() {
		t.mu.Lock()
		callback := t.onClose
		t.mu.Unlock()
		if callback != nil {
			go callback(err)
		}
	})
}

// Send 通过受控 stdin 原子写入一条 JSON-RPC 帧。
func (t *ManagedTransport) Send(ctx context.Context, message transport.Message) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	t.mu.Lock()
	id := t.procID
	t.mu.Unlock()
	_, err = t.manager.Write(ctx, t.owner, id, base64.StdEncoding.EncodeToString(append(data, '\n')))
	return err
}

// Close 强制回收当前连接拥有的受控进程树。
func (t *ManagedTransport) Close() error {
	t.mu.Lock()
	t.closed = true
	id := t.procID
	t.procID = ""
	t.mu.Unlock()
	if id == "" {
		return nil
	}
	_, err := t.manager.Kill(context.Background(), t.owner, id, true)
	var pluginErr *pluginapi.Error
	if errors.As(err, &pluginErr) && pluginErr.Code == pluginapi.CodePermissionDenied {
		t.mu.Lock()
		exited := t.exited
		t.mu.Unlock()
		if exited {
			return nil
		}
	}
	return err
}
