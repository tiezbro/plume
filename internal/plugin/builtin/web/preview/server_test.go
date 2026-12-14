// server_test.go 通过 plugintest 端到端验证 plume.preview 纯契约插件的：
// 零仓库内部包与零第三方导入自检、纯净 doc.go、清单校验、ContractSpec 热重启收敛、
// preview 工具预检阻断/发布、StartPaneItem 多语刷新与 session.opened/session.deleted 生命周期闭环。
package preview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func allPreviewCapabilities() []pluginapi.Capability {
	return []pluginapi.Capability{
		pluginapi.CapWebPreview,
		pluginapi.CapUIPublish,
		pluginapi.CapUIHostAction,
	}
}

type fakePreviewHost struct {
	mu               sync.Mutex
	nextID           int
	artifacts        map[string]pluginapi.PreviewArtifactView
	orderBySess      map[string][]string
	dirtyBySess      map[string][]pluginapi.PreviewStateChangeView
	checkErrs        map[string][]string
	checkConsoleErrs map[string][]string
	controls         []pluginapi.WebPreviewControlRequest
	captures         []pluginapi.WebPreviewCaptureRequest
	tweakCalls       []pluginapi.WebPreviewSetTweaksRequest
	deletedSessions  []string
	deleteCh         chan string
}

func newFakePreviewHost() *fakePreviewHost {
	return &fakePreviewHost{
		artifacts:        make(map[string]pluginapi.PreviewArtifactView),
		orderBySess:      make(map[string][]string),
		dirtyBySess:      make(map[string][]pluginapi.PreviewStateChangeView),
		checkErrs:        make(map[string][]string),
		checkConsoleErrs: make(map[string][]string),
		deleteCh:         make(chan string, 8),
	}
}

func (f *fakePreviewHost) handleCapability(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	if req.Capability != pluginapi.CapWebPreview {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unexpected capability")
	}
	switch req.Action {
	case pluginapi.WebPreviewActionCreate:
		return f.handleCreate(req)
	case pluginapi.WebPreviewActionGet:
		return f.handleGet(req)
	case pluginapi.WebPreviewActionList:
		return f.handleList(req)
	case pluginapi.WebPreviewActionSetTweaks:
		return f.handleSetTweaks(req)
	case pluginapi.WebPreviewActionCapture:
		return f.handleCapture(req)
	case pluginapi.WebPreviewActionDrainDirty:
		return f.handleDrainDirty(req)
	case pluginapi.WebPreviewActionControl:
		return f.handleControl(req)
	case pluginapi.WebPreviewActionDeleteSession:
		return f.handleDeleteSession(req)
	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported action")
	}
}

