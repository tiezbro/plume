// Package applog 提供 Plume 桌面宿主运行日志持久化（<DataDir>/logs/plume.log）：
// 启动及运行期超过 5 MiB 自动原子轮转为 plume.log.1，拒绝符号链接穿透，转义内部换行防日志注入，
// 并显式过滤网页内报错源（不记录 webview 内部控制台异常）。
package applog

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"plume/internal/infra/storage/atomicfile"
)

const (
	// DefaultMaxBytes 是 plume.log 启动与运行期轮转阈值（5 MiB）。
	DefaultMaxBytes int64 = 5 * 1024 * 1024
	// DefaultCrashMaxBytes 是 crash.log 启动轮转阈值（2 MiB）。
	DefaultCrashMaxBytes int64 = 2 * 1024 * 1024
	logFileName                = "plume.log"
	rotatedFileName            = "plume.log.1"
	crashFileName              = "crash.log"
	crashRotatedFileName       = "crash.log.1"
)

// Logger 管理单个追加打开的宿主运行日志文件，支持启动及运行期有界轮转。
type Logger struct {
	mu           sync.Mutex
	path         string
	rotatedPath  string
	maxBytes     int64
	writtenBytes int64
	file         *os.File
	closed       bool
	nowFunc      func() time.Time
}

// Open 在 <dataDir>/logs/plume.log 打开运行日志；
// 拒绝任何符号链接目标，若现有日志文件大于 maxBytes（≤0 时采用默认 5 MiB），先原子轮转为 plume.log.1 再新建 plume.log。
func Open(dataDir string, maxBytes int64) (*Logger, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("applog: dataDir is empty")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	logsDir := filepath.Join(filepath.Clean(dataDir), "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		return nil, fmt.Errorf("applog: create logs dir: %w", err)
	}
	if dinfo, err := os.Lstat(logsDir); err != nil || !dinfo.IsDir() || dinfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("applog: logs dir must be a real non-symlink directory")
	}

	logPath := filepath.Join(logsDir, logFileName)
	rotatedPath := filepath.Join(logsDir, rotatedFileName)
	if err := rejectSymlinkPath(logPath); err != nil {
		return nil, err
	}
	if err := rejectSymlinkPath(rotatedPath); err != nil {
		return nil, err
	}

	var curSize int64
	if info, err := os.Lstat(logPath); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("applog: plume.log must be a regular file")
		}
		if info.Size() > maxBytes {
			_ = os.Remove(rotatedPath)
			if rerr := atomicfile.RenameWithRetry(logPath, rotatedPath); rerr != nil {
				return nil, fmt.Errorf("applog: rotate plume.log: %w", rerr)
			}
		} else {
			curSize = info.Size()
		}
	}

	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("applog: open plume.log: %w", err)
	}
	return &Logger{
		path:         logPath,
		rotatedPath:  rotatedPath,
		maxBytes:     maxBytes,
		writtenBytes: curSize,
		file:         f,
		nowFunc:      time.Now,
	}, nil
}

// OpenCrashLog 在 <dataDir>/logs/crash.log 打开崩溃堆栈持久化文件（拒绝符号链接，超阈值启动原子轮转至 crash.log.1）。
func OpenCrashLog(dataDir string, maxBytes int64) (*os.File, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("applog: dataDir is empty")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultCrashMaxBytes
	}
	logsDir := filepath.Join(filepath.Clean(dataDir), "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		return nil, fmt.Errorf("applog: create logs dir: %w", err)
	}
	if dinfo, err := os.Lstat(logsDir); err != nil || !dinfo.IsDir() || dinfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("applog: logs dir must be a real non-symlink directory")
	}
	crashPath := filepath.Join(logsDir, crashFileName)
	rotPath := filepath.Join(logsDir, crashRotatedFileName)
	if err := rejectSymlinkPath(crashPath); err != nil {
		return nil, err
	}
	if err := rejectSymlinkPath(rotPath); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(crashPath); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("applog: crash.log must be a regular file")
		}
		if info.Size() > maxBytes {
			_ = os.Remove(rotPath)
			if rerr := atomicfile.RenameWithRetry(crashPath, rotPath); rerr != nil {
				return nil, fmt.Errorf("applog: rotate crash.log: %w", rerr)
			}
		}
	}
	f, err := os.OpenFile(crashPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("applog: open crash.log: %w", err)
	}
	return f, nil
}

