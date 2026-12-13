// shortcuts.go 实现跨插件隔离的全局快捷键注册表、冲突检测、引导期挂起/恢复与触发通知派发。
package screenhost

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/runtime/capext"
)

type shortcutKey struct {
	pluginID string
	id       string
}

type shortcutEntry struct {
	pluginID    string
	id          string
	accelerator string
	seq         uint64
	bound       bool
	conflict    bool
	invalid     bool
	message     string
}

type mygoHotkeyBinder struct{}

func (mygoHotkeyBinder) Register(acc string, fn func()) error {
	if !mygo.App.IsReady() {
		return nil
	}
	return mygo.GlobalShortcut.Register(acc, fn)
}

func (mygoHotkeyBinder) Unregister(acc string) {
	if mygo.App.IsReady() {
		mygo.GlobalShortcut.Unregister(acc)
	}
}

// NormalizeAccelerator 规范化快捷键字符串（去除多余空格、统一各段首字母大写）；空串保持为空。
func NormalizeAccelerator(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "+")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			continue
		}
		switch strings.ToLower(tok) {
		case "cmdorctrl", "commandorcontrol":
			out = append(out, "CmdOrCtrl")
		case "cmd", "command", "meta", "super":
			out = append(out, "Cmd")
		case "ctrl", "control":
			out = append(out, "Ctrl")
		case "alt", "option", "opt":
			out = append(out, "Alt")
		case "shift":
			out = append(out, "Shift")
		default:
			if len(tok) == 1 {
				out = append(out, strings.ToUpper(tok))
			} else {
				out = append(out, strings.ToUpper(tok[:1])+tok[1:])
			}
		}
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "+")
}

// RegisterShortcut 为指定插件注册或替换全局快捷键；accelerator 为空等价于注销。
func (s *Service) RegisterShortcut(ctx context.Context, pluginID, id, accelerator string) (capext.ShortcutStatus, error) {
	if s == nil {
		return capext.ShortcutStatus{}, pluginapi.NewError(pluginapi.CodeProcessExited, "screenhost unavailable")
	}
	pid := strings.TrimSpace(pluginID)
	sid := strings.TrimSpace(id)
	if pid == "" || sid == "" {
		return capext.ShortcutStatus{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "pluginId and shortcut id are required")
	}
	acc := NormalizeAccelerator(accelerator)
	if acc == "" {
		if err := s.UnregisterShortcut(ctx, pid, sid); err != nil {
			return capext.ShortcutStatus{}, err
		}
		return capext.ShortcutStatus{Suspended: s.suspended.Load()}, nil
	}

	var status capext.ShortcutStatus
	if err := s.runOnMain(ctx, func() {
		status = s.registerShortcutOnMain(pid, sid, acc)
	}); err != nil {
		return capext.ShortcutStatus{}, err
	}
	return status, nil
}

// UnregisterShortcut 注销指定插件的某条全局快捷键。
func (s *Service) UnregisterShortcut(ctx context.Context, pluginID, id string) error {
	if s == nil {
		return nil
	}
	key := shortcutKey{pluginID: strings.TrimSpace(pluginID), id: strings.TrimSpace(id)}
	return s.runOnMain(ctx, func() {
		s.unregisterKeyOnMain(key)
	})
}

// ShortcutStatus 查询指定插件某条全局快捷键的当前注册与冲突状态。
func (s *Service) ShortcutStatus(_ context.Context, pluginID, id string) (capext.ShortcutStatus, error) {
	if s == nil {
		return capext.ShortcutStatus{}, nil
	}
	key := shortcutKey{pluginID: strings.TrimSpace(pluginID), id: strings.TrimSpace(id)}
	s.shortcutMu.RLock()
	defer s.shortcutMu.RUnlock()
	entry, ok := s.shortcuts[key]
	if !ok {
		return capext.ShortcutStatus{Suspended: s.suspended.Load()}, nil
	}
	return s.entryStatusLocked(entry), nil
}

// SetShortcutsSuspended 在引导页等场景临时挂起全部外部插件全局快捷键，结束时自动重新绑定。
func (s *Service) SetShortcutsSuspended(suspended bool) {
	if s == nil {
		return
	}
	prev := s.suspended.Swap(suspended)
	if prev == suspended {
		return
	}
	// 因为本方法会在 UI 主线程（引导页开关）及启动未绑窗前（ExpectAsyncDispatch）调用，
	// 同步等待 PostUI 会导致主线程自锁或启动挂起，所以仅经 postUI 异步投递至主线程串行同步。
	s.postUI(func() {
		s.syncShortcutsSuspendedOnMain()
	})
}

