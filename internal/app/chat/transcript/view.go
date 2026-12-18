// view.go 定义 transcript 包的内部视图上下文与入口构造。
package transcript

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type view struct {
	app  *state.App
	host *Host
}

func effectiveCardsHost(host *Host) *cards.Host {
	host = host.orEmpty()
	p := host.PluginSlotsHost
	hasPluginCards := p.MatchToolCard != nil || p.BuildToolCard != nil || p.MatchDeliveryRow != nil || p.BuildDeliveryRow != nil
	if !hasPluginCards {
		return host.Cards
	}
	var merged cards.Host
	if host.Cards != nil {
		merged = *host.Cards
	}
	if merged.MatchToolCard == nil {
		merged.MatchToolCard = p.MatchToolCard
	}
	if merged.BuildToolCard == nil {
		merged.BuildToolCard = p.BuildToolCard
	}
	if merged.MatchDeliveryRow == nil {
		merged.MatchDeliveryRow = p.MatchDeliveryRow
	}
	if merged.BuildDeliveryRow == nil {
		merged.BuildDeliveryRow = p.BuildDeliveryRow
	}
	return &merged
}

func (a *view) matchToolCard(req stateplugins.ToolCardReq) bool {
	if a == nil {
		return false
	}
	if ch := effectiveCardsHost(a.host); ch != nil && ch.MatchToolCard != nil {
		return ch.MatchToolCard(req)
	}
	return false
}

func newView(a *state.App, h *Host) *view {
	return &view{app: a, host: h.orEmpty()}
}

func (a *view) watchDomains(domains ...kit.UIDomain) {
	if a == nil {
		return
	}
	for _, d := range domains {
		_ = a.app.Signals.Watch(d)
	}
}

func (a *view) paneCWD(cp *pane.ChatPane, sv *state.SessionView) string {
	if sid := paneSessionID(cp, sv); sid != "" {
		return a.app.SessionCWD(sid)
	}
	return a.app.CurrentSessionCWD()
}

func (a *view) reducedReader(r ui.Reader[theme.Palette]) func() bool {
	pr := theme.ReducedOf(r)
	return func() bool { return (a != nil && a.app.ReduceMotion()) || pr() }
}

func (a *view) getErrorText() string {
	if a == nil {
		return ""
	}
	return a.app.ErrorText
}

func (a *view) clearErrorText() {
	if a != nil {
		a.app.ErrorText = ""
	}
}

func (a *view) setChatPaneHandle(el ui.Element) {
	if a != nil {
		a.app.ChatPaneHandle = el
	}
}

func (a *view) getPluginSurfaces() *pluginsurface.State {
	if a == nil {
		return nil
	}
	return a.app.PluginSurfaces
}

func (a *view) addQuoteForPane(cp *pane.ChatPane, rawText, from string) {
	if cp == nil {
		cp = a.app.ActivePane()
	}
	if cp == nil || (cp.IsPrimary() && !a.app.Composer.Panes.IsSplit()) {
		if a.host.AddQuote != nil {
			a.host.AddQuote(rawText, from)
			return
		}
		if cp == nil {
			return
		}
	}
	text := strings.TrimSpace(rawText)
	if text == "" {
		return
	}
	comp := cp.EnsureComposer()
	comp.NextQuoteID++
	comp.Quotes = append(comp.Quotes, state.DraftQuote{Id: fmt.Sprintf("%s-q-%d", cp.ID, comp.NextQuoteID), Text: text, From: from, PendingInsert: true})
	if comp.InputHandle.Valid() {
		comp.InputHandle.Focus()
	}
	a.app.Signals.Notify(kit.DomainComposer)
	if cp.IsPopout() && cp.SessionID != "" && a.host.SyncSessionWindowDraft != nil {
		a.host.SyncSessionWindowDraft(cp.SessionID)
	}
}
