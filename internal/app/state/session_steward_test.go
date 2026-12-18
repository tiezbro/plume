// session_steward_test.go 验证主线程 IsSessionStewardActive 纯内存读取且零 SQLite 同步查询。
package state

import (
	"context"
	"path/filepath"
	"testing"

	"plume/internal/core/session"
)

func TestIsSessionStewardActiveUsesMemoryWithoutSQLite(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	// 关闭底层 SQLite 连接，确保任何同步 SQLite 查询都会失败，从而证明主线程路径走纯内存 Sessions。
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	rt := &Runtime{
		Data: &DataHub{Store: store},
		Ext:  &ExtensionHub{},
	}
	a := &App{
		RT: rt,
		Sessions: []session.Summary{
			{ID: "s-steward", Steward: "com.demo.steward"},
			{ID: "s-plain"},
		},
	}

	if !a.IsSessionStewardActive("s-steward") {
		t.Fatal("主线程 IsSessionStewardActive 应直接命中内存 Sessions 中的 Steward 标记，而非同步查 SQLite")
	}
	if a.IsSessionStewardActive("s-plain") {
		t.Fatal("非代管会话不应返回 true")
	}
	if a.IsSessionStewardActive("s-missing") {
		t.Fatal("未知会话不应返回 true")
	}
}