func (f *fakePreviewHost) handleCreate(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewCreateRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	sid := firstNonEmpty(in.SessionID, req.SessionID, "sess-1")
	hasSource := in.HTML != "" || len(in.Files) > 0 || in.Path != ""

	f.mu.Lock()
	defer f.mu.Unlock()

	if !in.Check && !hasSource {
		art, ok := f.artifacts[in.SnapshotID]
		if !ok || art.SessionID != sid {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "snapshot not found")
		}
		if !art.Checked || !art.CheckedOK {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(
				pluginapi.CodeInvalidArgument,
				"preview: snapshot must pass check:true with zero errors before publishing by id",
			)
		}
		if in.Title != "" {
			art.Title = in.Title
		}
		if in.Height > 0 {
			art.Height = in.Height
		}
		if len(in.State) > 0 {
			art.State = append(json.RawMessage(nil), in.State...)
		}
		art.Published = true
		art.UpdatedAtUnix = 1700000200
		f.artifacts[art.SnapshotID] = art
		return marshalCapResult(pluginapi.WebPreviewCreateResponse{
			Artifact:      art,
			OK:            true,
			ScreenshotRef: art.PosterMediaRef,
			Width:         640,
		})
	}

	snapID := in.SnapshotID
	if snapID == "" {
		f.nextID++
		snapID = fmt.Sprintf("prv-%04d", f.nextID)
	}
	art, existed := f.artifacts[snapID]
	if !existed {
		art = pluginapi.PreviewArtifactView{
			SnapshotID: snapID,
			SessionID:  sid,
			Title:      "Interactive Preview",
			Height:     360,
		}
		f.orderBySess[sid] = append(f.orderBySess[sid], snapID)
	}
	if in.Title != "" {
		art.Title = in.Title
	}
	if in.Height > 0 {
		art.Height = in.Height
	}
	if len(in.State) > 0 {
		art.State = append(json.RawMessage(nil), in.State...)
	}
	switch {
	case in.HTML != "":
		art.SourceKind = "html"
	case len(in.Files) > 0:
		art.SourceKind = "files"
	case in.Path != "":
		art.SourceKind = "path"
	}
	art.UpdatedAtUnix = 1700000100

	if in.Check {
		ex := append([]string(nil), f.checkErrs[snapID]...)
		ce := append([]string(nil), f.checkConsoleErrs[snapID]...)
		if strings.Contains(in.HTML, "THROW_ERR") {
			ex = append(ex, "ReferenceError: boom is not defined")
		}
		if strings.Contains(in.HTML, "CONSOLE_ERR") {
			ce = append(ce, "console.error: failed init")
		}
		ok := len(ex) == 0 && len(ce) == 0
		art.Checked = true
		art.CheckedOK = ok
		art.Published = false
		art.LastCheckErrors = append(append([]string(nil), ex...), ce...)
		art.PosterMediaRef = "media://" + sid + "/" + snapID + "-check.png"
		f.artifacts[snapID] = art
		return marshalCapResult(pluginapi.WebPreviewCreateResponse{
			Artifact:      art,
			OK:            ok,
			Exceptions:    ex,
			ConsoleErrors: ce,
			ScreenshotRef: art.PosterMediaRef,
			Width:         640,
		})
	}

	art.Published = true
	art.PosterMediaRef = "media://" + sid + "/" + snapID + "-poster.png"
	f.artifacts[snapID] = art
	return marshalCapResult(pluginapi.WebPreviewCreateResponse{
		Artifact:      art,
		OK:            true,
		ScreenshotRef: art.PosterMediaRef,
		Width:         640,
	})
}

func (f *fakePreviewHost) handleGet(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewGetRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	art, ok := f.artifacts[in.SnapshotID]
	if !ok {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "snapshot not found")
	}
	return marshalCapResult(art)
}

func (f *fakePreviewHost) handleList(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewListRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	sid := firstNonEmpty(in.SessionID, req.SessionID)
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := f.orderBySess[sid]
	items := make([]pluginapi.PreviewArtifactView, 0, len(ids))
	for _, id := range ids {
		if art, ok := f.artifacts[id]; ok {
			items = append(items, art)
		}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	return marshalCapResult(pluginapi.WebPreviewListResponse{
		Items:   items,
		Total:   len(items),
		Offset:  in.Offset,
		Limit:   limit,
		HasMore: false,
	})
}

func (f *fakePreviewHost) handleSetTweaks(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewSetTweaksRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tweakCalls = append(f.tweakCalls, in)
	art, ok := f.artifacts[in.SnapshotID]
	if !ok {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "snapshot not found")
	}
	if in.Schema != nil {
		cp := *in.Schema
		art.Tweak = &cp
	}
	if len(in.State) > 0 {
		art.State = append(json.RawMessage(nil), in.State...)
		art.StateVersion++
	}
	f.artifacts[in.SnapshotID] = art
	return marshalCapResult(art)
}

func (f *fakePreviewHost) handleCapture(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewCaptureRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captures = append(f.captures, in)
	art, ok := f.artifacts[in.SnapshotID]
	if !ok {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "snapshot not found")
	}
	return marshalCapResult(pluginapi.WebPreviewCaptureResponse{
		SnapshotID: art.SnapshotID,
		MediaRef:   "media://" + art.SessionID + "/" + art.SnapshotID + "-full.png",
		MIME:       "image/png",
		Width:      800,
		Height:     1600,
		Bytes:      4096,
	})
}

