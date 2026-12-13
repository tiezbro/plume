// providers_actions.go 负责供应商连接测试、拉取端点模型列表与导入导出文件的异步执行。
package providers

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/llm/ops"
	"plume/internal/core/llm/transfer"
	"plume/internal/core/providers"
	"plume/internal/infra/locales"
)

type providerTestRun struct {
	seq       uint64
	cancel    context.CancelFunc
	startedAt time.Time
	target    string
}

type providerTestStore struct {
	nextSeq uint64
	runs    map[string]*providerTestRun
}

func providerTestKey(providerID, targetModelID string) string {
	if targetModelID == "" {
		return providerID
	}
	return providerID + "/" + targetModelID
}

// providerTestStoreFor 返回宿主共享的探测状态表，首次写入时在主线程惰性初始化。
func providerTestStoreFor(h *Host) *providerTestStore {
	if h == nil {
		return &providerTestStore{runs: map[string]*providerTestRun{}}
	}
	if h.activeTests == nil {
		h.activeTests = &providerTestStore{runs: map[string]*providerTestRun{}}
	}
	return h.activeTests
}

// providerTestStoreRead 只读返回宿主当前探测状态表，避免查询或取消路径产生额外分配。
func providerTestStoreRead(h *Host) *providerTestStore {
	if h == nil {
		return nil
	}
	return h.activeTests
}

func (a *view) testStore() *providerTestStore {
	if a.host == nil {
		a.host = &Host{}
	}
	return providerTestStoreFor(a.host)
}

func (a *view) activeTestRun(providerID, targetModelID string) *providerTestRun {
	s := providerTestStoreRead(a.host)
	if s == nil {
		return nil
	}
	return s.runs[providerTestKey(providerID, targetModelID)]
}

func (a *view) cancelProviderTest(providerID, targetModelID string) {
	key := providerTestKey(providerID, targetModelID)
	if s := providerTestStoreRead(a.host); s != nil {
		if run, exists := s.runs[key]; exists {
			delete(s.runs, key)
			if run.cancel != nil {
				run.cancel()
			}
		}
	}
	if targetModelID == "" {
		delete(a.settings.SettingsModels.TestingProviders, providerID)
	} else {
		delete(a.settings.SettingsModels.TestingModels, key)
	}
	a.signals.Notify(kit.DomainSettings)
}

// clearProviderTestResult 在连接参数变更、清密钥或删除/断开供应商时清理过时的测试状态，并取消进行中的旧探测。
func (a *view) clearProviderTestResult(providerID string) {
	a.cancelProviderTest(providerID, "")
	delete(a.settings.SettingsModels.ProviderTestResults, providerID)
	prefix := providerID + "/"
	if s := providerTestStoreRead(a.host); s != nil {
		for key, run := range s.runs {
			if strings.HasPrefix(key, prefix) {
				delete(s.runs, key)
				if run.cancel != nil {
					run.cancel()
				}
			}
		}
	}
	for key := range a.settings.SettingsModels.TestingModels {
		if strings.HasPrefix(key, prefix) {
			delete(a.settings.SettingsModels.TestingModels, key)
		}
	}
	for key := range a.settings.SettingsModels.ModelTestResults {
		if strings.HasPrefix(key, prefix) {
			delete(a.settings.SettingsModels.ModelTestResults, key)
		}
	}
	a.signals.Notify(kit.DomainSettings)
}

func probeTargetDisplayName(p llm.ProviderConfig, targetModelID string) string {
	if mod := ops.ResolveProviderProbeModel(p, targetModelID); mod != nil {
		if strings.TrimSpace(mod.Name) != "" {
			return strings.TrimSpace(mod.Name)
		}
		return mod.ModelID
	}
	if targetModelID != "" {
		return targetModelID
	}
	return "/v1/models"
}

func formatProviderTestToast(m locales.Messages, providerName, target string, res llm.ProviderTestResult) ui.Toast {
	label := strings.TrimSpace(res.Message)
	if label == "" {
		label = target
	}
	if label == "" {
		label = providerName
	}
	if res.OK {
		title := fmt.Sprintf("%s · %s", m.ProviderTestPassed(), label)
		if res.LatencyMs > 0 {
			title = fmt.Sprintf("%s · %s (%dms)", m.ProviderTestPassed(), label, res.LatencyMs)
		}
		return ui.Toast{Title: title, Type: "success"}
	}
	title := m.ProviderTestFailed()
	if strings.TrimSpace(providerName) != "" {
		title = fmt.Sprintf("%s · %s", m.ProviderTestFailed(), providerName)
	}
	return ui.Toast{Title: title, Description: res.Message, Type: "error"}
}