func (s *Service) registerShortcutOnMain(pid, sid, acc string) capext.ShortcutStatus {
	key := shortcutKey{pluginID: pid, id: sid}
	entry := &shortcutEntry{
		pluginID:    pid,
		id:          sid,
		accelerator: acc,
		seq:         s.gestureSeq.Add(1),
	}

	s.shortcutMu.Lock()
	accToUnreg := s.detachBoundLocked(key)
	s.shortcuts[key] = entry
	s.shortcutMu.Unlock()

	if accToUnreg != "" {
		s.cfg.HotkeyBinder.Unregister(accToUnreg)
	}
	s.bindEntryOnMain(key, entry)

	s.shortcutMu.RLock()
	status := s.entryStatusLocked(entry)
	s.shortcutMu.RUnlock()
	return status
}

func (s *Service) unregisterKeyOnMain(key shortcutKey) {
	s.shortcutMu.Lock()
	accToUnreg := s.detachBoundLocked(key)
	delete(s.shortcuts, key)
	s.shortcutMu.Unlock()
	if accToUnreg != "" {
		s.cfg.HotkeyBinder.Unregister(accToUnreg)
	}
}

func (s *Service) syncShortcutsSuspendedOnMain() {
	if s.suspended.Load() {
		s.shortcutMu.Lock()
		var toUnreg []string
		for key := range s.shortcuts {
			if acc := s.detachBoundLocked(key); acc != "" {
				toUnreg = append(toUnreg, acc)
			}
		}
		s.shortcutMu.Unlock()
		for _, acc := range toUnreg {
			s.cfg.HotkeyBinder.Unregister(acc)
		}
		return
	}

	type pendingItem struct {
		key   shortcutKey
		entry *shortcutEntry
	}
	s.shortcutMu.Lock()
	items := make([]pendingItem, 0, len(s.shortcuts))
	for key, entry := range s.shortcuts {
		if entry != nil && !entry.bound && !entry.conflict && !entry.invalid {
			items = append(items, pendingItem{key: key, entry: entry})
		}
	}
	s.shortcutMu.Unlock()

	slices.SortFunc(items, func(a, b pendingItem) int {
		return cmp.Compare(a.entry.seq, b.entry.seq)
	})
	for _, it := range items {
		if s.suspended.Load() {
			return
		}
		s.bindEntryOnMain(it.key, it.entry)
	}
}

func (s *Service) unregisterPluginShortcuts(pluginID string) {
	// 因为 ClosePlugin 可能在 UI 主线程（停用插件）或后台实例退出回调中触发，
	// 所以统一经 postUI 异步投递至主线程无锁注销，避免主线程自锁与 AB-BA 死锁。
	s.postUI(func() {
		s.shortcutMu.Lock()
		var toUnreg []string
		for key := range s.shortcuts {
			if key.pluginID == pluginID {
				if acc := s.detachBoundLocked(key); acc != "" {
					toUnreg = append(toUnreg, acc)
				}
				delete(s.shortcuts, key)
			}
		}
		s.shortcutMu.Unlock()
		for _, acc := range toUnreg {
			s.cfg.HotkeyBinder.Unregister(acc)
		}
	})
}

func (s *Service) unregisterAllShortcuts() {
	// 因为 CloseAll 在宿主退出期主线程调用（此时 Runtime.UI 已封闭、PostUI 会丢弃回调），
	// 所以直接短持锁摘除映射后在锁外逐一注销。
	s.shortcutMu.Lock()
	var toUnreg []string
	for key := range s.shortcuts {
		if acc := s.detachBoundLocked(key); acc != "" {
			toUnreg = append(toUnreg, acc)
		}
		delete(s.shortcuts, key)
	}
	s.shortcutMu.Unlock()
	for _, acc := range toUnreg {
		s.cfg.HotkeyBinder.Unregister(acc)
	}
}

// detachBoundLocked 在持有 shortcutMu 写锁期间清理 key 的绑定状态，返回需在锁外注销的快捷键串。
func (s *Service) detachBoundLocked(key shortcutKey) string {
	prev, ok := s.shortcuts[key]
	if !ok || prev == nil || !prev.bound {
		return ""
	}
	var accToUnreg string
	if owner, owned := s.boundByAcc[prev.accelerator]; owned && owner == key {
		delete(s.boundByAcc, prev.accelerator)
		accToUnreg = prev.accelerator
	}
	prev.bound = false
	return accToUnreg
}