func (f *fakePreviewHost) handleDrainDirty(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewDrainDirtyRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	sid := firstNonEmpty(in.SessionID, req.SessionID)
	f.mu.Lock()
	defer f.mu.Unlock()
	changes := append([]pluginapi.PreviewStateChangeView(nil), f.dirtyBySess[sid]...)
	delete(f.dirtyBySess, sid)
	return marshalCapResult(pluginapi.WebPreviewDrainDirtyResponse{
		SessionID: sid,
		Changes:   changes,
	})
}

func (f *fakePreviewHost) handleControl(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewControlRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.controls = append(f.controls, in)
	art, ok := f.artifacts[in.SnapshotID]
	if !ok {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "snapshot not found")
	}
	switch in.Op {
	case "move_to_panel":
		art.InPanel = true
	case "return_from_panel":
		art.InPanel = false
	}
	f.artifacts[in.SnapshotID] = art
	return marshalCapResult(art)
}

func (f *fakePreviewHost) handleDeleteSession(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	var in pluginapi.WebPreviewDeleteSessionRequest
	if err := json.Unmarshal(req.Payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
	}
	sid := firstNonEmpty(in.SessionID, req.SessionID)
	f.mu.Lock()
	f.deletedSessions = append(f.deletedSessions, sid)
	for _, id := range f.orderBySess[sid] {
		delete(f.artifacts, id)
	}
	delete(f.orderBySess, sid)
	delete(f.dirtyBySess, sid)
	f.mu.Unlock()
	select {
	case f.deleteCh <- sid:
	default:
	}
	return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
}

func (f *fakePreviewHost) seedArtifact(art pluginapi.PreviewArtifactView) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, existed := f.artifacts[art.SnapshotID]; !existed {
		f.orderBySess[art.SessionID] = append(f.orderBySess[art.SessionID], art.SnapshotID)
	}
	f.artifacts[art.SnapshotID] = art
}

func (f *fakePreviewHost) seedDirty(sid string, ch ...pluginapi.PreviewStateChangeView) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dirtyBySess[sid] = append(f.dirtyBySess[sid], ch...)
}

func (f *fakePreviewHost) seedTweakSchema(snapID string, schema pluginapi.PreviewTweakSchema) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if art, ok := f.artifacts[snapID]; ok {
		cp := schema
		art.Tweak = &cp
		f.artifacts[snapID] = art
	}
}

func marshalCapResult(v any) (pluginapi.CapabilityResult, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	return pluginapi.CapabilityResult{Data: b}, nil
}

func waitForPublishedDoc(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody, doc uischema.Document) bool,
) (pluginapi.UIPublishBody, uischema.Document) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if len(pubs[i].Document) == 0 {
				continue
			}
			doc, err := uischema.DecodeDocument(pubs[i].Document)
			if err != nil {
				t.Fatalf("invalid published document (%s): %v raw=%s", desc, err, string(pubs[i].Document))
			}
			if match(pubs[i], doc) {
				return pubs[i], doc
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for published doc (%s), total pubs=%d", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}, uischema.Document{}
		case <-ticker.C:
		}
	}
}

func waitForPublishedEvent(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody) bool,
) pluginapi.UIPublishBody {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if pubs[i].Event != "" && match(pubs[i]) {
				return pubs[i]
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for published event (%s), total pubs=%d", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}
		case <-ticker.C:
		}
	}
}

