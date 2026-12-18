// view.go 定义 composer 包的内部视图上下文与入口解包构造。
package composer

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

type view struct {
	app  *state.App
	host *Host
}

func newView(a *state.App, h *Host) *view {
	return &view{app: a, host: h.orEmpty()}
}

func (a *view) watchDomains(ds ...kit.UIDomain) {
	if a == nil {
		return
	}
	for _, d := range ds {
		_ = a.app.Signals.Watch(d)
	}
}

func (a *view) reducedReader(r ui.Reader[theme.Palette]) func() bool {
	pr := theme.ReducedOf(r)
	return func() bool { return (a != nil && a.app.ReduceMotion()) || pr() }
}
