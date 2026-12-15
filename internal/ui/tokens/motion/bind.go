// bind.go 实现每窗口零重建交互动效配置绑定（Bind / Reader / Peek）与局部预览作用域隔离（With）。
// 每个 ui.Context 拥有独立绑定身份，卸载时仅清理自身记录，未绑定时自动按系统减少动态偏好回退至默认清透方案。
package motion

import (
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

type motionBinding struct {
	id     uint64
	reader ui.Reader[Profile]
}

type fallbackProfileReader struct {
	c *ui.Context
}

func (r fallbackProfileReader) Get() Profile {
	if r.c == nil {
		return DefaultProfile()
	}
	return Resolve(Preset(PresetClear), r.c.Preferences().ReduceMotion)
}

func (r fallbackProfileReader) Peek() Profile {
	if r.c == nil {
		return DefaultProfile()
	}
	return Resolve(Preset(PresetClear), ui.Untrack(r.c.Preferences).ReduceMotion)
}

type staticProfileReader struct {
	p Profile
}

func (r staticProfileReader) Get() Profile  { return r.p }
func (r staticProfileReader) Peek() Profile { return r.p }

var (
	motionBindMu   sync.RWMutex
	motionBindings = map[*ui.Context]motionBinding{}
	motionBindSeq  atomic.Uint64
	// scopedMotionStack 仅在主线程视图构建期维护 motion.With 局部预览栈（如交互动效预览舞台）。
	scopedMotionStack []ui.Reader[Profile]
)

func safeMotionContext() (c *ui.Context) {
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	return ui.Current()
}

// StaticReader 返回固定 Profile 的只读 Reader，供单测或静态预览舞台注入。
func StaticReader(p Profile) ui.Reader[Profile] {
	return staticProfileReader{p: p}
}

// Bind 将当前窗口的响应式 Profile 读取器绑定至当前 ui.Context；作用域卸载时按绑定身份安全清除。
func Bind(r ui.Reader[Profile]) {
	c := safeMotionContext()
	if c == nil || r == nil {
		return
	}
	id := motionBindSeq.Add(1)
	motionBindMu.Lock()
	motionBindings[c] = motionBinding{id: id, reader: r}
	motionBindMu.Unlock()
	ui.OnCleanup(func() {
		motionBindMu.Lock()
		if cur, ok := motionBindings[c]; ok && cur.id == id {
			delete(motionBindings, c)
		}
		motionBindMu.Unlock()
	})
}

// With 在同步视图构建子树内临时覆写动效读取器（用于交互动效设置页预览舞台隔离，不污染外层窗口）。
func With(r ui.Reader[Profile], fn func()) {
	if fn == nil {
		return
	}
	if r == nil {
		fn()
		return
	}
	scopedMotionStack = append(scopedMotionStack, r)
	defer func() {
		scopedMotionStack = scopedMotionStack[:len(scopedMotionStack)-1]
	}()
	fn()
}

// Reader 返回当前局部作用域或窗口绑定的 Profile 读取器；未绑定时返回遵循系统减少动态偏好的默认清透读取器。
func Reader() ui.Reader[Profile] {
	if n := len(scopedMotionStack); n > 0 {
		return scopedMotionStack[n-1]
	}
	c := safeMotionContext()
	if c != nil {
		motionBindMu.RLock()
		b, ok := motionBindings[c]
		motionBindMu.RUnlock()
		if ok && b.reader != nil {
			return b.reader
		}
	}
	return fallbackProfileReader{c: c}
}

// Peek 无订阅地读取当前窗口或局部作用域的最新 Profile 快照。
func Peek() Profile {
	return Reader().Peek()
}
