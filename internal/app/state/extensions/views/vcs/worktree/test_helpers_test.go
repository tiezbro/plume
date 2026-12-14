// test_helpers_test.go 提供 V01/V02 无头视图测试共享的模拟宿主桥接、信号合规断言与无障碍点击辅助。
package worktree

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
)

type recordedRPC struct {
	method string
	args   json.RawMessage
	done   func(json.RawMessage, error)
}

type mockViewHarness struct {
	calls        []recordedRPC
	handler      func(method string, args json.RawMessage, done func(json.RawMessage, error))
	sub          func(topic string, payload json.RawMessage)
	unsubscribed int
}

func (m *mockViewHarness) makeView(base pluginsurface.View) pluginsurface.View {
	base.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		m.calls = append(m.calls, recordedRPC{method: method, args: args, done: done})
		if m.handler != nil {
			m.handler(method, args, done)
		}
	}
	base.Subscribe = func(receive func(topic string, payload json.RawMessage)) func() {
		m.sub = receive
		return func() {
			m.unsubscribed++
			m.sub = nil
		}
	}
	return base
}

func (m *mockViewHarness) emit(topic string, payload any) {
	if m.sub == nil {
		return
	}
	m.sub(topic, marshalArgs(payload))
}

func assertCleanSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未跟踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在构建期信号写入 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json failed: %v", err)
	}
	return b
}

func clickNthAccessByName(t *testing.T, tester *ui.Tester, name string, idx int) {
	t.Helper()
	var matches []ui.AccessInfo
	for _, node := range tester.AccessAll() {
		if node.Name == name && node.Bounds.W > 0 && node.Bounds.H > 0 {
			matches = append(matches, node)
		}
	}
	if idx < 0 || idx >= len(matches) {
		t.Fatalf("未找到第 %d 个可点击控件 %q（共命中 %d 个）", idx, name, len(matches))
	}
	b := matches[idx].Bounds
	tester.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
}

func clickTextInputByLabel(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	var matches []ui.AccessInfo
	for _, node := range tester.AccessAll() {
		if node.Name == label && node.Bounds.W > 0 && node.Bounds.H > 0 {
			matches = append(matches, node)
		}
	}
	if len(matches) == 0 {
		t.Fatalf("未找到输入框 %q", label)
	}
	// 同名标题在输入框之前，取最后一个命中项即为 TextInputBase 控件。
	b := matches[len(matches)-1].Bounds
	tester.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
}