// EnableCrashOutput 启用 Go runtime 崩溃堆栈自动落盘至 <dataDir>/logs/crash.log（零 cgo、三端通用），
// 确保图形化桌面包无 stderr 终端时也能完整留存未捕获 panic 与 fatal error 堆栈。
func EnableCrashOutput(dataDir string) (*os.File, error) {
	f, err := OpenCrashLog(dataDir, DefaultCrashMaxBytes)
	if err != nil {
		return nil, err
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("applog: set crash output: %w", err)
	}
	return f, nil
}

// Path 返回当前主日志文件的绝对路径。
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// WriteEntry 记录一条带 UTC 时间戳与来源标签的宿主运行日志；自动忽略网页内报错源（webview/renderer），
// 并对内部换行做转义防止单条消息伪造多行日志，超过 maxBytes 时自动在运行期原子轮转。
func (l *Logger) WriteEntry(source, message string) {
	if l == nil {
		return
	}
	src := sanitizeLogToken(source)
	if isIgnoredWebSource(src) {
		return
	}
	if src == "" {
		src = "host"
	}
	msg := sanitizeLogLine(message)
	if msg == "" {
		return
	}
	ts := l.nowFunc().UTC().Format(time.RFC3339)
	line := fmt.Sprintf("%s [%s] %s\n", ts, src, msg)

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.file == nil {
		return
	}
	if l.maxBytes > 0 && l.writtenBytes+int64(len(line)) > l.maxBytes && l.writtenBytes > 0 {
		l.rotateLocked()
	}
	if l.file == nil {
		return
	}
	n, _ := io.WriteString(l.file, line)
	l.writtenBytes += int64(n)
}

func (l *Logger) rotateLocked() {
	_ = l.file.Close()
	l.file = nil
	if rejectSymlinkPath(l.rotatedPath) == nil {
		_ = os.Remove(l.rotatedPath)
		_ = atomicfile.RenameWithRetry(l.path, l.rotatedPath)
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	l.file = f
	l.writtenBytes = 0
}

// StandardWriter 返回可挂入标准库 log.SetOutput 的线程安全 io.Writer 适配器。
func (l *Logger) StandardWriter() io.Writer {
	return stdLogWriter{logger: l}
}

// Close 幂等关闭底层日志文件句柄。
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.file == nil {
		return nil
	}
	l.closed = true
	err := l.file.Close()
	l.file = nil
	return err
}

type stdLogWriter struct {
	logger *Logger
}

// Write 实现 io.Writer，将标准库 log 输出转发写入底层按日轮转日志器（并发安全）。
func (w stdLogWriter) Write(p []byte) (int, error) {
	if w.logger == nil {
		return len(p), nil
	}
	text := strings.TrimSpace(string(p))
	if text == "" {
		return len(p), nil
	}
	low := strings.ToLower(text)
	if strings.Contains(low, "[webview") || strings.HasPrefix(low, "webview:") {
		return len(p), nil
	}
	w.logger.WriteEntry("host", text)
	return len(p), nil
}

func rejectSymlinkPath(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("applog: symlink path rejected: %s", filepath.Base(path))
	}
	return nil
}

func sanitizeLogToken(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	return s
}

func sanitizeLogLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	if strings.TrimSpace(s) == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r", `\r`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func isIgnoredWebSource(source string) bool {
	s := strings.ToLower(strings.TrimSpace(source))
	switch s {
	case "webview", "web", "browser", "renderer", "page", "webview-console":
		return true
	default:
		return strings.HasPrefix(s, "webview:")
	}
}
