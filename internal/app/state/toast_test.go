// toast_test.go 覆盖主窗口 Toast 显式 ID 合并计数与匿名同标题独立入队回归。
package state_test

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
)

func TestToastExplicitIDGroupingAndIndependentToasts(t *testing.T) {
	a := &state.App{}

	// 显式指定相同 ID 的 Toast 原地合并计数。
	a.EnqueueToast(ui.Toast{ID: "net-timeout", Title: "网络超时", Description: "first", Type: "error"})
	a.EnqueueToast(ui.Toast{ID: "net-timeout", Title: "网络超时", Description: "second", Type: "error"})
	if len(a.PendingToasts) != 1 {
		t.Fatalf("显式同 ID Toast 应合并为 1 条，got=%d", len(a.PendingToasts))
	}
	if a.ToastCounts["net-timeout"] != 2 {
		t.Fatalf("合并计数应为 2，got=%d", a.ToastCounts["net-timeout"])
	}
	if a.PendingToasts[0].Action != "" {
		t.Fatalf("未带自定义动作的错误 Toast 不应强行注入动作按钮，got=%q", a.PendingToasts[0].Action)
	}

	// 未指定 ID 的同标题 Toast 各自独立入队，不互相覆盖描述或回调。
	a.PendingToasts = nil
	act1, act2 := false, false
	a.EnqueueToast(ui.Toast{Title: "已导出", Description: "a.md", Action: "打开 A", OnAction: func() { act1 = true }})
	a.EnqueueToast(ui.Toast{Title: "已导出", Description: "b.md", Action: "打开 B", OnAction: func() { act2 = true }})
	if len(a.PendingToasts) != 2 {
		t.Fatalf("未指定 ID 的同标题 Toast 应各自独立保留，got=%d", len(a.PendingToasts))
	}
	a.PendingToasts[0].OnAction()
	a.PendingToasts[1].OnAction()
	if !act1 || !act2 {
		t.Fatalf("独立 Toast 的回调均应保留：act1=%v act2=%v", act1, act2)
	}
}