func (s *Service) bindEntryOnMain(key shortcutKey, entry *shortcutEntry) {
	if entry == nil || entry.accelerator == "" {
		return
	}
	if s.suspended.Load() {
		s.shortcutMu.Lock()
		entry.bound = false
		entry.conflict = false
		entry.invalid = false
		entry.message = ""
		s.shortcutMu.Unlock()
		return
	}

	s.shortcutMu.Lock()
	if s.shortcuts[key] != entry {
		s.shortcutMu.Unlock()
		return
	}
	if owner, exists := s.boundByAcc[entry.accelerator]; exists && owner != key {
		entry.bound = false
		entry.conflict = true
		entry.invalid = false
		entry.message = "shortcut already registered by " + owner.pluginID
		s.shortcutMu.Unlock()
		return
	}
	_, isProd := s.cfg.HotkeyBinder.(mygoHotkeyBinder)
	if isProd && !mygo.App.IsReady() {
		entry.bound = false
		entry.conflict = false
		entry.invalid = false
		entry.message = ""
		s.shortcutMu.Unlock()
		s.whenReadyOnce.Do(func() {
			mygo.App.WhenReady(func() {
				s.rebindPendingAfterReady()
			})
		})
		return
	}
	s.shortcutMu.Unlock()

	pid, sid, acc := entry.pluginID, entry.id, entry.accelerator
	// 因为 mygo.GlobalShortcut.Register 内部会同步切主线程，所以严禁持有 shortcutMu 调用 HotkeyBinder。
	err := s.cfg.HotkeyBinder.Register(acc, func() {
		if s.suspended.Load() {
			return
		}
		if s.cfg.OnShortcutTriggered != nil {
			s.cfg.OnShortcutTriggered(pid, pluginapi.ShortcutTriggeredEvent{
				ID:           sid,
				Accelerator:  acc,
				GestureToken: s.mintGestureToken("hk"),
			})
		}
	})

	var needUnreg bool
	s.shortcutMu.Lock()
	if err != nil {
		msg := err.Error()
		entry.bound = false
		entry.conflict = true
		entry.invalid = isInvalidShortcutErr(msg)
		entry.message = msg
	} else if s.shortcuts[key] != entry || s.suspended.Load() {
		entry.bound = false
		if _, owned := s.boundByAcc[acc]; !owned {
			needUnreg = true
		}
	} else if owner, exists := s.boundByAcc[acc]; exists && owner != key {
		entry.bound = false
		entry.conflict = true
		entry.invalid = false
		entry.message = "shortcut already registered by " + owner.pluginID
	} else {
		entry.bound = true
		entry.conflict = false
		entry.invalid = false
		entry.message = ""
		s.boundByAcc[acc] = key
	}
	s.shortcutMu.Unlock()

	if needUnreg {
		s.cfg.HotkeyBinder.Unregister(acc)
	}
}

func (s *Service) rebindPendingAfterReady() {
	if s.suspended.Load() {
		return
	}
	type pendingItem struct {
		key   shortcutKey
		entry *shortcutEntry
	}
	s.shortcutMu.Lock()
	items := make([]pendingItem, 0, len(s.shortcuts))
	for key, entry := range s.shortcuts {
		if entry != nil && !entry.bound && entry.accelerator != "" {
			items = append(items, pendingItem{key: key, entry: entry})
		}
	}
	s.shortcutMu.Unlock()

	slices.SortFunc(items, func(a, b pendingItem) int {
		return cmp.Compare(a.entry.seq, b.entry.seq)
	})
	for _, it := range items {
		if s.suspended.Load() {
			return
		}
		s.bindEntryOnMain(it.key, it.entry)
	}
}

func (s *Service) entryStatusLocked(entry *shortcutEntry) capext.ShortcutStatus {
	if entry == nil {
		return capext.ShortcutStatus{Suspended: s.suspended.Load()}
	}
	return capext.ShortcutStatus{
		Registered:  entry.bound,
		Conflict:    entry.conflict,
		Invalid:     entry.invalid,
		Suspended:   s.suspended.Load(),
		Accelerator: entry.accelerator,
		Message:     entry.message,
	}
}

func isInvalidShortcutErr(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "invalid") || strings.Contains(low, "unknown key") || strings.Contains(low, "parse")
}
