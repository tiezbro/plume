package applog

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestOpenRotatesOverThresholdAndFiltersWebviewErrors(t *testing.T) {
	dataDir := t.TempDir()
	logsDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(logsDir, "plume.log")
	rotPath := filepath.Join(logsDir, "plume.log.1")

	// 1. 预置超过阈值（1024 字节测试阈值）的旧日志，验证启动即轮转为 plume.log.1。
	oldPayload := strings.Repeat("A", 2048)
	if err := os.WriteFile(logPath, []byte(oldPayload), 0o600); err != nil {
		t.Fatal(err)
	}

	lg, err := Open(dataDir, 1024)
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}

	rotRaw, err := os.ReadFile(rotPath)
	if err != nil || string(rotRaw) != oldPayload {
		t.Fatalf("超阈值旧日志应原子轮转至 plume.log.1：err=%v len=%d", err, len(rotRaw))
	}

	// 2. 并发写入宿主日志与应被忽略的 webview 报错源。
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lg.WriteEntry("host", "plugin sandbox ready")
			lg.WriteEntry("webview", "TypeError: page script failed")
			lg.WriteEntry("webview:preview", "Uncaught ReferenceError")
		}()
	}
	wg.Wait()
	if err := lg.Close(); err != nil {
		t.Fatalf("Close 失败：%v", err)
	}

	curRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(curRaw)
	if !strings.Contains(content, "[host] plugin sandbox ready") {
		t.Fatalf("主日志缺少宿主条目：%s", content)
	}
	if strings.Contains(content, "TypeError") || strings.Contains(content, "ReferenceError") {
		t.Fatalf("宿主运行日志严禁记录 webview 网页内报错：%s", content)
	}

	// 3. 再次以未超阈值打开时应保留追加而非清空轮转。
	lg2, err := Open(dataDir, DefaultMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	lg2.WriteEntry("updater", "second boot")
	_ = lg2.Close()

	afterRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterRaw), "plugin sandbox ready") || !strings.Contains(string(afterRaw), "second boot") {
		t.Fatalf("未超阈值重启应保留原日志并追加：%s", string(afterRaw))
	}

	// 4. 运行期超阈值自动轮转 + 换行注入转义 + 符号链接拦截回归测试（P1-11）。
	lg3, err := Open(t.TempDir(), 256)
	if err != nil {
		t.Fatal(err)
	}
	lg3.WriteEntry("host", "line1\nforged-line")
	for i := 0; i < 10; i++ {
		lg3.WriteEntry("host", strings.Repeat("X", 40))
	}
	_ = lg3.Close()
	if _, err := os.Stat(filepath.Join(filepath.Dir(lg3.Path()), "plume.log.1")); err != nil {
		t.Fatalf("运行期超 maxBytes 应触发自动轮转至 plume.log.1：%v", err)
	}
	rot1, _ := os.ReadFile(filepath.Join(filepath.Dir(lg3.Path()), "plume.log.1"))
	cur1, _ := os.ReadFile(lg3.Path())
	combined := string(rot1) + string(cur1)
	if strings.Contains(combined, "\nforged-line") {
		t.Fatalf("消息内部换行必须被转义防止日志伪造：%s", combined)
	}

	symDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(symDir, "logs"), 0o700)
	_ = os.Symlink("/tmp/outside-target", filepath.Join(symDir, "logs", "plume.log"))
	if _, err := Open(symDir, DefaultMaxBytes); err == nil {
		t.Fatal("符号链接 plume.log 必须被 Open 拒绝")
	}
}

func TestOpenCrashLogRotatesAndRejectsSymlink(t *testing.T) {
	dataDir := t.TempDir()
	logsDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	crashPath := filepath.Join(logsDir, "crash.log")
	oldDump := strings.Repeat("P", 1024)
	if err := os.WriteFile(crashPath, []byte(oldDump), 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := OpenCrashLog(dataDir, 256)
	if err != nil {
		t.Fatalf("OpenCrashLog 失败：%v", err)
	}
	_, _ = f.WriteString("panic: sample\n")
	_ = f.Close()

	rotRaw, err := os.ReadFile(filepath.Join(logsDir, "crash.log.1"))
	if err != nil || string(rotRaw) != oldDump {
		t.Fatalf("超阈值旧 crash.log 应轮转至 crash.log.1：err=%v len=%d", err, len(rotRaw))
	}
	curRaw, err := os.ReadFile(crashPath)
	if err != nil || !strings.Contains(string(curRaw), "panic: sample") {
		t.Fatalf("新 crash.log 应正常写入：%q err=%v", string(curRaw), err)
	}

	symDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(symDir, "logs"), 0o700)
	_ = os.Symlink("/tmp/outside-crash", filepath.Join(symDir, "logs", "crash.log"))
	if _, err := OpenCrashLog(symDir, DefaultCrashMaxBytes); err == nil {
		t.Fatal("符号链接 crash.log 必须被 OpenCrashLog 拒绝")
	}
}
