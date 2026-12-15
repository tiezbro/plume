// chat_tools_live_output_test.go 验证实时输出滑动窗口：长命令保留末尾最新内容且裁剪不产生乱码。
package state

import (
	"strings"
	"testing"
)

func TestAppendLiveOutputKeepsTailWindow(t *testing.T) {
	tc := &ToolCallEntry{Name: "bash"}
	// 先写入 40KB 旧内容（未达 48KB 阈值不裁剪），再写入 12KB 新内容触发裁剪。
	old := strings.Repeat("旧输出行\n", 4000) // 40KB
	fresh := "TAIL-MARKER-最新输出行\n" + strings.Repeat("新输出行\n", 800)
	tc.AppendLiveOutput(old)
	tc.AppendLiveOutput(fresh)

	if !strings.Contains(tc.LiveOutput, "TAIL-MARKER") {
		t.Fatalf("超限裁剪后必须保留末尾最新内容，got len=%d", len(tc.LiveOutput))
	}
	if len(tc.LiveOutput) > liveOutputTrimThreshold {
		t.Fatalf("裁剪后长度应回到阈值内，got=%d", len(tc.LiveOutput))
	}
	if len(tc.LiveOutput) < liveOutputKeepBytes-liveOutputTrimThreshold {
		t.Fatalf("裁剪应保留到 keep 窗口，got=%d", len(tc.LiveOutput))
	}
	// 裁剪起点必须落在 rune 边界：首字符解码不产生 U+FFFD 乱码。
	first := tc.LiveOutput[0]
	if first&0xC0 == 0x80 {
		t.Fatalf("裁剪后首字节仍是续字节，产生了半个 rune")
	}
	// 多字节字符跨越裁剪点时同样对齐：中文内容持续追加不应出现乱码。
	tc2 := &ToolCallEntry{}
	for i := 0; i < 6000; i++ {
		tc2.AppendLiveOutput("中文行内容测试\n")
	}
	if strings.ContainsRune(tc2.LiveOutput, '\uFFFD') {
		t.Fatalf("多字节内容裁剪后出现 U+FFFD 乱码")
	}
	if !strings.HasSuffix(tc2.LiveOutput, "中文行内容测试\n") {
		t.Fatalf("尾部内容应完整保留")
	}
}