func (a *view) runProviderTest(providerID, targetModelID string) {
	if providerID == providers.ChatGPTProviderID && a.settings.SettingsModels.ChatgptDeleting {
		return
	}
	p := a.findDisplayProvider(providerID)
	if p == nil {
		return
	}
	st := &a.settings.SettingsModels
	key := providerTestKey(providerID, targetModelID)
	if targetModelID == "" {
		if st.TestingProviders == nil {
			st.TestingProviders = map[string]bool{}
		}
		if st.TestingProviders[providerID] {
			return
		}
		st.TestingProviders[providerID] = true
	} else {
		if st.TestingModels == nil {
			st.TestingModels = map[string]bool{}
		}
		if st.TestingModels[key] {
			return
		}
		st.TestingModels[key] = true
	}

	snap := *p
	if snap.ID == providers.ChatGPTProviderID && snap.ManagedBy == providers.ChatGPTPluginID &&
		snap.Route == llm.ProviderRouteChatGPTPlan && strings.TrimRight(strings.TrimSpace(snap.BaseURL), "/") == providers.ChatGPTBaseURL {
		if src := a.ensureChatGPTSource(); src != nil {
			snap.TokenSource = src.OAuth().EnsureAccessToken
		}
	}
	client := a.providerHTTPClient()
	if client == nil {
		client = llm.DefaultStreamHTTPClient
	}
	// 因为应用退出时会取消 LifeCtx，所以探测上下文优先派生自 LifeCtx 以自动中止未完成请求与计时协程。
	parentCtx := context.Background()
	if a.rt != nil && a.rt.LifeCtx != nil {
		parentCtx = a.rt.LifeCtx
	}
	probeCtx, cancel := context.WithCancel(parentCtx)
	target := probeTargetDisplayName(snap, targetModelID)
	store := a.testStore()
	store.nextSeq++
	seq := store.nextSeq
	store.runs[key] = &providerTestRun{seq: seq, cancel: cancel, startedAt: time.Now(), target: target}
	a.signals.Notify(kit.DomainSettings)

	rt := a.rt
	run := func(async bool) {
		defer cancel()
		res := ops.TestProviderConnection(probeCtx, snap, targetModelID, client)
		finish := func() {
			cur := a.activeTestRun(providerID, targetModelID)
			if cur == nil || cur.seq != seq {
				// 已被用户取消或已被新一轮探测替换，直接丢弃旧回调。
				return
			}
			delete(store.runs, key)
			if providerID == providers.ChatGPTProviderID {
				a.refreshChatGPTProviders()
				a.rebuildModels()
			}
			if targetModelID == "" {
				delete(a.settings.SettingsModels.TestingProviders, providerID)
				if a.settings.SettingsModels.ProviderTestResults == nil {
					a.settings.SettingsModels.ProviderTestResults = map[string]llm.ProviderTestResult{}
				}
				a.settings.SettingsModels.ProviderTestResults[providerID] = res
			} else {
				delete(a.settings.SettingsModels.TestingModels, key)
				if a.settings.SettingsModels.ModelTestResults == nil {
					a.settings.SettingsModels.ModelTestResults = map[string]llm.ProviderTestResult{}
				}
				a.settings.SettingsModels.ModelTestResults[key] = res
			}
			m := locales.In(i18n.Locale())
			a.pushToast(formatProviderTestToast(m, snap.Name, target, res))
			a.signals.Notify(kit.DomainSettings)
		}
		if async {
			// 应用生命周期已取消时不再向 UI 派发退出态取消结果。
			if parentCtx.Err() != nil {
				return
			}
			rt.Dispatch(finish)
			return
		}
		finish()
	}
	if rt == nil || !rt.HasDispatch() {
		run(false)
		return
	}
	tickSig := a.settings.SettingsModels.EnsureTestElapsedTick()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-probeCtx.Done():
				return
			case <-ticker.C:
				rt.Dispatch(func() { tickSig.Set(tickSig.Peek() + 1) })
			}
		}
	}()
	rt.Spawn(func() { run(true) })
}