func waitForHostAction(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(uischema.HostAction) bool,
) uischema.HostAction {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	for {
		acts := h.HostActions()
		for i := len(acts) - 1; i >= 0; i-- {
			if match(acts[i]) {
				return acts[i]
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for host action (%s), got=%+v", desc, h.HostActions())
			return uischema.HostAction{}
		case <-ticker.C:
		}
	}
}

func assertPluginErrorCode(t *testing.T, err error, want pluginapi.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != want {
		t.Fatalf("expected error code %q, got %v", want, err)
	}
}

func TestPackageImportsAndPureDocGo(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	docFound := false

	for _, ent := range entries {
		if ent.IsDir() || filepath.Ext(ent.Name()) != ".go" {
			continue
		}
		isTest := strings.HasSuffix(ent.Name(), "_test.go")
		parsed, err := parser.ParseFile(fset, ent.Name(), nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", ent.Name(), err)
		}
		if ent.Name() == "doc.go" {
			docFound = true
			if len(parsed.Decls) != 0 {
				t.Fatalf("doc.go must have zero declarations, got %d", len(parsed.Decls))
			}
			if parsed.Doc == nil || strings.TrimSpace(parsed.Doc.Text()) == "" {
				t.Fatal("doc.go must carry package GoDoc comment")
			}
		}
		for _, imp := range parsed.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(p, "plume/") {
				t.Fatalf("forbidden repo-internal import %q in %s", p, ent.Name())
			}
			if strings.Contains(p, ".") {
				allowed := p == "github.com/wJiaaa/plume/pkg/pluginapi" ||
					p == "github.com/wJiaaa/plume/pkg/pluginsdk" ||
					p == "github.com/wJiaaa/plume/pkg/uischema" ||
					(isTest && p == "github.com/wJiaaa/plume/pkg/pluginsdk/plugintest")
				if !allowed {
					t.Fatalf("forbidden third-party import %q in %s", p, ent.Name())
				}
			}
		}
	}
	if !docFound {
		t.Fatal("missing doc.go")
	}
}

func TestManifestValidationAndContractSpec(t *testing.T) {
	mDirect := Manifest(pluginapi.Identity{})
	srv, m := NewServer(pluginapi.Identity{})
	if srv.Identity().ID != PluginID || srv.Identity().Version != "1.0.0" || srv.Identity().API != pluginapi.V2_2Range {
		t.Fatalf("unexpected default server identity: %+v", srv.Identity())
	}
	if m.ID != mDirect.ID || m.Version != mDirect.Version || len(m.UISlots) != len(mDirect.UISlots) {
		t.Fatalf("Manifest() and NewServer() manifest diverged")
	}
	if PluginID != "plume.preview" || PanelKind != "web-preview" || ToolName != "preview" ||
		CardSlotID != "preview-card" || PanelSlotID != "preview-panel" || StartPaneSlotID != "preview-artifacts" {
		t.Fatalf("unexpected exported contract constants")
	}
	if m.ManifestVersion != pluginapi.ManifestVersion || m.Runtime != pluginapi.RuntimeNativeBin {
		t.Fatalf("unexpected manifest header: %+v", m)
	}

	// 核验能力集：仅 CapWebPreview、CapUIPublish、CapUIHostAction，严禁 CapNetFetch / CapProcessExec。
	wantCaps := map[pluginapi.Capability]bool{
		pluginapi.CapWebPreview:   false,
		pluginapi.CapUIPublish:    false,
		pluginapi.CapUIHostAction: false,
	}
	if len(m.Capabilities) != len(wantCaps) {
		t.Fatalf("expected exactly %d capabilities, got %d: %+v", len(wantCaps), len(m.Capabilities), m.Capabilities)
	}
	for _, cg := range m.Capabilities {
		if cg.Name == pluginapi.CapNetFetch || cg.Name == pluginapi.CapProcessExec {
			t.Fatalf("manifest must never request %q", cg.Name)
		}
		if _, ok := wantCaps[cg.Name]; !ok {
			t.Fatalf("unexpected capability %q", cg.Name)
		}
		wantCaps[cg.Name] = true
	}
	for c, seen := range wantCaps {
		if !seen {
			t.Fatalf("manifest missing required capability %q", c)
		}
	}

	if len(m.Tools) != 1 || m.Tools[0].Name != ToolName || m.Tools[0].ReadOnly {
		t.Fatalf("unexpected tools: %+v", m.Tools)
	}
	if err := pluginapi.ValidateJSONSchema(m.Tools[0].InputSchema); err != nil {
		t.Fatalf("invalid preview tool input schema: %v", err)
	}
	if len(m.Events) != 2 || m.Events[0] != pluginapi.EventSessionDeleted || m.Events[1] != pluginapi.EventSessionOpened {
		t.Fatalf("unexpected events: %+v", m.Events)
	}
	if len(m.Interceptors) != 1 ||
		m.Interceptors[0].Hook != pluginapi.InterceptModelContext ||
		m.Interceptors[0].Phase != pluginapi.PhaseBefore {
		t.Fatalf("unexpected interceptors: %+v", m.Interceptors)
	}

	slotByID := make(map[string]pluginapi.UISlotDecl, len(m.UISlots))
	for _, sl := range m.UISlots {
		slotByID[sl.ID] = sl
	}
	cardSlot, ok := slotByID[CardSlotID]
	if !ok || cardSlot.Kind != pluginapi.UISlotToolCard ||
		cardSlot.Presentation != "" ||
		cardSlot.Entry != "" ||
		len(cardSlot.Tools) != 1 || cardSlot.Tools[0] != ToolName || cardSlot.Icon != "grid" {
		t.Fatalf("unexpected tool card slot: %+v", cardSlot)
	}
	panelSlot, ok := slotByID[PanelSlotID]
	if !ok || panelSlot.Kind != pluginapi.UISlotPanel ||
		panelSlot.Presentation != "" ||
		panelSlot.Entry != "" ||
		panelSlot.Icon != "grid" || panelSlot.Order != 35 {
		t.Fatalf("unexpected panel slot: %+v", panelSlot)
	}
	startSlot, ok := slotByID[StartPaneSlotID]
	if !ok || startSlot.Kind != pluginapi.UISlotStartPaneItem || startSlot.Icon != "grid" {
		t.Fatalf("unexpected start pane slot: %+v", startSlot)
	}

	extID := pluginapi.Identity{ID: "com.example.web-preview", Version: "1.2.0", API: pluginapi.V2_2Range}
	extManifest, runStream := ContractSpec(extID)
	if runStream == nil {
		t.Fatal("ContractSpec returned nil runner")
	}
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("b", 64),
			Size:   2048,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("external manifest validation failed: %v", err)
	}

	for i := 0; i < 2; i++ {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- runStream(ctx, inR, outW)
			_ = outW.Close()
		}()
		_ = inW.Close()
		_ = outR.Close()
		select {
		case err := <-done:
			cancel()
			if err != nil {
				t.Fatalf("ContractSpec run #%d returned error: %v", i+1, err)
			}
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("ContractSpec run #%d timed out", i+1)
		}
	}
}

