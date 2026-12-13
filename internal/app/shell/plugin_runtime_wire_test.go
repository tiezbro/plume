// plugin_runtime_wire_test.go 验证外部插件实例退出回调按 instanceGen 校验防误清活跃宿主资源。
package shell

import "testing"

func TestShouldCloseScreenHostOnInstanceClosed(t *testing.T) {
	if shouldCloseScreenHostOnInstanceClosed("ext.demo", "inst:ext.demo:1", 2) {
		t.Fatal("过期代际退出回调不应触发 screenHost.ClosePlugin")
	}
	if shouldCloseScreenHostOnInstanceClosed("ext.demo", "", 2) {
		t.Fatal("存在活跃实例时空的退出代际不应触发 screenHost.ClosePlugin")
	}
	if !shouldCloseScreenHostOnInstanceClosed("ext.demo", "inst:ext.demo:2", 2) {
		t.Fatal("当前活跃代际退出应触发 screenHost.ClosePlugin")
	}
	if !shouldCloseScreenHostOnInstanceClosed("ext.demo", "inst:ext.demo:1", 0) {
		t.Fatal("已无活跃实例时应正常触发 screenHost.ClosePlugin 清理")
	}
}