func (a *view) runProviderFetchModels(providerID string) {
	p := a.findDisplayProvider(providerID)
	if p == nil || p.ManagedBy != "" {
		return
	}
	st := &a.settings.SettingsModels
	if st.FetchingProviders == nil {
		st.FetchingProviders = map[string]bool{}
	}
	if st.FetchingProviders[providerID] {
		return
	}
	st.FetchingProviders[providerID] = true
	st.FetchError = ""
	a.signals.Notify(kit.DomainSettings)
	snap, client := *p, a.providerHTTPClient()
	if client == nil {
		client = http.DefaultClient
	}
	update := a.rt.Dispatch
	go func() {
		res := ops.FetchProviderModels(context.Background(), snap, client)
		update(func() {
			delete(a.settings.SettingsModels.FetchingProviders, providerID)
			if !res.OK {
				if a.settings.SettingsModels.SelectedID == providerID {
					a.settings.SettingsModels.FetchError = res.Error
				}
				a.signals.Notify(kit.DomainSettings)
				return
			}
			if a.settings.SettingsOpen && a.settings.SettingsSection == state.SecModels && a.settings.SettingsModels.SelectedID == providerID {
				a.settings.SettingsModels.OpenFetchModal(providerID, res.Models)
			}
			a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
		})
	}()
}

func (a *view) exportProvidersFile() {
	if a.appHost.SaveFileDialog == nil || len(*a.providers) == 0 {
		return
	}
	body, containsSecrets, err := transfer.SerializeProviderBundle(*a.providers)
	if err != nil {
		a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	saveFn, update := a.appHost.SaveFileDialog, a.rt.Dispatch
	count := len(*a.providers)
	go func() {
		path, err := saveFn(mygo.SaveDialogOptions{
			Title: locales.ProviderTransferExportTitle(),
			// 文件夹里按眼睛排序的名字，所以用本地时间。
			DefaultPath: "plume-providers-" + time.Now().Format("20060102-1504") + ".json",
			Filters:     []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || path == "" {
			return
		}
		writeErr := transfer.WriteProviderBundle(path, body)
		update(func() {
			if writeErr != nil {
				a.pushToast(ui.Toast{Title: writeErr.Error(), Type: "error"})
				return
			}
			if containsSecrets {
				a.pushToast(ui.Toast{Title: locales.ProviderTransferExportedWithKeys(count), Type: "warning"})
				return
			}
			a.pushToast(ui.Toast{Title: locales.ProviderTransferExported(count), Type: "success"})
		})
	}()
}

func (a *view) openProviderImportPicker() {
	if a.appHost.OpenFileDialog == nil {
		return
	}
	openFn, update := a.appHost.OpenFileDialog, a.rt.Dispatch
	existing := append([]llm.ProviderConfig(nil), (*a.providers)...)
	go func() {
		paths, err := openFn(mygo.OpenDialogOptions{
			Title:   locales.ProviderTransferImportTitle(),
			Filters: []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		raw, readErr := os.ReadFile(paths[0])
		update(func() {
			if readErr != nil {
				a.pushToast(ui.Toast{Title: readErr.Error(), Type: "error"})
				return
			}
			preview := transfer.PreviewProviderImport(string(raw), existing)
			if !preview.OK {
				a.pushToast(ui.Toast{Title: ProviderImportProblemText(preview.Problem), Type: "error"})
				return
			}
			if a.settings.SettingsOpen && a.settings.SettingsSection == state.SecModels {
				a.settings.SettingsModels.OpenImportModal(preview)
				a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			}
		})
	}()
}

func (a *view) confirmProviderImport(chosen []llm.ProviderConfig) {
	if len(chosen) == 0 {
		return
	}
	providers := transfer.ApplyProviderImport(*a.providers, chosen)
	if err := a.persistProviders(providers); err != nil {
		a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
		return
	}
	*a.providers = providers
	a.rebuildModels()
	a.settings.SettingsModels.ImportModal = nil
	if cur := a.findDisplayProvider(a.settings.SettingsModels.SelectedID); cur != nil {
		a.settings.SettingsModels.SyncEditorDraft(cur)
	} else if len(*a.providers) > 0 {
		a.selectSettingsProvider((*a.providers)[0].ID)
	}
	a.pushToast(ui.Toast{Title: locales.ProviderTransferImported(len(chosen)), Type: "success"})
}

// providerImportProblemText 把导入预览的问题类别翻成给人看的话（对齐 Electron PROBLEM_MESSAGE）。
func ProviderImportProblemText(problem string) string {
	switch problem {
	case "not-json":
		return locales.ProviderTransferErrorNotJson()
	case "too-new":
		return locales.ProviderTransferErrorTooNew()
	case "no-providers":
		return locales.ProviderTransferErrorNoProviders()
	default:
		return locales.ProviderTransferErrorNotBundle()
	}
}
