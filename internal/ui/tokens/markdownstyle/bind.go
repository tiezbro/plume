// bind.go 实现每窗口零重建阅读排版 Profile 绑定（Bind / Reader / Peek）与局部预览作用域隔离（With）。
package markdownstyle

import (
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

type profileBinding struct {
	id     uint64
	reader ui.Reader[Profile]
}

type staticProfileReader struct {
	p Profile
}

func (r staticProfileReader) Get() Profile  { return r.p }
func (r staticProfileReader) Peek() Profile { return r.p }

var (
	bindMu      sync.RWMutex
	bindings    = map[*ui.Context]profileBinding{}
	bindSeq     atomic.Uint64
	scopedStack []ui.Reader[Profile]
)

func safeContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}

// StaticReader 返回固定 Profile 的只读读取器，供单测或独立预览舞台注入。
func StaticReader(p Profile) ui.Reader[Profile] {
	return staticProfileReader{p: p}
}

// Bind 将当前窗口的响应式阅读排版 Profile 读取器绑定至当前 ui.Context；卸载时按绑定身份安全清理。
func Bind(r ui.Reader[Profile]) {
	c := safeContext()
	if c == nil || r == nil {
		return
	}
	id := bindSeq.Add(1)
	bindMu.Lock()
	bindings[c] = profileBinding{id: id, reader: r}
	bindMu.Unlock()
	ui.OnCleanup(func() {
		bindMu.Lock()
		if cur, ok := bindings[c]; ok && cur.id == id {
			delete(bindings, c)
		}
		bindMu.Unlock()
	})
}

// With 在同步视图构建子树内临时覆写阅读排版读取器，供设置页预览舞台隔离使用。
func With(r ui.Reader[Profile], fn func()) {
	if fn == nil {
		return
	}
	if r == nil {
		fn()
		return
	}
	scopedStack = append(scopedStack, r)
	defer func() {
		scopedStack = scopedStack[:len(scopedStack)-1]
	}()
	fn()
}

// IsBound 报告当前作用域或窗口是否已显式绑定了阅读排版 Profile 读取器。
func IsBound() bool {
	if len(scopedStack) > 0 {
		return true
	}
	if c := safeContext(); c != nil {
		bindMu.RLock()
		_, ok := bindings[c]
		bindMu.RUnlock()
		return ok
	}
	return false
}

// Reader 返回当前局部作用域或窗口绑定的 Profile 读取器；未绑定时返回默认「通透」方案读取器。
func Reader() ui.Reader[Profile] {
	if n := len(scopedStack); n > 0 {
		return scopedStack[n-1]
	}
	if c := safeContext(); c != nil {
		bindMu.RLock()
		b, ok := bindings[c]
		bindMu.RUnlock()
		if ok && b.reader != nil {
			return b.reader
		}
	}
	return staticProfileReader{p: DefaultProfile()}
}

// Peek 非订阅读取当前生效的阅读排版 Profile。
func Peek() Profile {
	return Reader().Peek()
}
