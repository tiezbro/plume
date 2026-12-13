// sessions.go 管理多连接 SSH 终端标签页生命周期、TOFU 指纹交互、Options.Conn 复用、主题同步与离页保活。
package ssh

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/tokens/theme"
)

type sshTab struct {
	SessionID    string
	HostID       string
	Name         string
	User         string
	Addr         string
	Fingerprint  string
	Live         *domain.LiveSession
	Term         *terminal.Terminal
	TermEl       ui.Element
	Disconnected bool
	ExitCode     int
	InitErr      string
	Metrics      domain.MetricsSnapshot

	// 终端换肤缓存：按 (DarkMix, Shell, Ink, Ok, Danger) 增量调 term.SetTheme(th, th)
	termDarkMix    float32
	termDarkMixSet bool
	termBg         s.Color
	termFg         s.Color
	termOk         s.Color
	termDanger     s.Color
	termFontFamily string
	termFontSize   float32
}

// ActiveTabCount 返回当前保持在内存中的 SSH 终端标签数（离页不关闭）。
func (p *Plugin) ActiveTabCount() int {
	return len(p.tabs)
}

func (p *Plugin) activeTab() *sshTab {
	for _, t := range p.tabs {
		if t.SessionID == p.activeTabID {
			return t
		}
	}
	if len(p.tabs) > 0 {
		p.activeTabID = p.tabs[0].SessionID
		return p.tabs[0]
	}
	return nil
}

func (p *Plugin) connectHostAsync(hostID string) {
	pool := p.Pool()
	if pool == nil || !p.enabled.Load() {
		return
	}
	baseCtx := p.pluginBaseCtx()

	initTheme := buildSSHTerminalTheme(theme.Peek())
	fontFam, fontSize := p.resolvedTerminalFont()

	go func() {
		dialCtx, cancel := context.WithTimeout(baseCtx, 20*time.Second)
		defer cancel()
		ls, err := pool.Connect(dialCtx, hostID, domain.ConnectOptions{Cols: 100, Rows: 30})
		if err != nil {
			if !p.enabled.Load() {
				return
			}
			var unk *domain.HostKeyUnknownError
			if errors.As(err, &unk) {
				p.dispatchUI(func() {
					if !p.enabled.Load() {
						return
					}
					p.tofuModal = &tofuConfirmModal{
						HostID:      hostID,
						Addr:        unk.Addr,
						KeyType:     unk.KeyType,
						Fingerprint: unk.Fingerprint,
					}
					p.notifyModals()
				})
				return
			}
			p.notifyToast(err.Error(), true)
			return
		}
		if !p.enabled.Load() || p.Pool() != pool {
			_ = pool.Disconnect(ls.ID)
			_ = ls.Close()
			return
		}
		p.dispatchUI(func() {
			if !p.enabled.Load() || p.Pool() != pool {
				_ = pool.Disconnect(ls.ID)
				_ = ls.Close()
				return
			}
			p.attachLiveSessionTab(ls, initTheme, fontFam, fontSize)
		})
	}()
}

func (p *Plugin) attachLiveSessionTab(ls *domain.LiveSession, initTheme *terminal.Theme, fontFam string, fontSize float32) {
	snap := ls.Snapshot()
	tab := &sshTab{
		SessionID:      snap.SessionID,
		HostID:         snap.HostID,
		Name:           snap.Name,
		User:           snap.User,
		Addr:           snap.Addr,
		Fingerprint:    snap.Fingerprint,
		Live:           ls,
		termFontFamily: fontFam,
		termFontSize:   fontSize,
	}

	factory := terminal.New
	if p.app != nil && p.app.Panels.NewTerminal != nil {
		factory = p.app.Panels.NewTerminal
	}
	if pty := ls.PTY(); pty != nil {
		sid := snap.SessionID
		term, err := factory(terminal.Options{
			Conn:          pty,
			Font:          terminal.Font{Family: fontFam, Size: fontSize, LineHeight: 1.2},
			Theme:         initTheme,
			DarkTheme:     initTheme,
			Padding:       terminal.Padding{X: 10, Y: 8},
			PaddingColor:  terminal.PaddingExtend,
			NoExitMessage: true,
			OnExit: func(code int) {
				p.dispatchUI(func() {
					for _, cur := range p.tabs {
						if cur.SessionID == sid {
							cur.Disconnected = true
							cur.ExitCode = code
						}
					}
					if g := p.Gate(); g != nil {
						g.DenyForTargetSession(sid, "target SSH session disconnected")
					}
					p.forgetMetricsSession(sid)
					p.syncMetricsTarget()
					p.notifyTabs()
					p.notifyHosts()
					p.notifyApprovals()
					p.notifyMetrics()
				})
			},
		})
		if err != nil {
			tab.InitErr = err.Error()
		} else {
			tab.Term = term
		}
	}

	p.tabs = append(p.tabs, tab)
	p.activeTabID = tab.SessionID
	p.syncMetricsTarget()
	if p.sftpOpen {
		p.openSFTPForActiveTab()
	}
	p.notifyTabs()
	p.notifyHosts()
	p.notifyMetrics()
}