func TestSessionLifecycleRestoreLocaleSwitchAndDeleteCleanup(t *testing.T) {
	fake := newFakePreviewHost()
	fake.seedArtifact(pluginapi.PreviewArtifactView{
		SnapshotID:    "hist-chart",
		SessionID:     "sess-hist",
		Title:         "Historical Chart",
		SourceKind:    "html",
		Height:        360,
		Published:     true,
		UpdatedAtUnix: 1700000100,
	})
	fake.seedArtifact(pluginapi.PreviewArtifactView{
		SnapshotID:    "2026-card",
		SessionID:     "sess-hist",
		Title:         "Digit Prefixed Card",
		SourceKind:    "html",
		Height:        360,
		Published:     true,
		UpdatedAtUnix: 1700000150,
	})

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithSessionID("sess-hist"),
		plugintest.WithCapabilities(allPreviewCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapWebPreview, fake.handleCapability),
	)

	// 1. session.opened 自动恢复历史已发布快照到开始页 StartPaneItem。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
		EventID:   "ev-open-1",
		SessionID: "sess-hist",
	}); err != nil {
		t.Fatalf("EmitHook session.opened failed: %v", err)
	}
	_, openDoc := waitForPublishedDoc(t, h, "start-pane restored on session.opened", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotStartPaneItem && !d.Disabled && d.StartPaneItem != nil && d.StartPaneItem.ID == "hist-chart"
	})
	if openDoc.StartPaneItem.Badge != "交互预览" ||
		openDoc.StartPaneItem.TargetPath != "" ||
		openDoc.StartPaneItem.TargetSlotID != "" ||
		openDoc.StartPaneItem.ActionID != actionOpenSnapshot {
		t.Fatalf("unexpected restored StartPaneItem: %+v", openDoc.StartPaneItem)
	}
	_, digitDoc := waitForPublishedDoc(t, h, "digit-prefixed start-pane restored", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotStartPaneItem && !d.Disabled && d.StartPaneItem != nil && d.StartPaneItem.ID == "prv-2026-card"
	})
	if digitDoc.StartPaneItem.TargetPath != "" || digitDoc.StartPaneItem.TargetSlotID != "" || digitDoc.StartPaneItem.ActionID != actionOpenSnapshot {
		t.Fatalf("unexpected digit-prefixed StartPaneItem: %+v", digitDoc.StartPaneItem)
	}

	// 2. 切换语言至英文后开始页条目自动以英文刷新。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync locale failed: %v", err)
	}
	waitForPublishedDoc(t, h, "start-pane english badge refresh", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotStartPaneItem && !d.Disabled &&
			d.StartPaneItem != nil && d.StartPaneItem.ID == "hist-chart" && d.StartPaneItem.Badge == "Preview"
	})

	// 3. ui.action 点击开始页条目：无 gestureToken 拒绝，带合法 gestureToken 精确还原原始 snapshotId 并触发 HostActionOpenPanel。
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: digitDoc.ID,
		SlotID:    string(uischema.SlotStartPaneItem),
		ActionID:  actionOpenSnapshot,
		SessionID: "sess-hist",
	}); err == nil {
		t.Fatal("expected ui.action without gestureToken rejected")
	}
	actPayload, _ := json.Marshal(uischema.ActionEvent{
		Slot:         uischema.SlotStartPaneItem,
		DocumentID:   digitDoc.ID,
		ActionID:     actionOpenSnapshot,
		GestureToken: "gest-act-1",
	})
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: digitDoc.ID,
		SlotID:    string(uischema.SlotStartPaneItem),
		ActionID:  actionOpenSnapshot,
		SessionID: "sess-hist",
		Payload:   actPayload,
	}); err != nil {
		t.Fatalf("ui.action with valid gestureToken failed: %v", err)
	}
	waitForHostAction(t, h, "HostActionSetTitle(Digit Prefixed Card)", func(act uischema.HostAction) bool {
		return act.Kind == uischema.HostActionSetTitle && act.Target == PanelSlotID && act.Payload["title"] == "Digit Prefixed Card"
	})
	actions := h.HostActions()
	var hasOpen bool
	for _, act := range actions {
		if act.Kind == uischema.HostActionOpenPanel && act.Target == PanelSlotID && act.Payload["snapshotId"] == "2026-card" {
			hasOpen = true
		}
	}
	if !hasOpen {
		t.Fatalf("expected HostActionOpenPanel(%s) for 2026-card, got %+v", PanelSlotID, actions)
	}

	// 4. session.deleted 级联调 DeleteSession、清空 StartPaneItem 与内存缓存。
	if err := h.EmitHook(pluginapi.HookEvent{
		Name:      pluginapi.EventSessionDeleted,
		EventID:   "ev-del-1",
		SessionID: "sess-hist",
	}); err != nil {
		t.Fatalf("EmitHook session.deleted failed: %v", err)
	}
	select {
	case deletedSID := <-fake.deleteCh:
		if deletedSID != "sess-hist" {
			t.Fatalf("expected DeleteSession(sess-hist), got %q", deletedSID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WebPreview().DeleteSession")
	}

	waitForPublishedDoc(t, h, "start-pane cleared on session.deleted", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotStartPaneItem && d.Disabled &&
			d.StartPaneItem != nil && d.StartPaneItem.ID == "hist-chart" && d.StartPaneItem.SessionID == "sess-hist"
	})

	fake.mu.Lock()
	remaining := maps.Clone(fake.artifacts)
	fake.mu.Unlock()
	if len(remaining) != 0 {
		t.Fatalf("expected zero remaining artifacts after session.deleted, got %+v", remaining)
	}
}
