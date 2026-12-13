// ext_catalog_owned_write_test.go 回归市场首帧加载须离开保留视图反应体再变更宿主信号。
package extensions

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	stateext "plume/internal/app/state/extensions"
)

func TestCatalogInitialFetchRunsOutsideReactiveBody(t *testing.T) {
	hub := &stateext.HubState{}
	calls := 0
	var changed *ui.Signal[int]
	host := HubHost{MarketOpsHost: MarketOpsHost{OnEnsureMarketCatalog: func(bool) { calls++; hub.Market.CatalogLoading = true; changed.Set(calls) }}}
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Width(980), s.Height(760))
		changed = ui.NewSignal(0)
		BuildHubPage(hub, host)
	}, 980, 760)
	t.Cleanup(tester.Close)
	tester.Frame()
	tester.Frame()
	if calls != 1 {
		t.Fatalf("首次目录请求次数 %d", calls)
	}
	if writes := tester.OwnedWrites(); len(writes) != 0 {
		t.Fatalf("目录请求在反应体写信号 %v", writes)
	}
}