func (p *Plugin) closeTab(sessionID string) {
	idx := -1
	var target *sshTab
	for i, t := range p.tabs {
		if t.SessionID == sessionID {
			idx = i
			target = t
			break
		}
	}
	if idx < 0 || target == nil {
		return
	}
	if target.Term != nil {
		_ = target.Term.Close()
		target.Term = nil
	}
	if g := p.Gate(); g != nil {
		g.DenyForTargetSession(sessionID, "target SSH session closed")
		p.pruneApprovalDrafts(g)
	}
	p.forgetMetricsSession(sessionID)
	if pool := p.Pool(); pool != nil {
		_ = pool.Disconnect(sessionID)
	}
	p.tabs = slices.Delete(p.tabs, idx, idx+1)
	if p.sftpState.sessionID == sessionID {
		p.closeSFTPClient()
	}
	if p.activeTabID == sessionID {
		if len(p.tabs) > 0 {
			p.activeTabID = p.tabs[min(idx, len(p.tabs)-1)].SessionID
		} else {
			p.activeTabID = ""
		}
	}
	p.syncMetricsTarget()
	p.notifyTabs()
	p.notifyHosts()
	p.notifyApprovals()
	p.notifyMetrics()
}

func (p *Plugin) forgetMetricsSession(sessionID string) {
	if poller := p.metricsPoller(); poller != nil {
		poller.ForgetSession(sessionID)
	}
}

func (p *Plugin) pruneApprovalDrafts(g *domain.ApprovalGate) {
	if len(p.approvalDrafts) == 0 || g == nil {
		return
	}
	alive := map[string]bool{}
	for _, req := range g.Pending() {
		alive[req.ID] = true
	}
	for id := range p.approvalDrafts {
		if !alive[id] {
			delete(p.approvalDrafts, id)
		}
	}
}

func (p *Plugin) closeAllTabs() {
	p.closeSFTPClient()
	for _, t := range p.tabs {
		if t.Term != nil {
			_ = t.Term.Close()
			t.Term = nil
		}
	}
	p.tabs = nil
	p.activeTabID = ""
}

func (p *Plugin) syncTabTerminalTheme(tab *sshTab, pal theme.Palette) {
	if tab == nil || tab.Term == nil {
		return
	}
	mix := kit.QuantizedDarkMix(pal.DarkMix)
	if !tab.termDarkMixSet || tab.termDarkMix != mix || tab.termBg != pal.Shell || tab.termFg != pal.Ink || tab.termOk != pal.Ok || tab.termDanger != pal.Danger {
		tab.termDarkMix = mix
		tab.termBg = pal.Shell
		tab.termFg = pal.Ink
		tab.termOk = pal.Ok
		tab.termDanger = pal.Danger
		tab.termDarkMixSet = true
		th := buildSSHTerminalTheme(pal)
		tab.Term.SetTheme(th, th)
	}
	wantFam, wantSize := p.resolvedTerminalFont()
	if tab.termFontFamily != wantFam || tab.termFontSize != wantSize {
		tab.termFontFamily = wantFam
		tab.termFontSize = wantSize
		tab.Term.SetFont(terminal.Font{Family: wantFam, Size: wantSize, LineHeight: 1.2})
	}
}

func (p *Plugin) resolvedTerminalFont() (string, float32) {
	if p.app != nil {
		fam := p.app.ResolvedCodeFont()
		sz := p.app.Prefs.CodeFontSizeValue()
		if sz > 0 {
			return fam, sz
		}
		return fam, 13
	}
	return "", 13
}

func (p *Plugin) syncMetricsTarget() {
	poller := p.metricsPoller()
	if poller == nil {
		return
	}
	tab := p.activeTab()
	if tab == nil || tab.Live == nil || tab.Disconnected {
		poller.SetTarget(nil)
		return
	}
	poller.SetTarget(domain.NewLiveMetricsTarget(tab.Live))
}

// isWindowFocusedOnUI 仅可在 UI 主线程调用，严禁被后台监控协程直接调用。
func (p *Plugin) isWindowFocusedOnUI() bool {
	if p.shellHost != nil && p.shellHost.HasAnyWindowFocused != nil {
		return p.shellHost.HasAnyWindowFocused()
	}
	if p.app != nil && p.app.Host.IsWindowFocused != nil {
		return p.app.Host.IsWindowFocused()
	}
	return true
}

func (p *Plugin) syncMetricsActive() bool {
	onPage := p.app == nil || p.app.MainWindow().ActivePluginRailPage == domain.RailPageID
	focused := onPage && p.isWindowFocusedOnUI()
	prevOn := p.onSSHPage.Swap(onPage)
	prevFocus := p.windowFocused.Swap(focused)
	poller := p.metricsPoller()
	if poller == nil {
		return prevOn != onPage || prevFocus != focused
	}
	nextActive := p.enabled.Load() && onPage && focused
	wasActive := poller.IsActive()
	poller.SetActive(nextActive)
	return wasActive != nextActive || prevOn != onPage || prevFocus != focused
}

func (p *Plugin) onMetricsUpdate(sessionID string, snap domain.MetricsSnapshot) {
	if pool := p.Pool(); pool != nil {
		if ls, ok := pool.Get(sessionID); ok {
			ls.SetMetrics(snap)
		}
	}
	p.dispatchUI(func() {
		for _, t := range p.tabs {
			if t.SessionID == sessionID {
				t.Metrics = snap
			}
		}
		p.notifyMetrics()
	})
}

func (p *Plugin) isHostConnected(hostID string) bool {
	for _, t := range p.tabs {
		if t.HostID == hostID && !t.Disconnected {
			return true
		}
	}
	return false
}

func (p *Plugin) captureTerminalTailRedacted(tab *sshTab, maxLines int) string {
	if tab == nil || tab.Term == nil {
		return ""
	}
	raw := strings.ReplaceAll(tab.Term.Text(), "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	// 去除末尾纯空行后再取末 maxLines 行。
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
