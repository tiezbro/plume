// portability_web_test.go 验证 web/preview 与 web/browser 在仓库外独立 Go 1.22.0 模块零源码改写编译后，
// 跑通进程内内置 v1.0.0、官方 Ed25519 签名 v1.1.0 真实禁网禁派生 OS 沙箱（AllowNetwork=false, AllowSubprocs=false）接替、
// 坏签与第三方未授权密钥 v2.0.0 拒载、按 (PluginID, InstanceGen) 精确租约回收及卸载市场包无损回落内置 v1.0.0 的完整双路径闭环。
package pluginruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	stdimage "image"
	"image/color"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	portableWebOfficialKeyID   = "plume-official-web-k1"
	portableWebThirdPartyKeyID = "third-party-web-k1"
	portableSpoofWebID         = "plume.spoof-web"

	// portabilityDummyChromeCookie 仅用于验证 SecBrowser 设置页与同步状态绝不泄漏明文 Cookie，绝非真实凭据。
	portabilityDummyChromeCookie = "plume_portability_dummy_cookie_secret_987654"

	webCrossSourceURL     = "https://portal.example.com/cross-entry"
	webCrossTargetURL     = "https://partner.example.com/dashboard"
	webCrossTargetOrigin  = "https://partner.example.com"
	webGatedURL           = "https://gated.example.com/app"
	webGatedOrigin        = "https://gated.example.com"
	webDocsURL            = "https://docs.example.com/spec"
	webExternalURL        = "https://docs.example.com/external-guide"
	webNavGotoURL         = "https://nav.example.com/page1"
	webOmniboxDomainInput = "omnibox.example.com/docs"
	webOmniboxResolvedURL = "https://omnibox.example.com/docs"
	webBookmarkURL        = "https://docs.example.com/plume"
	webSandboxBookmarkURL = "https://sandbox.example.com/guide"
	webPreviewDirtyMarker = "dirty-slider-99"
	webPreviewCardSurfID  = "preview-card-surf"
	webBrowserPanelSurfID = webbrowser.PanelSlotID
	webDefaultViewportW   = 1280
	webDefaultViewportH   = 800
)

var htmlTitleRe = regexp.MustCompile(`(?is)<title>\s*([^<]+?)\s*</title>`)

type webLaunchRecord struct {
	PluginID      string
	Generation    string
	AllowNetwork  bool
	AllowSubprocs bool
	PID           int
}

type webObservingSandboxLauncher struct {
	base     *e2eTrackedLauncher
	mu       sync.Mutex
	launches []webLaunchRecord
}

func newWebObservingSandboxLauncher(t *testing.T) *webObservingSandboxLauncher {
	t.Helper()
	return &webObservingSandboxLauncher{
		base: newRealSandboxLauncher(t),
	}
}

func (l *webObservingSandboxLauncher) Available() bool {
	return l.base.Available()
}

func (l *webObservingSandboxLauncher) Launch(
	ctx context.Context,
	img pluginhost.VerifiedImage,
	policy pluginhost.LaunchPolicy,
) (pluginhost.Child, error) {
	ch, err := l.base.Launch(ctx, img, policy)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.launches = append(l.launches, webLaunchRecord{
		PluginID:      img.PluginID,
		Generation:    img.Generation,
		AllowNetwork:  policy.AllowNetwork,
		AllowSubprocs: policy.AllowSubprocs,
		PID:           ch.PID(),
	})
	l.mu.Unlock()
	return ch, nil
}

func (l *webObservingSandboxLauncher) launchesFor(pluginID string) []webLaunchRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []webLaunchRecord
	for _, rec := range l.launches {
		if rec.PluginID == pluginID {
			out = append(out, rec)
		}
	}
	return out
}

func (l *webObservingSandboxLauncher) allLaunches() []webLaunchRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]webLaunchRecord(nil), l.launches...)
}

func (l *webObservingSandboxLauncher) assertZeroResidual(t *testing.T) {
	t.Helper()
	l.base.assertZeroResidual(t)
}

type webPageBinding struct {
	Lease      capext.WebLease
	SessionID  string
	ResourceID string
	SurfaceID  string
	MountSeq   uint64
}

type portabilityPreviewRecord struct {
	artifact pluginapi.PreviewArtifactView
	rawHTML  string
	dirty    bool
}

type portabilityPreviewHandle struct {
	binding webPageBinding
}

type portabilityBrowserHandle struct {
	binding webPageBinding
}

type portabilityLocalToken struct {
	lease capext.WebLease
	path  string
}

type portabilityBrowserTab struct {
	view      pluginapi.BrowserTabView
	bodyText  string
	elements  []pluginapi.BrowserElementView
	evalCount int
}

type portabilityWebHost struct {
	fixtureRoot string
	media       *portabilityTempMediaOps

	mu sync.Mutex

	revoked      map[capext.WebLease]bool
	revokeLog    []capext.WebLease
	revokeCounts map[capext.WebLease]int

	reclaimedPreview map[capext.WebLease]int
	reclaimedBrowser map[capext.WebLease]int
	reclaimedTokens  map[capext.WebLease]int

	previewSeq       int
	previewRecords   map[string]*portabilityPreviewRecord
	previewHandles   map[string]*portabilityPreviewHandle
	previewMaxSeq    map[string]uint64
	previewSentTexts map[string][]string

	tabSeq          int
	localTokSeq     int
	browserTabs     map[string][]*portabilityBrowserTab
	browserHandles  map[string]*portabilityBrowserHandle
	localTokens     map[string]portabilityLocalToken
	approvedOrigins map[string]map[string]bool
	crossRedirects  map[string]string
	gatedOrigins    map[string]bool
	openCallCount   map[string]int

	settings         pluginapi.BrowserSettingsView
	dummyCookieValue string
	clock            int64
}

var _ capext.WebHost = (*portabilityWebHost)(nil)

func newPortabilityWebHost(fixtureRoot string, media *portabilityTempMediaOps) *portabilityWebHost {
	return &portabilityWebHost{
		fixtureRoot:      fixtureRoot,
		media:            media,
		revoked:          make(map[capext.WebLease]bool),
		revokeCounts:     make(map[capext.WebLease]int),
		reclaimedPreview: make(map[capext.WebLease]int),
		reclaimedBrowser: make(map[capext.WebLease]int),
		reclaimedTokens:  make(map[capext.WebLease]int),
		previewRecords:   make(map[string]*portabilityPreviewRecord),
		previewHandles:   make(map[string]*portabilityPreviewHandle),
		previewMaxSeq:    make(map[string]uint64),
		previewSentTexts: make(map[string][]string),
		browserTabs:      make(map[string][]*portabilityBrowserTab),
		browserHandles:   make(map[string]*portabilityBrowserHandle),
		localTokens:      make(map[string]portabilityLocalToken),
		approvedOrigins:  make(map[string]map[string]bool),
		crossRedirects: map[string]string{
			webCrossSourceURL: webCrossTargetURL,
		},
		gatedOrigins: map[string]bool{
			webCrossTargetOrigin: true,
			webGatedOrigin:       true,
		},
		openCallCount: make(map[string]int),
		settings: pluginapi.BrowserSettingsView{
			DefaultOpenLinks: true,
			DefaultZoom:      1.0,
			SearchEngine:     "bing",
			Bookmarks:        []pluginapi.BrowserBookmarkView{},
			ChromeProfiles: []pluginapi.BrowserChromeProfileView{
				{Dir: "Default", DisplayName: "Work Profile", Active: true, HasCookies: true},
				{Dir: "Profile-1", DisplayName: "Personal Profile", HasCookies: true},
			},
			ChromeSyncStatus: &pluginapi.BrowserChromeSyncStatusView{
				Supported:     true,
				Enabled:       false,
				SyncedCount:   0,
				ActiveProfile: "Default",
			},
		},
		dummyCookieValue: portabilityDummyChromeCookie,
		clock:            1_765_700_000,
	}
}

func (h *portabilityWebHost) checkLeaseLocked(lease capext.WebLease) (capext.WebLease, error) {
	norm := lease.Normalized()
	if !norm.Valid() {
		return capext.WebLease{}, capext.ErrWebInvalidLease
	}
	if h.revoked[norm] {
		return capext.WebLease{}, capext.ErrLeaseRevoked
	}
	return norm, nil
}

func (h *portabilityWebHost) RevokeLease(lease capext.WebLease) {
	norm := lease.Normalized()
	if !norm.Valid() {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	h.revoked[norm] = true
	h.revokeLog = append(h.revokeLog, norm)
	h.revokeCounts[norm]++

	for key, handle := range h.previewHandles {
		if handle.binding.Lease == norm {
			delete(h.previewHandles, key)
			h.reclaimedPreview[norm]++
		}
	}
	for key, handle := range h.browserHandles {
		if handle.binding.Lease == norm {
			delete(h.browserHandles, key)
			h.reclaimedBrowser[norm]++
		}
	}
	for tok, entry := range h.localTokens {
		if entry.lease == norm {
			delete(h.localTokens, tok)
			h.reclaimedTokens[norm]++
		}
	}
}

func (h *portabilityWebHost) IsLeaseRevoked(lease capext.WebLease) bool {
	norm := lease.Normalized()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revoked[norm]
}

func (h *portabilityWebHost) revokeStats(lease capext.WebLease) (calls, previewReclaimed, browserReclaimed, tokensReclaimed int) {
	norm := lease.Normalized()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.revokeCounts[norm], h.reclaimedPreview[norm], h.reclaimedBrowser[norm], h.reclaimedTokens[norm]
}

func (h *portabilityWebHost) activeHandlesFor(lease capext.WebLease) (previewCount, browserCount int) {
	norm := lease.Normalized()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ph := range h.previewHandles {
		if ph.binding.Lease == norm {
			previewCount++
		}
	}
	for _, bh := range h.browserHandles {
		if bh.binding.Lease == norm {
			browserCount++
		}
	}
	return previewCount, browserCount
}

func (h *portabilityWebHost) browserBinding(tabID string) (webPageBinding, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if bh, ok := h.browserHandles[tabID]; ok {
		return bh.binding, true
	}
	return webPageBinding{}, false
}

func (h *portabilityWebHost) previewBinding(snapID, surfaceID string) (webPageBinding, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ph, ok := h.previewHandles[snapID+"|"+surfaceID]; ok {
		return ph.binding, true
	}
	return webPageBinding{}, false
}

func (h *portabilityWebHost) ApproveOrigin(sessionID, origin string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	h.mu.Lock()
	if h.approvedOrigins[sid] == nil {
		h.approvedOrigins[sid] = make(map[string]bool)
	}
	h.approvedOrigins[sid][strings.ToLower(strings.TrimSpace(origin))] = true
	h.mu.Unlock()
}

func (h *portabilityWebHost) openCallsFor(rawURL string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.openCallCount[strings.TrimSpace(rawURL)]
}

func (h *portabilityWebHost) RecordPreviewStateChange(snapshotID string, state json.RawMessage) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	rec, ok := h.previewRecords[snapshotID]
	if !ok {
		return capext.ErrWebNotFound
	}
	rec.artifact.State = append(json.RawMessage(nil), state...)
	rec.artifact.StateVersion++
	rec.artifact.DirtyForModel = true
	rec.dirty = true
	h.clock++
	rec.artifact.UpdatedAtUnix = h.clock
	return nil
}

func (h *portabilityWebHost) readIsolatedLocalHTML(rawPath string) (canonicalPath, title, bodyText, rawHTML string, err error) {
	cleaned := strings.TrimSpace(rawPath)
	if strings.HasPrefix(strings.ToLower(cleaned), "file://") {
		u, parseErr := url.Parse(cleaned)
		if parseErr != nil {
			return "", "", "", "", capext.ErrWebInvalidArgument
		}
		cleaned = u.Path
	}
	low := strings.ToLower(cleaned)
	if !strings.HasSuffix(low, ".html") && !strings.HasSuffix(low, ".htm") {
		return "", "", "", "", capext.ErrWebPermissionDenied
	}
	resolved, evalErr := filepath.EvalSymlinks(cleaned)
	if evalErr != nil {
		if errors.Is(evalErr, os.ErrNotExist) {
			return "", "", "", "", capext.ErrWebNotFound
		}
		return "", "", "", "", capext.ErrWebPermissionDenied
	}
	rootResolved := e2eEvalDir(h.fixtureRoot)
	rel, relErr := filepath.Rel(rootResolved, resolved)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", "", "", capext.ErrWebPermissionDenied
	}
	data, readErr := os.ReadFile(resolved)
	if readErr != nil {
		return "", "", "", "", readErr
	}
	rawHTML = string(data)
	title = extractHTMLTitle(rawHTML, filepath.Base(resolved))
	bodyText = stripHTMLTags(rawHTML)
	return resolved, title, bodyText, rawHTML, nil
}

func (h *portabilityWebHost) PreviewCreate(
	ctx context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewCreateRequest,
) (pluginapi.WebPreviewCreateResponse, error) {
	h.mu.Lock()
	normLease, err := h.checkLeaseLocked(lease)
	if err != nil {
		h.mu.Unlock()
		return pluginapi.WebPreviewCreateResponse{}, err
	}

	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = "default"
	}

	// 仅传 SnapshotID 且 Check=false 时按既有预检通过快照执行发布。
	hasNewSource := req.HTML != "" || len(req.Files) > 0 || req.Path != ""
	if !hasNewSource {
		rec, ok := h.previewRecords[req.SnapshotID]
		if !ok {
			h.mu.Unlock()
			return pluginapi.WebPreviewCreateResponse{}, capext.ErrWebNotFound
		}
		if req.Check {
			art := clonePreviewArtifact(rec.artifact)
			h.mu.Unlock()
			return pluginapi.WebPreviewCreateResponse{
				Artifact:      art,
				OK:            art.CheckedOK,
				Exceptions:    []string{},
				ConsoleErrors: []string{},
				ScreenshotRef: art.PosterMediaRef,
				Width:         640,
			}, nil
		}
		if !rec.artifact.CheckedOK {
			art := clonePreviewArtifact(rec.artifact)
			h.mu.Unlock()
			return pluginapi.WebPreviewCreateResponse{
				Artifact:      art,
				OK:            false,
				Exceptions:    []string{},
				ConsoleErrors: []string{},
			}, nil
		}
		h.clock++
		rec.artifact.Published = true
		rec.artifact.UpdatedAtUnix = h.clock
		h.previewHandles[rec.artifact.SnapshotID+"|"+webpreview.CardSlotID] = &portabilityPreviewHandle{
			binding: webPageBinding{
				Lease:      normLease,
				SessionID:  rec.artifact.SessionID,
				ResourceID: rec.artifact.SnapshotID,
				SurfaceID:  webpreview.CardSlotID,
				MountSeq:   1,
			},
		}
		art := clonePreviewArtifact(rec.artifact)
		h.mu.Unlock()
		return pluginapi.WebPreviewCreateResponse{
			Artifact:      art,
			OK:            true,
			Exceptions:    []string{},
			ConsoleErrors: []string{},
			ScreenshotRef: art.PosterMediaRef,
			Width:         640,
		}, nil
	}

	var (
		sourceKind string
		rawHTML    string
		title      = strings.TrimSpace(req.Title)
	)
	switch {
	case req.Path != "":
		h.mu.Unlock()
		_, fileTitle, _, fileHTML, rErr := h.readIsolatedLocalHTML(req.Path)
		if rErr != nil {
			return pluginapi.WebPreviewCreateResponse{}, rErr
		}
		h.mu.Lock()
		if _, err := h.checkLeaseLocked(lease); err != nil {
			h.mu.Unlock()
			return pluginapi.WebPreviewCreateResponse{}, err
		}
		sourceKind = "path"
		rawHTML = fileHTML
		if title == "" {
			title = fileTitle
		}
	case len(req.Files) > 0:
		sourceKind = "files"
		rawHTML = req.Files["index.html"]
		if rawHTML == "" {
			for _, v := range req.Files {
				rawHTML = v
				break
			}
		}
		if title == "" {
			title = extractHTMLTitle(rawHTML, "Virtual Preview")
		}
	default:
		sourceKind = "html"
		rawHTML = req.HTML
		if title == "" {
			title = extractHTMLTitle(rawHTML, "HTML Preview")
		}
	}

	snapID := strings.TrimSpace(req.SnapshotID)
	if snapID == "" {
		h.previewSeq++
		snapID = fmt.Sprintf("prv-%03d", h.previewSeq)
	}
	height := req.Height
	if height <= 0 {
		height = 360
	}
	h.clock++
	updatedAt := h.clock

	hasErr := strings.Contains(rawHTML, "<!-- trigger-error -->")
	var exceptions, consoleErrs []string
	if hasErr {
		exceptions = []string{"ReferenceError: brokenPreviewFixture is not defined"}
		consoleErrs = []string{"console.error: fixture failed pre-check"}
	} else {
		exceptions = []string{}
		consoleErrs = []string{}
	}

	var tweakSchema *pluginapi.PreviewTweakSchema
	if strings.Contains(rawHTML, "plume.tweak") {
		tweakSchema = &pluginapi.PreviewTweakSchema{
			Groups: []pluginapi.PreviewTweakGroup{
				{
					ID:    "layout",
					Title: "Layout",
					Controls: []pluginapi.PreviewTweakControl{
						{Key: "density", Label: "Density", Type: "slider", Value: 1.0, Min: 0.5, Max: 3.0, Step: 0.25},
						{
							Key:   "theme",
							Label: "Theme",
							Type:  "select",
							Value: "sunset",
							Options: []pluginapi.PreviewTweakOption{
								{Label: "Sunset", Value: "sunset"},
								{Label: "Ocean", Value: "ocean"},
							},
						},
					},
				},
			},
		}
	}
	h.mu.Unlock()

	pngBytes, err := encodeSolidPNG(320, 200, color.NRGBA{R: 52, G: 132, B: 224, A: 255})
	if err != nil {
		return pluginapi.WebPreviewCreateResponse{}, err
	}
	shotRef, err := h.media.Save(ctx, sid, "image/png", pngBytes)
	if err != nil {
		return pluginapi.WebPreviewCreateResponse{}, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.WebPreviewCreateResponse{}, err
	}
	checkedOK := !hasErr
	published := !req.Check && checkedOK
	art := pluginapi.PreviewArtifactView{
		SnapshotID:      snapID,
		SessionID:       sid,
		Title:           title,
		SourceKind:      sourceKind,
		Height:          height,
		Checked:         req.Check || checkedOK,
		CheckedOK:       checkedOK,
		Published:       published,
		LastCheckErrors: append(append([]string(nil), exceptions...), consoleErrs...),
		State:           append(json.RawMessage(nil), req.State...),
		Tweak:           cloneTweakSchema(tweakSchema),
		StateVersion:    1,
		PosterMediaRef:  shotRef,
		UpdatedAtUnix:   updatedAt,
	}
	h.previewRecords[snapID] = &portabilityPreviewRecord{
		artifact: art,
		rawHTML:  rawHTML,
	}
	surfID := "offscreen-check"
	if published {
		surfID = webpreview.CardSlotID
	}
	h.previewHandles[snapID+"|"+surfID] = &portabilityPreviewHandle{
		binding: webPageBinding{
			Lease:      normLease,
			SessionID:  sid,
			ResourceID: snapID,
			SurfaceID:  surfID,
			MountSeq:   1,
		},
	}
	if sourceKind == "path" {
		h.localTokSeq++
		tok := fmt.Sprintf("local-prv-%d", h.localTokSeq)
		h.localTokens[tok] = portabilityLocalToken{lease: normLease, path: req.Path}
	}
	return pluginapi.WebPreviewCreateResponse{
		Artifact:      clonePreviewArtifact(art),
		OK:            checkedOK,
		Exceptions:    exceptions,
		ConsoleErrors: consoleErrs,
		ScreenshotRef: shotRef,
		Width:         640,
	}, nil
}

func (h *portabilityWebHost) PreviewGet(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewGetRequest,
) (pluginapi.PreviewArtifactView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.PreviewArtifactView{}, err
	}
	rec, ok := h.previewRecords[req.SnapshotID]
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	return clonePreviewArtifact(rec.artifact), nil
}

func (h *portabilityWebHost) PreviewList(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewListRequest,
) (pluginapi.WebPreviewListResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.WebPreviewListResponse{}, err
	}
	var all []pluginapi.PreviewArtifactView
	for _, rec := range h.previewRecords {
		if req.SessionID != "" && rec.artifact.SessionID != req.SessionID {
			continue
		}
		all = append(all, clonePreviewArtifact(rec.artifact))
	}
	slices.SortFunc(all, func(a, b pluginapi.PreviewArtifactView) int {
		return strings.Compare(a.SnapshotID, b.SnapshotID)
	})
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	off := req.Offset
	if off < 0 {
		off = 0
	}
	if off > len(all) {
		off = len(all)
	}
	end := min(off+limit, len(all))
	return pluginapi.WebPreviewListResponse{
		Items:   all[off:end],
		Total:   len(all),
		Offset:  off,
		Limit:   limit,
		HasMore: end < len(all),
	}, nil
}

func (h *portabilityWebHost) PreviewSetTweaks(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewSetTweaksRequest,
) (pluginapi.PreviewArtifactView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.PreviewArtifactView{}, err
	}
	rec, ok := h.previewRecords[req.SnapshotID]
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	if req.Schema != nil {
		rec.artifact.Tweak = cloneTweakSchema(req.Schema)
	}
	if req.Reset && rec.artifact.Tweak != nil {
		for gi := range rec.artifact.Tweak.Groups {
			for ci := range rec.artifact.Tweak.Groups[gi].Controls {
				c := &rec.artifact.Tweak.Groups[gi].Controls[ci]
				if c.Key == "density" {
					c.Value = 1.0
				} else if c.Key == "theme" {
					c.Value = "sunset"
				}
			}
		}
	} else if len(req.Values) > 0 && rec.artifact.Tweak != nil {
		for gi := range rec.artifact.Tweak.Groups {
			for ci := range rec.artifact.Tweak.Groups[gi].Controls {
				c := &rec.artifact.Tweak.Groups[gi].Controls[ci]
				if v, exists := req.Values[c.Key]; exists {
					c.Value = v
				}
			}
		}
	}
	if len(req.State) > 0 {
		rec.artifact.State = append(json.RawMessage(nil), req.State...)
		rec.artifact.StateVersion++
	}
	if req.MarkDirty {
		rec.dirty = true
		rec.artifact.DirtyForModel = true
	}
	if sendText := strings.TrimSpace(req.SendText); sendText != "" {
		h.previewSentTexts[req.SnapshotID] = append(h.previewSentTexts[req.SnapshotID], sendText)
	}
	h.clock++
	rec.artifact.UpdatedAtUnix = h.clock
	return clonePreviewArtifact(rec.artifact), nil
}

func (h *portabilityWebHost) LastPreviewSentText(snapID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	msgs := h.previewSentTexts[snapID]
	if len(msgs) == 0 {
		return ""
	}
	return msgs[len(msgs)-1]
}

func (h *portabilityWebHost) PreviewCapture(
	ctx context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewCaptureRequest,
) (pluginapi.WebPreviewCaptureResponse, error) {
	h.mu.Lock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		h.mu.Unlock()
		return pluginapi.WebPreviewCaptureResponse{}, err
	}
	rec, ok := h.previewRecords[req.SnapshotID]
	if !ok {
		h.mu.Unlock()
		return pluginapi.WebPreviewCaptureResponse{}, capext.ErrWebNotFound
	}
	sid := rec.artifact.SessionID
	h.mu.Unlock()

	w, ht := 640, 960
	if !req.FullPage {
		ht = 360
	}
	pngBytes, err := encodeSolidPNG(w, ht, color.NRGBA{R: 32, G: 180, B: 140, A: 255})
	if err != nil {
		return pluginapi.WebPreviewCaptureResponse{}, err
	}
	ref, err := h.media.Save(ctx, sid, "image/png", pngBytes)
	if err != nil {
		return pluginapi.WebPreviewCaptureResponse{}, err
	}
	return pluginapi.WebPreviewCaptureResponse{
		SnapshotID: req.SnapshotID,
		MediaRef:   ref,
		MIME:       "image/png",
		Width:      w,
		Height:     ht,
		Bytes:      int64(len(pngBytes)),
	}, nil
}

func (h *portabilityWebHost) PreviewDrainDirty(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewDrainDirtyRequest,
) (pluginapi.WebPreviewDrainDirtyResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.WebPreviewDrainDirtyResponse{}, err
	}
	changes := make([]pluginapi.PreviewStateChangeView, 0)
	for _, rec := range h.previewRecords {
		if rec.artifact.SessionID != req.SessionID || !rec.dirty {
			continue
		}
		changes = append(changes, pluginapi.PreviewStateChangeView{
			SnapshotID: rec.artifact.SnapshotID,
			Title:      rec.artifact.Title,
			State:      append(json.RawMessage(nil), rec.artifact.State...),
			Version:    rec.artifact.StateVersion,
		})
		rec.dirty = false
		rec.artifact.DirtyForModel = false
	}
	slices.SortFunc(changes, func(a, b pluginapi.PreviewStateChangeView) int {
		return strings.Compare(a.SnapshotID, b.SnapshotID)
	})
	return pluginapi.WebPreviewDrainDirtyResponse{
		SessionID: req.SessionID,
		Changes:   changes,
	}, nil
}

func (h *portabilityWebHost) PreviewControl(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewControlRequest,
) (pluginapi.PreviewArtifactView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	normLease, err := h.checkLeaseLocked(lease)
	if err != nil {
		return pluginapi.PreviewArtifactView{}, err
	}
	rec, ok := h.previewRecords[req.SnapshotID]
	if !ok {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebNotFound
	}
	surfID := strings.TrimSpace(req.SurfaceID)
	if surfID == "" {
		surfID = webpreview.CardSlotID
	}
	bindKey := req.SnapshotID + "|" + surfID
	if prevSeq := h.previewMaxSeq[bindKey]; req.MountSeq > 0 && prevSeq > 0 && req.MountSeq < prevSeq {
		return pluginapi.PreviewArtifactView{}, capext.ErrWebInvalidArgument
	}
	seq := req.MountSeq
	if seq == 0 {
		if prevSeq := h.previewMaxSeq[bindKey]; prevSeq > 0 {
			seq = prevSeq
		} else {
			seq = 1
		}
	}
	if seq > h.previewMaxSeq[bindKey] {
		h.previewMaxSeq[bindKey] = seq
	}

	switch req.Op {
	case "move_to_panel":
		rec.artifact.InPanel = true
		h.previewHandles[bindKey] = &portabilityPreviewHandle{
			binding: webPageBinding{
				Lease:      normLease,
				SessionID:  rec.artifact.SessionID,
				ResourceID: rec.artifact.SnapshotID,
				SurfaceID:  surfID,
				MountSeq:   seq,
			},
		}
	case "return_from_panel":
		rec.artifact.InPanel = false
		delete(h.previewHandles, bindKey)
	case "deactivate", "close":
		delete(h.previewHandles, bindKey)
	default:
		h.previewHandles[bindKey] = &portabilityPreviewHandle{
			binding: webPageBinding{
				Lease:      normLease,
				SessionID:  rec.artifact.SessionID,
				ResourceID: rec.artifact.SnapshotID,
				SurfaceID:  surfID,
				MountSeq:   seq,
			},
		}
	}
	h.clock++
	rec.artifact.UpdatedAtUnix = h.clock
	return clonePreviewArtifact(rec.artifact), nil
}

func (h *portabilityWebHost) PreviewDeleteSession(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebPreviewDeleteSessionRequest,
) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return err
	}
	for id, rec := range h.previewRecords {
		if rec.artifact.SessionID == req.SessionID {
			delete(h.previewRecords, id)
		}
	}
	for key, handle := range h.previewHandles {
		if handle.binding.SessionID == req.SessionID {
			delete(h.previewHandles, key)
		}
	}
	return nil
}

func (h *portabilityWebHost) BrowserOpen(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebBrowserOpenRequest,
) (pluginapi.WebBrowserOpenResponse, error) {
	h.mu.Lock()
	normLease, err := h.checkLeaseLocked(lease)
	if err != nil {
		h.mu.Unlock()
		return pluginapi.WebBrowserOpenResponse{}, err
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = "default"
	}
	rawURL := strings.TrimSpace(req.URL)
	h.openCallCount[rawURL]++

	// 本地 .html 夹具需在锁外校验与读取磁盘内容。
	isLocal := !strings.HasPrefix(strings.ToLower(rawURL), "http://") &&
		!strings.HasPrefix(strings.ToLower(rawURL), "https://") &&
		rawURL != "about:blank"
	if isLocal {
		h.mu.Unlock()
		canonicalPath, title, bodyText, _, rErr := h.readIsolatedLocalHTML(rawURL)
		if rErr != nil {
			return pluginapi.WebBrowserOpenResponse{}, rErr
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, err := h.checkLeaseLocked(lease); err != nil {
			return pluginapi.WebBrowserOpenResponse{}, err
		}
		h.localTokSeq++
		tok := fmt.Sprintf("local-tab-%d", h.localTokSeq)
		h.localTokens[tok] = portabilityLocalToken{lease: normLease, path: canonicalPath}
		safeURL := "plume-local://" + tok + "/" + filepath.Base(canonicalPath)
		tab := h.upsertBrowserTabLocked(normLease, sid, safeURL, title, bodyText, req.NewTab, req.FromAgent)
		return h.snapshotBrowserTabLocked(tab), nil
	}

	defer h.mu.Unlock()
	effectiveURL := rawURL
	if redirected, ok := h.crossRedirects[rawURL]; ok {
		effectiveURL = redirected
	}
	origin := extractHTTPOrigin(effectiveURL)
	if origin != "" {
		if !req.FromAgent {
			if h.approvedOrigins[sid] == nil {
				h.approvedOrigins[sid] = make(map[string]bool)
			}
			h.approvedOrigins[sid][origin] = true
		} else if h.gatedOrigins[origin] && !h.approvedOrigins[sid][origin] {
			return pluginapi.WebBrowserOpenResponse{
				Tab:        pluginapi.BrowserTabView{URL: effectiveURL},
				Denied:     true,
				DenyReason: fmt.Sprintf("cross-origin navigation to %s requires explicit approval", origin),
				Elements:   []pluginapi.BrowserElementView{},
				Dialogs:    []pluginapi.BrowserDialogRecord{},
			}, nil
		}
	}

	title := "Page " + origin
	bodyText := "Loaded content for " + effectiveURL
	tab := h.upsertBrowserTabLocked(normLease, sid, effectiveURL, title, bodyText, req.NewTab, req.FromAgent)
	return h.snapshotBrowserTabLocked(tab), nil
}

func (h *portabilityWebHost) upsertBrowserTabLocked(
	lease capext.WebLease,
	sid, safeURL, title, bodyText string,
	newTab, fromAgent bool,
) *portabilityBrowserTab {
	tabs := h.browserTabs[sid]
	var target *portabilityBrowserTab
	if !newTab {
		for _, t := range tabs {
			if (fromAgent && t.view.ActiveForAgent) || (!fromAgent && t.view.ActiveForUser) {
				target = t
				break
			}
		}
		if target == nil && len(tabs) > 0 {
			target = tabs[len(tabs)-1]
		}
	}
	if target == nil {
		h.tabSeq++
		tabID := fmt.Sprintf("tab-%03d", h.tabSeq)
		target = &portabilityBrowserTab{
			view: pluginapi.BrowserTabView{
				ID:        tabID,
				SessionID: sid,
				Viewport: pluginapi.BrowserViewportSpec{
					Preset: "responsive",
					Width:  webDefaultViewportW,
					Height: webDefaultViewportH,
					Zoom:   h.settings.DefaultZoom,
				},
			},
		}
		tabs = append(tabs, target)
		h.browserTabs[sid] = tabs
	}
	for _, t := range tabs {
		if fromAgent {
			t.view.ActiveForAgent = t.view.ID == target.view.ID
			if !hasUserActiveTab(tabs) {
				t.view.ActiveForUser = t.view.ID == target.view.ID
			}
		} else {
			t.view.ActiveForUser = t.view.ID == target.view.ID
			if !hasAgentActiveTab(tabs) {
				t.view.ActiveForAgent = t.view.ID == target.view.ID
			}
		}
	}
	if target.view.URL != "" && target.view.URL != safeURL {
		target.view.CanGoBack = true
	}
	target.view.URL = safeURL
	target.view.Title = title
	target.view.Loaded = true
	target.bodyText = bodyText
	target.elements = []pluginapi.BrowserElementView{
		{Index: 0, Ref: "e1", Tag: "button", Role: "button", Text: "Run Fixture Action", Selector: "#fixture-btn"},
		{Index: 1, Ref: "e2", Tag: "input", Role: "textbox", Type: "text", Text: "", Selector: "#fixture-input"},
	}
	h.browserHandles[target.view.ID] = &portabilityBrowserHandle{
		binding: webPageBinding{
			Lease:      lease,
			SessionID:  sid,
			ResourceID: target.view.ID,
			SurfaceID:  webbrowser.PanelSlotID,
			MountSeq:   1,
		},
	}
	return target
}

func (h *portabilityWebHost) snapshotBrowserTabLocked(tab *portabilityBrowserTab) pluginapi.WebBrowserOpenResponse {
	return pluginapi.WebBrowserOpenResponse{
		Tab:        tab.view,
		Text:       tab.bodyText,
		TotalChars: len(tab.bodyText),
		Elements:   append([]pluginapi.BrowserElementView(nil), tab.elements...),
		Dialogs:    []pluginapi.BrowserDialogRecord{},
	}
}

func (h *portabilityWebHost) findTabLocked(tabID string) *portabilityBrowserTab {
	want := strings.TrimSpace(tabID)
	if want != "" {
		for _, list := range h.browserTabs {
			for _, t := range list {
				if t.view.ID == want {
					return t
				}
			}
		}
		return nil
	}
	for _, list := range h.browserTabs {
		for _, t := range list {
			if t.view.ActiveForAgent || t.view.ActiveForUser {
				return t
			}
		}
		if len(list) > 0 {
			return list[len(list)-1]
		}
	}
	return nil
}

func (h *portabilityWebHost) BrowserAct(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebBrowserActRequest,
) (pluginapi.WebBrowserActResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.WebBrowserActResponse{}, err
	}
	tab := h.findTabLocked(req.TabID)
	if tab == nil {
		return pluginapi.WebBrowserActResponse{}, capext.ErrWebNotFound
	}

	steps := req.Steps
	if len(steps) == 0 {
		steps = []pluginapi.WebBrowserActRequest{req}
	}
	lastAct := ""
	for _, st := range steps {
		lastAct = st.Action
		switch st.Action {
		case "click":
			tab.bodyText += " | clicked:" + firstNonEmptyStr(st.Ref, st.Selector, "target")
		case "type":
			tab.bodyText += " | typed:" + st.Text
		case "eval":
			tab.evalCount++
			tab.bodyText += " | eval:ok"
		case "reload":
			tab.view.Loaded = true
		case "back":
			tab.view.CanGoForward = true
		}
	}

	var page *pluginapi.WebBrowserOpenResponse
	if req.Read || lastAct == "read" {
		snap := h.snapshotBrowserTabLocked(tab)
		page = &snap
	}
	return pluginapi.WebBrowserActResponse{
		TabID:          tab.view.ID,
		URL:            tab.view.URL,
		Title:          tab.view.Title,
		Action:         lastAct,
		OK:             true,
		CompletedSteps: len(steps),
		TotalSteps:     len(steps),
		Dialogs:        []pluginapi.BrowserDialogRecord{},
		Page:           page,
	}, nil
}

func (h *portabilityWebHost) BrowserTabs(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebBrowserTabsRequest,
) (pluginapi.WebBrowserTabsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	normLease, err := h.checkLeaseLocked(lease)
	if err != nil {
		return pluginapi.WebBrowserTabsResponse{}, err
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = "default"
	}

	switch req.Op {
	case "new":
		h.upsertBrowserTabLocked(normLease, sid, "about:blank", "New Tab", "", true, req.FromAgent)
	case "switch":
		found := false
		for _, t := range h.browserTabs[sid] {
			if t.view.ID == req.TabID {
				found = true
				break
			}
		}
		if !found {
			return pluginapi.WebBrowserTabsResponse{}, capext.ErrWebNotFound
		}
		for _, t := range h.browserTabs[sid] {
			if req.FromAgent {
				t.view.ActiveForAgent = t.view.ID == req.TabID
			} else {
				t.view.ActiveForUser = t.view.ID == req.TabID
			}
		}
	case "close":
		list := h.browserTabs[sid]
		kept := make([]*portabilityBrowserTab, 0, len(list))
		closed := ""
		for _, t := range list {
			if t.view.ID == req.TabID {
				closed = t.view.ID
				delete(h.browserHandles, t.view.ID)
				continue
			}
			kept = append(kept, t)
		}
		if closed == "" {
			return pluginapi.WebBrowserTabsResponse{}, capext.ErrWebNotFound
		}
		h.browserTabs[sid] = kept
		if len(kept) > 0 && !hasUserActiveTab(kept) {
			kept[0].view.ActiveForUser = true
		}
		if len(kept) > 0 && !hasAgentActiveTab(kept) {
			kept[0].view.ActiveForAgent = true
		}
		return h.buildTabsRespLocked(sid, closed), nil
	case "clear_session":
		for _, t := range h.browserTabs[sid] {
			delete(h.browserHandles, t.view.ID)
		}
		delete(h.browserTabs, sid)
	}
	return h.buildTabsRespLocked(sid, ""), nil
}

func (h *portabilityWebHost) buildTabsRespLocked(sid, closedID string) pluginapi.WebBrowserTabsResponse {
	list := h.browserTabs[sid]
	views := make([]pluginapi.BrowserTabView, 0, len(list))
	var active *pluginapi.BrowserTabView
	for _, t := range list {
		views = append(views, t.view)
		if t.view.ActiveForUser || active == nil {
			cp := t.view
			active = &cp
		}
	}
	return pluginapi.WebBrowserTabsResponse{
		Tabs:      views,
		ActiveTab: active,
		ClosedID:  closedID,
		MaxTabs:   pluginapi.MaxWebBrowserTabs,
	}
}

func (h *portabilityWebHost) BrowserViewport(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebBrowserViewportRequest,
) (pluginapi.BrowserTabView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.BrowserTabView{}, err
	}
	tab := h.findTabLocked(req.TabID)
	if tab == nil {
		return pluginapi.BrowserTabView{}, capext.ErrWebNotFound
	}
	if req.Viewport.Preset != "" {
		tab.view.Viewport.Preset = req.Viewport.Preset
	}
	if req.Viewport.Width > 0 {
		tab.view.Viewport.Width = req.Viewport.Width
	}
	if req.Viewport.Height > 0 {
		tab.view.Viewport.Height = req.Viewport.Height
	}
	if req.Viewport.Zoom > 0 {
		tab.view.Viewport.Zoom = req.Viewport.Zoom
	}
	return tab.view, nil
}

func (h *portabilityWebHost) BrowserScreenshot(
	ctx context.Context,
	lease capext.WebLease,
	req pluginapi.WebBrowserScreenshotRequest,
) (pluginapi.WebBrowserScreenshotResponse, error) {
	h.mu.Lock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		h.mu.Unlock()
		return pluginapi.WebBrowserScreenshotResponse{}, err
	}
	tab := h.findTabLocked(req.TabID)
	if tab == nil {
		h.mu.Unlock()
		return pluginapi.WebBrowserScreenshotResponse{}, capext.ErrWebNotFound
	}
	tabView := tab.view
	sid := tabView.SessionID
	if sid == "" {
		sid = "default"
	}
	h.mu.Unlock()

	pngBytes, err := encodeSolidPNG(480, 300, color.NRGBA{R: 230, G: 118, B: 48, A: 255})
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, err
	}
	ref, err := h.media.Save(ctx, sid, "image/png", pngBytes)
	if err != nil {
		return pluginapi.WebBrowserScreenshotResponse{}, err
	}
	return pluginapi.WebBrowserScreenshotResponse{
		TabID:    tabView.ID,
		URL:      tabView.URL,
		Title:    tabView.Title,
		MediaRef: ref,
		MIME:     "image/png",
		Width:    480,
		Height:   300,
		Bytes:    int64(len(pngBytes)),
	}, nil
}

func (h *portabilityWebHost) BrowserSettings(
	_ context.Context,
	lease capext.WebLease,
	req pluginapi.WebBrowserSettingsRequest,
) (pluginapi.WebBrowserSettingsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := h.checkLeaseLocked(lease); err != nil {
		return pluginapi.WebBrowserSettingsResponse{}, err
	}

	switch req.Op {
	case "get", "list_profiles":
		// 返回脱敏后的配置快照与配置目录摘要，绝不包含任何 Cookie 明文。
	case "update":
		if req.Settings == nil {
			return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebInvalidArgument
		}
		h.settings.DefaultOpenLinks = req.Settings.DefaultOpenLinks
		if req.Settings.DefaultZoom > 0 {
			h.settings.DefaultZoom = req.Settings.DefaultZoom
		}
		if req.Settings.SearchEngine != "" {
			h.settings.SearchEngine = req.Settings.SearchEngine
		}
		h.settings.CustomSearchURL = req.Settings.CustomSearchURL
		h.settings.ChromeCookieSync = req.Settings.ChromeCookieSync
		h.settings.ChromeSyncConfirmed = req.Settings.ChromeSyncConfirmed
		h.settings.ChromeProfile = req.Settings.ChromeProfile
		if h.settings.ChromeSyncStatus != nil {
			h.settings.ChromeSyncStatus.Enabled = h.settings.ChromeCookieSync && h.settings.ChromeSyncConfirmed
			if h.settings.ChromeProfile != "" {
				h.settings.ChromeSyncStatus.ActiveProfile = h.settings.ChromeProfile
			}
		}
	case "add_bookmark":
		if req.Bookmark == nil {
			return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebInvalidArgument
		}
		bm := *req.Bookmark
		if bm.ID == "" {
			bm.ID = fmt.Sprintf("bm-%d", len(h.settings.Bookmarks)+1)
		}
		h.settings.Bookmarks = append(h.settings.Bookmarks, bm)
	case "remove_bookmark":
		kept := h.settings.Bookmarks[:0]
		for _, bm := range h.settings.Bookmarks {
			if bm.ID == req.BookmarkKey || bm.URL == req.BookmarkKey {
				continue
			}
			kept = append(kept, bm)
		}
		h.settings.Bookmarks = kept
	case "sync_chrome":
		if !h.settings.ChromeCookieSync || !h.settings.ChromeSyncConfirmed {
			return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebPermissionDenied
		}
		if strings.TrimSpace(req.GestureToken) == "" {
			return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebPermissionDenied
		}
		h.clock++
		if h.settings.ChromeSyncStatus != nil {
			// 仅向插件暴露同步条数与时间戳，内部 dummyCookieValue 严禁出线。
			h.settings.ChromeSyncStatus.Enabled = true
			h.settings.ChromeSyncStatus.SyncedCount += 12
			h.settings.ChromeSyncStatus.LastSyncAtUnix = h.clock
		}
	case "clear_site_data":
		if strings.TrimSpace(req.GestureToken) == "" {
			return pluginapi.WebBrowserSettingsResponse{}, capext.ErrWebPermissionDenied
		}
		if h.settings.ChromeSyncStatus != nil {
			h.settings.ChromeSyncStatus.SyncedCount = 0
		}
	}
	return pluginapi.WebBrowserSettingsResponse{Settings: cloneBrowserSettings(h.settings)}, nil
}

func (h *portabilityWebHost) BrowserLinkRoute(
	ctx context.Context,
	lease capext.WebLease,
	req pluginapi.WebBrowserLinkRouteRequest,
) (pluginapi.WebBrowserLinkRouteResponse, error) {
	h.mu.Lock()
	normLease, err := h.checkLeaseLocked(lease)
	if err != nil {
		h.mu.Unlock()
		return pluginapi.WebBrowserLinkRouteResponse{}, err
	}
	rawURL := strings.TrimSpace(req.URL)
	low := strings.ToLower(rawURL)
	for _, bad := range []string{"javascript:", "data:", "vbscript:", "smb:"} {
		if strings.HasPrefix(low, bad) {
			h.mu.Unlock()
			return pluginapi.WebBrowserLinkRouteResponse{
				Route:   "blocked",
				Scheme:  strings.TrimSuffix(bad, ":"),
				Reason:  "blocked unsafe URL scheme",
				Handled: true,
			}, nil
		}
	}
	defaultInApp := h.settings.DefaultOpenLinks
	h.mu.Unlock()

	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		scheme := "https"
		if strings.HasPrefix(low, "http://") {
			scheme = "http"
		}
		if req.ForceExternal || !defaultInApp {
			return pluginapi.WebBrowserLinkRouteResponse{
				Route:   "external",
				Scheme:  scheme,
				Handled: false,
			}, nil
		}
		openResp, oErr := h.BrowserOpen(ctx, normLease, pluginapi.WebBrowserOpenRequest{
			URL:       rawURL,
			NewTab:    true,
			FromAgent: false,
		})
		if oErr != nil {
			return pluginapi.WebBrowserLinkRouteResponse{}, oErr
		}
		cp := openResp.Tab
		return pluginapi.WebBrowserLinkRouteResponse{
			Route:   "in_app",
			Scheme:  scheme,
			Tab:     &cp,
			Handled: true,
		}, nil
	}

	// 本地单 .html 文件确定性路由至应用内标签页。
	openResp, oErr := h.BrowserOpen(ctx, normLease, pluginapi.WebBrowserOpenRequest{
		URL:       rawURL,
		NewTab:    true,
		FromAgent: false,
	})
	if oErr != nil {
		return pluginapi.WebBrowserLinkRouteResponse{}, oErr
	}
	cp := openResp.Tab
	return pluginapi.WebBrowserLinkRouteResponse{
		Route:   "in_app",
		Scheme:  "file",
		Tab:     &cp,
		Handled: true,
	}, nil
}

func (h *portabilityWebHost) settingsSnapshot() pluginapi.BrowserSettingsView {
	h.mu.Lock()
	defer h.mu.Unlock()
	return cloneBrowserSettings(h.settings)
}

func clonePreviewArtifact(src pluginapi.PreviewArtifactView) pluginapi.PreviewArtifactView {
	cp := src
	cp.LastCheckErrors = append([]string(nil), src.LastCheckErrors...)
	if len(src.State) > 0 {
		cp.State = append(json.RawMessage(nil), src.State...)
	}
	cp.Tweak = cloneTweakSchema(src.Tweak)
	return cp
}

func cloneTweakSchema(src *pluginapi.PreviewTweakSchema) *pluginapi.PreviewTweakSchema {
	if src == nil {
		return nil
	}
	out := &pluginapi.PreviewTweakSchema{Groups: make([]pluginapi.PreviewTweakGroup, len(src.Groups))}
	for gi, g := range src.Groups {
		ng := g
		ng.Controls = make([]pluginapi.PreviewTweakControl, len(g.Controls))
		for ci, c := range g.Controls {
			nc := c
			if len(c.Options) > 0 {
				nc.Options = append([]pluginapi.PreviewTweakOption(nil), c.Options...)
			}
			ng.Controls[ci] = nc
		}
		out.Groups[gi] = ng
	}
	return out
}

func cloneBrowserSettings(src pluginapi.BrowserSettingsView) pluginapi.BrowserSettingsView {
	cp := src
	cp.Bookmarks = append([]pluginapi.BrowserBookmarkView(nil), src.Bookmarks...)
	cp.ChromeProfiles = append([]pluginapi.BrowserChromeProfileView(nil), src.ChromeProfiles...)
	if src.ChromeSyncStatus != nil {
		st := *src.ChromeSyncStatus
		cp.ChromeSyncStatus = &st
	}
	return cp
}

func hasUserActiveTab(tabs []*portabilityBrowserTab) bool {
	for _, t := range tabs {
		if t.view.ActiveForUser {
			return true
		}
	}
	return false
}

func hasAgentActiveTab(tabs []*portabilityBrowserTab) bool {
	for _, t := range tabs {
		if t.view.ActiveForAgent {
			return true
		}
	}
	return false
}

func extractHTMLTitle(rawHTML, fallback string) string {
	if m := htmlTitleRe.FindStringSubmatch(rawHTML); len(m) == 2 {
		if t := strings.TrimSpace(m[1]); t != "" {
			return t
		}
	}
	return fallback
}

func stripHTMLTags(rawHTML string) string {
	var b strings.Builder
	inTag := false
	for _, r := range rawHTML {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
			b.WriteByte(' ')
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func extractHTTPOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return ""
	}
	return scheme + "://" + strings.ToLower(strings.TrimSpace(u.Host))
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func assertWebManifestZeroNetZeroSubproc(t *testing.T, label string, m pluginapi.Manifest, wantCap pluginapi.Capability) {
	t.Helper()
	hasWant := false
	for _, g := range m.Capabilities {
		if g.Name == wantCap {
			hasWant = true
		}
		if g.Name == pluginapi.CapNetFetch || strings.HasPrefix(string(g.Name), "net.") {
			t.Fatalf("%s manifest must declare zero network capability, found %q", label, g.Name)
		}
		if g.Name == pluginapi.CapProcessStdio || strings.HasPrefix(string(g.Name), "process.") {
			t.Fatalf("%s manifest must declare zero subprocess capability, found %q", label, g.Name)
		}
		if len(g.Domains) > 0 || len(g.Binaries) > 0 {
			t.Fatalf("%s manifest capability %q must not declare domains/binaries: %+v", label, g.Name, g)
		}
	}
	if !hasWant {
		t.Fatalf("%s manifest missing required capability %q", label, wantCap)
	}
}

func assertWebSandboxPolicyStrict(
	t *testing.T,
	launcher *webObservingSandboxLauncher,
	pluginID string,
	extPID int,
) {
	t.Helper()
	launches := launcher.launchesFor(pluginID)
	if len(launches) == 0 {
		t.Fatalf("expected >=1 real SandboxLauncher launch for %s", pluginID)
	}
	for _, rec := range launches {
		if rec.AllowNetwork {
			t.Fatalf("sandbox policy violation: %s launched with AllowNetwork=true (%+v)", pluginID, rec)
		}
		if rec.AllowSubprocs {
			t.Fatalf("sandbox policy violation: %s launched with AllowSubprocs=true (%+v)", pluginID, rec)
		}
	}
	if extPID <= 0 || extPID == os.Getpid() || !isDesktopTestPIDAlive(extPID) {
		t.Fatalf("expected live external sandbox subprocess PID for %s, got %d", pluginID, extPID)
	}
	if conns := countProcessNetworkConnections(t, extPID); conns != 0 {
		t.Fatalf("sandbox subprocess %s (pid=%d) must have 0 INET/INET6 sockets, got %d", pluginID, extPID, conns)
	}
}

func tamperManifestSignature(t *testing.T, pluginDir string) {
	t.Helper()
	sigPath := filepath.Join(pluginDir, "manifest.sig")
	raw, err := os.ReadFile(sigPath)
	e2eMust(t, err, "read manifest.sig for tamper")
	var sigDoc struct {
		Alg   string `json:"alg"`
		KeyID string `json:"keyId"`
		Sig   string `json:"sig"`
	}
	e2eMust(t, json.Unmarshal(raw, &sigDoc), "decode manifest.sig")
	sigBytes, err := base64.StdEncoding.DecodeString(sigDoc.Sig)
	e2eMust(t, err, "decode base64 sig")
	if len(sigBytes) == 0 {
		t.Fatal("manifest.sig decoded empty signature bytes")
	}
	sigBytes[0] ^= 0xff
	sigDoc.Sig = base64.StdEncoding.EncodeToString(sigBytes)
	corrupted, err := json.Marshal(sigDoc)
	e2eMust(t, err, "re-marshal corrupted manifest.sig")
	e2eWriteFile(t, sigPath, corrupted, 0o600)
}

func assertDiskPNGExists(t *testing.T, mediaOps *portabilityTempMediaOps, mediaRef, label string) {
	t.Helper()
	if !pluginapi.IsSafeMediaRef(mediaRef) {
		t.Fatalf("%s returned unsafe mediaRef %q", label, mediaRef)
	}
	diskPath := mediaOps.diskPathForRef(mediaRef)
	raw, err := os.ReadFile(diskPath)
	e2eMust(t, err, label+" read screenshot PNG from disk")
	cfg, fmtName, err := stdimage.DecodeConfig(bytes.NewReader(raw))
	e2eMust(t, err, label+" decode screenshot PNG header")
	if fmtName != "png" || cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("%s invalid PNG dimensions: fmt=%q %dx%d", label, fmtName, cfg.Width, cfg.Height)
	}
}

func runModelContextInterceptChain(
	t *testing.T,
	ctx context.Context,
	agentReg *agent.Registry,
	in agent.ModelContextInput,
	label string,
) []prompt.Section {
	t.Helper()
	cur := in
	for _, h := range agentReg.Hooks() {
		if h.TransformModelContext == nil {
			continue
		}
		res, err := h.TransformModelContext(ctx, cur)
		e2eMust(t, err, label+" TransformModelContext")
		if res.ReplacedSections {
			cur.Sections = res.Sections
		}
	}
	return cur.Sections
}

func assertUIRPCStaleMountSeqRejected(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	pluginID, surfaceID, sessionID, method string,
	req any,
	label string,
) {
	t.Helper()
	rawArgs, err := json.Marshal(req)
	e2eMust(t, err, label+" marshal stale mountSeq args")
	gen, seq := ensureTestSurfaceMounted(t, ctx, rt, pluginID, surfaceID, sessionID, method)
	_, err = rt.InvokeUIRPC(ctx, pluginID, gen, seq, pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		SessionID: sessionID,
		Method:    method,
		Args:      rawArgs,
	})
	if err == nil {
		t.Fatalf("%s expected stale mountSeq rejection on %s/%s, got nil", label, pluginID, method)
	}
	var perr *pluginapi.Error
	if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidArgument || !strings.Contains(strings.ToLower(perr.Message), "mountseq") {
		t.Fatalf("%s expected CodeInvalidArgument stale mountSeq on %s/%s, got %v", label, pluginID, method, err)
	}
}

type webCapturedEvent struct {
	PluginID  string
	SurfaceID string
	Topic     string
	Payload   map[string]any
}

type webFlowRecorder struct {
	mu          sync.Mutex
	hostActions []uischema.HostAction
	htmlEvents  []webCapturedEvent
}

func (r *webFlowRecorder) recordHostAction(act uischema.HostAction) {
	r.mu.Lock()
	r.hostActions = append(r.hostActions, act)
	r.mu.Unlock()
}

func (r *webFlowRecorder) recordHTMLEvent(pluginID, surfaceID, topic string, payload any) {
	var m map[string]any
	if raw, ok := payload.(map[string]any); ok {
		m = raw
	}
	r.mu.Lock()
	r.htmlEvents = append(r.htmlEvents, webCapturedEvent{
		PluginID:  pluginID,
		SurfaceID: surfaceID,
		Topic:     topic,
		Payload:   m,
	})
	r.mu.Unlock()
}

func (r *webFlowRecorder) countHostActions(kind uischema.HostActionKind, target string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, a := range r.hostActions {
		if a.Kind == kind && a.Target == target {
			n++
		}
	}
	return n
}

func (r *webFlowRecorder) findHTMLEvent(pluginID, topic string, match func(map[string]any) bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.htmlEvents {
		if ev.PluginID == pluginID && ev.Topic == topic {
			if match == nil || match(ev.Payload) {
				return true
			}
		}
	}
	return false
}

type previewFlowParams struct {
	stage          string
	sessID         string
	workDir        string
	localHTMLPath  string
	outsidePath    string
	wantGenNot     string
	baseMountSeq   uint64
	activeMountSeq uint64
}

func assertPreviewWorkflowEndToEnd(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	agentReg *agent.Registry,
	webHost *portabilityWebHost,
	mediaOps *portabilityTempMediaOps,
	surfMu *sync.Mutex,
	surfState *pluginsurface.State,
	rec *webFlowRecorder,
	p previewFlowParams,
) (publishedSnapID, startPaneGen string) {
	t.Helper()
	toolName := webpreview.PluginID + "/" + webpreview.ToolName
	previewTool, ok := agentReg.LookupFor(p.sessID, toolName, rt.ToolFilter())
	if !ok {
		t.Fatalf("%s expected %s registered in agent.Registry", p.stage, toolName)
	}

	// 1. 失败预检门禁：含异常标记的 HTML 在 check=true 时报错，且未通过预检的快照禁止仅凭 id 发布。
	brokenInput, err := json.Marshal(map[string]any{
		"title": "Broken Widget",
		"html":  "<html><title>Broken</title><body><!-- trigger-error --></body></html>",
		"check": true,
	})
	e2eMust(t, err, p.stage+" marshal broken check input")
	brokenOut := previewTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-prv-broken-" + p.stage,
		SessionID:  p.sessID,
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: p.workDir},
	}, brokenInput)
	if !brokenOut.IsError {
		t.Fatalf("%s broken preview check=true must return IsError=true, got %+v", p.stage, brokenOut)
	}
	var brokenDet webpreview.CardDetails
	e2eMust(t, json.Unmarshal(brokenOut.Details, &brokenDet), p.stage+" unmarshal broken CardDetails")
	if brokenDet.SnapshotID == "" || brokenDet.CheckedOK || len(brokenDet.Exceptions) == 0 {
		t.Fatalf("%s expected failed check diagnostics, got %+v", p.stage, brokenDet)
	}
	blockedPubInput, _ := json.Marshal(map[string]any{"id": brokenDet.SnapshotID})
	blockedPubOut := previewTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-prv-blocked-pub-" + p.stage,
		SessionID:  p.sessID,
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: p.workDir},
	}, blockedPubInput)
	if !blockedPubOut.IsError {
		t.Fatalf("%s publishing unchecked/failed snapshot %s must be blocked", p.stage, brokenDet.SnapshotID)
	}

	// 2. 隔离本地 .html 夹具：check=true 离屏预检返回 PNG 截图与零异常 -> 仅传 id 发布。
	localCheckInput, err := json.Marshal(map[string]any{
		"path":   p.localHTMLPath,
		"check":  true,
		"height": 420,
		"state":  map[string]any{"step": 1, "stage": p.stage},
	})
	e2eMust(t, err, p.stage+" marshal local html preview check")
	localCheckOut := previewTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-prv-local-check-" + p.stage,
		SessionID:  p.sessID,
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: p.workDir},
	}, localCheckInput)
	if localCheckOut.IsError {
		t.Fatalf("%s local html preview check=true failed: %+v", p.stage, localCheckOut)
	}
	var checkDet webpreview.CardDetails
	e2eMust(t, json.Unmarshal(localCheckOut.Details, &checkDet), p.stage+" unmarshal local check CardDetails")
	if !checkDet.CheckedOK || checkDet.Published || checkDet.SourceKind != "path" || len(checkDet.Exceptions) != 0 || len(checkDet.ConsoleErrors) != 0 {
		t.Fatalf("%s unexpected local html check CardDetails: %+v", p.stage, checkDet)
	}
	if len(localCheckOut.Images) != 1 ||
		localCheckOut.Images[0].Type != "image" ||
		localCheckOut.Images[0].MediaType != "image/png" ||
		"media://"+localCheckOut.Images[0].Path != checkDet.ScreenshotRef {
		t.Fatalf("%s expected 1 screenshot image ref matching %q in check ToolOutput, got %+v", p.stage, checkDet.ScreenshotRef, localCheckOut.Images)
	}
	assertDiskPNGExists(t, mediaOps, checkDet.ScreenshotRef, p.stage+" preview check screenshot")

	// 越界目录的本地 .html 路径必须被受控 WebHost 拒绝。
	outsideInput, _ := json.Marshal(map[string]any{"path": p.outsidePath, "check": true})
	outsideOut := previewTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-prv-outside-" + p.stage,
		SessionID:  p.sessID,
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: p.workDir},
	}, outsideInput)
	if !outsideOut.IsError {
		t.Fatalf("%s outside-fixture local html path must be rejected, got %+v", p.stage, outsideOut)
	}

	// 仅传 id 发布已通过预检的快照。
	publishInput, _ := json.Marshal(map[string]any{"id": checkDet.SnapshotID})
	pubOut := previewTool.Execute(ctx, &agent.ToolContext{
		CallID:     "call-prv-publish-" + p.stage,
		SessionID:  p.sessID,
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: p.workDir},
	}, publishInput)
	if pubOut.IsError {
		t.Fatalf("%s publish by id %s failed: %+v", p.stage, checkDet.SnapshotID, pubOut)
	}
	var pubDet webpreview.CardDetails
	e2eMust(t, json.Unmarshal(pubOut.Details, &pubDet), p.stage+" unmarshal publish CardDetails")
	if !pubDet.Published || !pubDet.CheckedOK || pubDet.SnapshotID != checkDet.SnapshotID {
		t.Fatalf("%s unexpected publish CardDetails: %+v", p.stage, pubDet)
	}
	publishedSnapID = pubDet.SnapshotID

	// 3. 验证 StartPaneItem（kind="artifact", TargetPath=="", ActionID=="open_snapshot"）发布并可触发 open_snapshot。
	var startItem pluginsurface.StartPaneEntry
	e2eWaitUntil(t, 5*time.Second, p.stage+" plume.preview StartPaneItem published", func() bool {
		surfMu.Lock()
		defer surfMu.Unlock()
		for _, item := range surfState.StartPaneItems(p.sessID) {
			if item.Owner != webpreview.PluginID || item.ID != publishedSnapID {
				continue
			}
			if p.wantGenNot != "" && item.Generation == p.wantGenNot {
				continue
			}
			startItem = item
			return true
		}
		return false
	})
	if startItem.Kind != "artifact" || startItem.TargetPath != "" || startItem.TargetSlotID != "" || startItem.ActionID != "open_snapshot" {
		t.Fatalf("%s unexpected preview StartPaneItem contract: %+v", p.stage, startItem)
	}
	startPaneGen = startItem.Generation

	// 4. MountUI + web_surface.sync_mount 递增 MountSeq -> 拒绝旧 MountSeq -> web_surface.tweaks 实时调参。
	_, previewGen, err := rt.MountUI(ctx, webpreview.PluginID, pluginapi.UIMountRequest{
		Kind:      pluginapi.UISlotToolCard,
		SurfaceID: webPreviewCardSurfID,
		SlotID:    webpreview.CardSlotID,
		SessionID: p.sessID,
		MountSeq:  p.baseMountSeq,
	})
	e2eMust(t, err, p.stage+" MountUI preview card")
	recordTestSurfaceMount(rt, webpreview.PluginID, webPreviewCardSurfID, previewGen, p.baseMountSeq)

	sync1 := invokeUIRPCJSON[pluginapi.WebSurfaceSyncMountRequest, pluginapi.WebSurfaceSyncMountResponse](
		t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID, pluginapi.WebSurfaceRPCSyncMount,
		pluginapi.WebSurfaceSyncMountRequest{
			ResourceID: publishedSnapID,
			MountSeq:   p.baseMountSeq,
			WindowID:   "win-main",
			Visible:    true,
			Focused:    true,
			Width:      640,
			Height:     420,
		},
	)
	if !sync1.OK || sync1.MountSeq != p.baseMountSeq {
		t.Fatalf("%s unexpected initial preview sync_mount: %+v", p.stage, sync1)
	}

	sync2 := invokeUIRPCJSON[pluginapi.WebSurfaceSyncMountRequest, pluginapi.WebSurfaceSyncMountResponse](
		t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID, pluginapi.WebSurfaceRPCSyncMount,
		pluginapi.WebSurfaceSyncMountRequest{
			ResourceID: publishedSnapID,
			MountSeq:   p.activeMountSeq,
			WindowID:   "win-popout",
			Popout:     true,
			Visible:    true,
			Focused:    true,
			Width:      760,
			Height:     520,
		},
	)
	if !sync2.OK || sync2.MountSeq != p.activeMountSeq || !sync2.ReloadNeeded {
		t.Fatalf("%s expected ReloadNeeded=true on MountSeq advance %d->%d, got %+v",
			p.stage, p.baseMountSeq, p.activeMountSeq, sync2)
	}

	// 旧 MountSeq 请求必须被 sync_mount / tweaks / state / action 全部拒绝。
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID,
		pluginapi.WebSurfaceRPCSyncMount, pluginapi.WebSurfaceSyncMountRequest{
			ResourceID: publishedSnapID,
			MountSeq:   p.baseMountSeq,
		}, p.stage+" preview stale sync_mount")
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID,
		pluginapi.WebSurfaceRPCTweaks, pluginapi.WebSurfaceTweaksRequest{
			ResourceID: publishedSnapID,
			MountSeq:   p.baseMountSeq,
			Values:     map[string]any{"density": 2.0},
		}, p.stage+" preview stale tweaks")
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID,
		pluginapi.WebSurfaceRPCState, pluginapi.WebSurfaceStateRequest{
			ResourceID: publishedSnapID,
			MountSeq:   p.baseMountSeq,
		}, p.stage+" preview stale state")
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID,
		pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
			ActionID:   "activate",
			ResourceID: publishedSnapID,
			MountSeq:   p.baseMountSeq,
		}, p.stage+" preview stale action")

	// 当前有效 MountSeq 下实时调参（Send=true 经宿主直接发送给模型，不覆写用户草稿）并从 web_surface.state 读回覆盖值。
	tweakResp := invokeUIRPCJSON[pluginapi.WebSurfaceTweaksRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID, pluginapi.WebSurfaceRPCTweaks,
		pluginapi.WebSurfaceTweaksRequest{
			ResourceID: publishedSnapID,
			MountSeq:   p.activeMountSeq,
			Values:     map[string]any{"density": 1.75, "theme": "ocean"},
			Send:       true,
		},
	)
	sentTweakText := webHost.LastPreviewSentText(publishedSnapID)
	if !tweakResp.OK || !tweakResp.Refresh || tweakResp.DraftText != "" || strings.TrimSpace(tweakResp.Message) == "" ||
		!strings.Contains(sentTweakText, "density = 1.75") || !strings.Contains(sentTweakText, "theme = ocean") {
		t.Fatalf("%s unexpected preview web_surface.tweaks response=%+v sentText=%q", p.stage, tweakResp, sentTweakText)
	}

	stateResp := invokeUIRPCJSON[pluginapi.WebSurfaceStateRequest, pluginapi.WebSurfaceStateResponse](
		t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID, pluginapi.WebSurfaceRPCState,
		pluginapi.WebSurfaceStateRequest{ResourceID: publishedSnapID, MountSeq: p.activeMountSeq},
	)
	if stateResp.Mode != "preview" || stateResp.MountSeq != p.activeMountSeq || stateResp.ActiveID != publishedSnapID {
		t.Fatalf("%s unexpected preview web_surface.state: %+v", p.stage, stateResp)
	}
	foundUpdatedTweak := false
	for _, a := range stateResp.Artifacts {
		if a.SnapshotID == publishedSnapID && a.Tweak != nil {
			for _, g := range a.Tweak.Groups {
				for _, c := range g.Controls {
					if c.Key == "theme" && c.Value == "ocean" {
						foundUpdatedTweak = true
					}
				}
			}
		}
	}
	if !foundUpdatedTweak {
		t.Fatalf("%s web_surface.state did not reflect updated tweak value theme=ocean", p.stage)
	}

	// 5. InterceptModelContext：tool_result 续步不消耗脏状态，新一轮用户消息精确注入 <preview-state-changes>。
	dirtyJSON := json.RawMessage(fmt.Sprintf(`{"marker":"%s","stage":"%s"}`, webPreviewDirtyMarker, p.stage))
	e2eMust(t, webHost.RecordPreviewStateChange(publishedSnapID, dirtyJSON), p.stage+" mark preview state dirty")

	toolResultSecs := runModelContextInterceptChain(t, ctx, agentReg, agent.ModelContextInput{
		SessionID: p.sessID,
		CWD:       p.workDir,
		Messages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.Content{{Type: "tool_result", Text: "ok"}},
		}},
	}, p.stage+" tool_result turn")
	for _, sec := range toolResultSecs {
		if sec.ID == "preview:state-changes" {
			t.Fatalf("%s tool_result continuation turn must NOT drain/inject preview:state-changes", p.stage)
		}
	}

	userSecs := runModelContextInterceptChain(t, ctx, agentReg, agent.ModelContextInput{
		SessionID: p.sessID,
		CWD:       p.workDir,
		Messages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.Content{{Type: "text", Text: "Use the tweaked parameters"}},
		}},
	}, p.stage+" user turn dirty state")
	var gotGuide, gotDirty string
	for _, sec := range userSecs {
		switch sec.ID {
		case "preview:usage-guide":
			gotGuide = sec.Text
		case "preview:state-changes":
			gotDirty = sec.Text
		}
	}
	if !strings.Contains(gotGuide, "window.plume.state") {
		t.Fatalf("%s missing preview:usage-guide section: %q", p.stage, gotGuide)
	}
	if !strings.Contains(gotDirty, "<preview-state-changes>") ||
		!strings.Contains(gotDirty, publishedSnapID) ||
		!strings.Contains(gotDirty, webPreviewDirtyMarker) {
		t.Fatalf("%s missing expected preview:state-changes injection: %q", p.stage, gotDirty)
	}

	// 6. web_surface.action：capture_copy（整页截图落盘 + 事件推送）与 move_to_panel（HostActionOpenPanel + 5 元组绑定）。
	capResp := invokeUIRPCJSON[pluginapi.WebSurfaceActionRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID, pluginapi.WebSurfaceRPCAction,
		pluginapi.WebSurfaceActionRequest{
			ActionID:   "capture_copy",
			ResourceID: publishedSnapID,
			MountSeq:   p.activeMountSeq,
		},
	)
	if !capResp.OK || capResp.ActiveID != publishedSnapID {
		t.Fatalf("%s preview capture_copy failed: %+v", p.stage, capResp)
	}
	var capturedMediaRef string
	e2eWaitUntil(t, 5*time.Second, p.stage+" web_surface.captured event with disk PNG", func() bool {
		return rec.findHTMLEvent(webpreview.PluginID, "web_surface.captured", func(m map[string]any) bool {
			if m["snapshotId"] != publishedSnapID {
				return false
			}
			ref, _ := m["mediaRef"].(string)
			if ref != "" {
				capturedMediaRef = ref
				return true
			}
			return false
		})
	})
	assertDiskPNGExists(t, mediaOps, capturedMediaRef, p.stage+" preview capture_copy PNG")

	beforeOpenPanel := rec.countHostActions(uischema.HostActionOpenPanel, webpreview.PanelSlotID)
	moveResp := invokeUIRPCJSON[pluginapi.WebSurfaceActionRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webpreview.PluginID, webPreviewCardSurfID, p.sessID, pluginapi.WebSurfaceRPCAction,
		pluginapi.WebSurfaceActionRequest{
			ActionID:     "move_to_panel",
			ResourceID:   publishedSnapID,
			MountSeq:     p.activeMountSeq,
			GestureToken: "gt-preview-move-panel",
		},
	)
	if !moveResp.OK || !moveResp.Refresh || moveResp.ActiveID != publishedSnapID {
		t.Fatalf("%s preview move_to_panel failed: %+v", p.stage, moveResp)
	}
	if after := rec.countHostActions(uischema.HostActionOpenPanel, webpreview.PanelSlotID); after != beforeOpenPanel+1 {
		t.Fatalf("%s expected HostActionOpenPanel(+1) for %s, before=%d after=%d",
			p.stage, webpreview.PanelSlotID, beforeOpenPanel, after)
	}
	binding, hasBind := webHost.previewBinding(publishedSnapID, webPreviewCardSurfID)
	curGen, alive := rt.Host().InstanceGen(webpreview.PluginID)
	if !alive || !hasBind ||
		binding.Lease.PluginID != webpreview.PluginID ||
		binding.Lease.InstanceGen != curGen ||
		binding.SessionID != p.sessID ||
		binding.ResourceID != publishedSnapID ||
		binding.SurfaceID != webPreviewCardSurfID ||
		binding.MountSeq != p.activeMountSeq {
		t.Fatalf("%s unexpected preview 5-tuple PageBinding: has=%v curGen=%d binding=%+v", p.stage, hasBind, curGen, binding)
	}
	// 验证受控宿主自身的 5 元组 MountSeq 守卫也拒绝旧 MountSeq 控制请求。
	if _, err := webHost.PreviewControl(ctx, binding.Lease, pluginapi.WebPreviewControlRequest{
		SnapshotID: publishedSnapID,
		SurfaceID:  webPreviewCardSurfID,
		MountSeq:   p.activeMountSeq - 1,
		Op:         "reload",
	}); !errors.Is(err, capext.ErrWebInvalidArgument) {
		t.Fatalf("%s WebHost PreviewControl must reject stale MountSeq, got %v", p.stage, err)
	}

	// 验证点击 StartPaneItem（ActionID="open_snapshot"）在携带手势令牌时打开右侧面板，缺失令牌时拒绝。
	if err := rt.Host().DispatchActionForGeneration(ctx, webpreview.PluginID, startItem.Generation, startItem.SurfaceID, startItem.SessionID, uischema.ActionEvent{
		DocumentID: startItem.DocumentID,
		Slot:       uischema.SlotStartPaneItem,
		Revision:   startItem.Revision,
		ActionID:   startItem.ActionID,
	}); err == nil {
		t.Fatalf("%s open_snapshot without GestureToken must fail", p.stage)
	}
	beforeStartOpen := rec.countHostActions(uischema.HostActionOpenPanel, webpreview.PanelSlotID)
	e2eMust(t, rt.Host().DispatchActionForGeneration(ctx, webpreview.PluginID, startItem.Generation, startItem.SurfaceID, startItem.SessionID, uischema.ActionEvent{
		DocumentID:   startItem.DocumentID,
		Slot:         uischema.SlotStartPaneItem,
		Revision:     startItem.Revision,
		ActionID:     startItem.ActionID,
		GestureToken: "gt-start-pane-open-snap",
	}), p.stage+" dispatch StartPaneItem open_snapshot with gesture")
	if after := rec.countHostActions(uischema.HostActionOpenPanel, webpreview.PanelSlotID); after != beforeStartOpen+1 {
		t.Fatalf("%s expected HostActionOpenPanel(+1) on StartPaneItem open_snapshot, before=%d after=%d",
			p.stage, beforeStartOpen, after)
	}

	return publishedSnapID, startPaneGen
}

type browserFlowParams struct {
	stage              string
	sessID             string
	workDir            string
	localHTMLPath      string
	linkLocalHTMLPath  string
	wantGenNot         string
	wantStartGenNot    string
	wantSearchEngine   string
	nextSearchEngine   string
	nextBookmarkTitle  string
	nextBookmarkURL    string
	expectSettingsSync bool
	baseMountSeq       uint64
	activeMountSeq     uint64
}

type webLinkOpenResult struct {
	Handled bool   `json:"handled"`
	Error   string `json:"error,omitempty"`
	TabID   string `json:"tabId,omitempty"`
}

func invokeBrowserLinkOpen(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	sessID string,
	args map[string]any,
	label string,
) webLinkOpenResult {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	e2eMust(t, err, label+" marshal link.open args")
	rpcResp, err := rt.InvokeUIRPC(ctx, webbrowser.PluginID, "", 0, pluginapi.UIRPCRequest{
		SurfaceID: webbrowser.LinkOpenerSlotID,
		SessionID: sessID,
		Method:    "link.open",
		Args:      rawArgs,
	})
	e2eMust(t, err, label+" InvokeUIRPC link.open")
	var out webLinkOpenResult
	e2eMust(t, json.Unmarshal(rpcResp.Result, &out), label+" unmarshal link.open result")
	return out
}

// withExternalWebHTMLSlotEntries 为外置市场/本地包的可挂载视图槽位补齐隔离 HTML 入口与对应最小资产（符合 I21 契约）。
func withExternalWebHTMLSlotEntries(m pluginapi.Manifest) (pluginapi.Manifest, fs.FS) {
	htmlBytes := []byte("<!doctype html><html><body>external web view</body></html>")
	cp := m
	cp.UISlots = slices.Clone(m.UISlots)
	needAsset := false
	for i := range cp.UISlots {
		if pluginapi.IsMountableViewSlot(cp.UISlots[i].Kind) && cp.UISlots[i].Entry == "" {
			cp.UISlots[i].Entry = "ui/index.html"
			needAsset = true
		}
	}
	if needAsset {
		cp.UIAssets = append(slices.Clone(m.UIAssets), pluginapi.AssetDigest{
			Path:   "ui/index.html",
			SHA256: e2eSHA256Hex(htmlBytes),
			Size:   int64(len(htmlBytes)),
		})
	}
	return cp, fstest.MapFS{
		"ui/index.html": {Data: htmlBytes},
	}
}

func assertBrowserWorkflowEndToEnd(
	t *testing.T,
	ctx context.Context,
	rt *Runtime,
	agentReg *agent.Registry,
	webHost *portabilityWebHost,
	mediaOps *portabilityTempMediaOps,
	surfMu *sync.Mutex,
	surfState *pluginsurface.State,
	rec *webFlowRecorder,
	p browserFlowParams,
) (settingsGen, startPaneGen string) {
	t.Helper()

	// 1. 校验内嵌 skill_browser.md 已随仓库外零改写编译完整注入模型上下文。
	skillSecs := runModelContextInterceptChain(t, ctx, agentReg, agent.ModelContextInput{
		SessionID: p.sessID,
		CWD:       p.workDir,
	}, p.stage+" browser skill intercept")
	foundSkill := false
	for _, sec := range skillSecs {
		if sec.ID == "browser:skill" && strings.Contains(sec.Text, "browser_open") {
			foundSkill = true
			break
		}
	}
	if !foundSkill {
		t.Fatalf("%s expected embedded skill_browser.md injected via browser:skill section", p.stage)
	}

	openTool, ok := agentReg.LookupFor(p.sessID, webbrowser.PluginID+"/"+webbrowser.ToolOpen, rt.ToolFilter())
	if !ok {
		t.Fatalf("%s missing %s tool", p.stage, webbrowser.ToolOpen)
	}
	actTool, ok := agentReg.LookupFor(p.sessID, webbrowser.PluginID+"/"+webbrowser.ToolAct, rt.ToolFilter())
	if !ok {
		t.Fatalf("%s missing %s tool", p.stage, webbrowser.ToolAct)
	}
	tabsTool, ok := agentReg.LookupFor(p.sessID, webbrowser.PluginID+"/"+webbrowser.ToolTabs, rt.ToolFilter())
	if !ok {
		t.Fatalf("%s missing %s tool", p.stage, webbrowser.ToolTabs)
	}
	shotTool, ok := agentReg.LookupFor(p.sessID, webbrowser.PluginID+"/"+webbrowser.ToolScreenshot, rt.ToolFilter())
	if !ok {
		t.Fatalf("%s missing %s tool", p.stage, webbrowser.ToolScreenshot)
	}

	newToolCtx := func(callID string, approver func(agent.ApprovalRequest) agent.ApprovalDecision) *agent.ToolContext {
		tc := &agent.ToolContext{
			CallID:     callID,
			SessionID:  p.sessID,
			IsTopLevel: true,
			Permission: agent.PermissionAuto,
			Scope:      workspace.Scope{CWD: p.workDir},
		}
		if approver != nil {
			tc.SetApprover(func(_ context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, error) {
				if req.Plugin != webbrowser.PluginID {
					return agent.DecisionDeny, fmt.Errorf("unexpected approval plugin %q", req.Plugin)
				}
				return approver(req), nil
			})
		}
		return tc
	}
	clearShortCircuit := func(tag string) {
		_ = runModelContextInterceptChain(t, ctx, agentReg, agent.ModelContextInput{
			SessionID: p.sessID,
			CWD:       p.workDir,
		}, p.stage+" clear short-circuit "+tag)
	}

	// 2. browser_open 隔离本地 .html 夹具：未批阻断 -> 审批后放行，URL 脱敏为 plume-local://。
	localOpenArgs, _ := json.Marshal(map[string]any{"url": p.localHTMLPath})
	beforeLocalOpens := webHost.openCallsFor(p.localHTMLPath)
	deniedLocal := openTool.Execute(ctx, newToolCtx("call-br-local-deny-"+p.stage, func(agent.ApprovalRequest) agent.ApprovalDecision {
		return agent.DecisionDeny
	}), localOpenArgs)
	if !deniedLocal.IsError {
		t.Fatalf("%s unapproved local html browser_open must be blocked, got %+v", p.stage, deniedLocal)
	}
	if after := webHost.openCallsFor(p.localHTMLPath); after != beforeLocalOpens {
		t.Fatalf("%s denied local html must not call WebHost.BrowserOpen (before=%d after=%d)", p.stage, beforeLocalOpens, after)
	}

	clearShortCircuit("local-html")
	allowedLocal := openTool.Execute(ctx, newToolCtx("call-br-local-allow-"+p.stage, func(agent.ApprovalRequest) agent.ApprovalDecision {
		return agent.DecisionAllowOnce
	}), localOpenArgs)
	if allowedLocal.IsError {
		t.Fatalf("%s approved local html browser_open failed: %+v", p.stage, allowedLocal)
	}
	var localSnap struct {
		TabID string `json:"tabId"`
		URL   string `json:"url"`
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	e2eMust(t, json.Unmarshal([]byte(allowedLocal.Content), &localSnap), p.stage+" unmarshal local browser_open result")
	if localSnap.TabID == "" ||
		!strings.HasPrefix(localSnap.URL, "plume-local://") ||
		!strings.Contains(localSnap.Title, "Isolated Local Browser Fixture") ||
		!strings.Contains(localSnap.Text, "Fixture Local Body") {
		t.Fatalf("%s unexpected local html browser_open snapshot: %+v", p.stage, localSnap)
	}

	// 3. browser_open 跨源重定向审批门禁：源站放行但跨源目标未批必须阻断；审批通过后放行。
	crossArgs, _ := json.Marshal(map[string]any{"url": webCrossSourceURL, "newTab": true})
	crossDenied := openTool.Execute(ctx, newToolCtx("call-br-cross-deny-"+p.stage, func(req agent.ApprovalRequest) agent.ApprovalDecision {
		if strings.Contains(req.Subject, webCrossTargetOrigin) {
			return agent.DecisionDeny
		}
		return agent.DecisionAllowOnce
	}), crossArgs)
	if !crossDenied.IsError {
		t.Fatalf("%s unapproved cross-origin target %s must be blocked, got %+v", p.stage, webCrossTargetOrigin, crossDenied)
	}

	clearShortCircuit("cross-origin")
	crossAllowed := openTool.Execute(ctx, newToolCtx("call-br-cross-allow-"+p.stage, func(req agent.ApprovalRequest) agent.ApprovalDecision {
		if strings.Contains(req.Subject, webCrossTargetOrigin) {
			webHost.ApproveOrigin(p.sessID, webCrossTargetOrigin)
		}
		return agent.DecisionAllowOnce
	}), crossArgs)
	if crossAllowed.IsError {
		t.Fatalf("%s approved cross-origin browser_open failed: %+v", p.stage, crossAllowed)
	}
	var crossSnap struct {
		TabID string `json:"tabId"`
		URL   string `json:"url"`
	}
	e2eMust(t, json.Unmarshal([]byte(crossAllowed.Content), &crossSnap), p.stage+" unmarshal cross-origin snapshot")
	if crossSnap.TabID == "" || crossSnap.URL != webCrossTargetURL {
		t.Fatalf("%s expected cross-origin landing URL %s, got %+v", p.stage, webCrossTargetURL, crossSnap)
	}

	// 4. browser_act（单步 click + 批量 steps type+read）、browser_tabs（list/switch/viewport）与 browser_screenshot。
	actArgs, _ := json.Marshal(map[string]any{
		"tabId": localSnap.TabID,
		"steps": []map[string]any{
			{"action": "click", "ref": "e1", "label": "Fixture Button"},
			{"action": "type", "ref": "e2", "text": "hello-" + p.stage},
		},
		"read": true,
	})
	actOut := actTool.Execute(ctx, newToolCtx("call-br-act-"+p.stage, nil), actArgs)
	if actOut.IsError || !strings.Contains(actOut.Content, "clicked:e1") || !strings.Contains(actOut.Content, "typed:hello-"+p.stage) {
		t.Fatalf("%s browser_act failed or missing mutations: %+v", p.stage, actOut)
	}

	tabsListArgs, _ := json.Marshal(map[string]any{"action": "list"})
	tabsListOut := tabsTool.Execute(ctx, newToolCtx("call-br-tabs-list-"+p.stage, nil), tabsListArgs)
	if tabsListOut.IsError || !strings.Contains(tabsListOut.Content, localSnap.TabID) || !strings.Contains(tabsListOut.Content, crossSnap.TabID) {
		t.Fatalf("%s browser_tabs(list) missing opened tabs: %+v", p.stage, tabsListOut)
	}

	tabsSwitchArgs, _ := json.Marshal(map[string]any{"action": "switch", "tabId": localSnap.TabID})
	tabsSwitchOut := tabsTool.Execute(ctx, newToolCtx("call-br-tabs-switch-"+p.stage, nil), tabsSwitchArgs)
	if tabsSwitchOut.IsError {
		t.Fatalf("%s browser_tabs(switch) failed: %+v", p.stage, tabsSwitchOut)
	}

	tabsVPArgs, _ := json.Marshal(map[string]any{"action": "viewport", "tabId": localSnap.TabID, "preset": "tablet", "width": 768, "height": 1024, "zoom": 1.25})
	tabsVPOut := tabsTool.Execute(ctx, newToolCtx("call-br-tabs-vp-"+p.stage, nil), tabsVPArgs)
	if tabsVPOut.IsError || !strings.Contains(tabsVPOut.Content, `"preset":"tablet"`) {
		t.Fatalf("%s browser_tabs(viewport) failed: %+v", p.stage, tabsVPOut)
	}

	tabsCloseArgs, _ := json.Marshal(map[string]any{"action": "close", "tabId": crossSnap.TabID})
	tabsCloseOut := tabsTool.Execute(ctx, newToolCtx("call-br-tabs-close-"+p.stage, nil), tabsCloseArgs)
	if tabsCloseOut.IsError || !strings.Contains(tabsCloseOut.Content, `"closedId":"`+crossSnap.TabID+`"`) {
		t.Fatalf("%s browser_tabs(close) failed: %+v", p.stage, tabsCloseOut)
	}

	curBrowserGen, browserAlive := rt.Host().InstanceGen(webbrowser.PluginID)
	brBind, hasBrBind := webHost.browserBinding(localSnap.TabID)
	if !browserAlive || !hasBrBind ||
		brBind.Lease.PluginID != webbrowser.PluginID ||
		brBind.Lease.InstanceGen != curBrowserGen ||
		brBind.SessionID != p.sessID ||
		brBind.ResourceID != localSnap.TabID ||
		brBind.SurfaceID != webbrowser.PanelSlotID {
		t.Fatalf("%s unexpected browser 5-tuple PageBinding: has=%v curGen=%d binding=%+v", p.stage, hasBrBind, curBrowserGen, brBind)
	}

	shotArgs, _ := json.Marshal(map[string]any{"tabId": localSnap.TabID})
	shotOut := shotTool.Execute(ctx, newToolCtx("call-br-shot-"+p.stage, nil), shotArgs)
	if shotOut.IsError || len(shotOut.Images) != 1 || shotOut.Images[0].Type != "image" || shotOut.Images[0].MediaType != "image/png" {
		t.Fatalf("%s browser_screenshot failed: %+v", p.stage, shotOut)
	}
	var shotPayload struct {
		TabID    string `json:"tabId"`
		MediaRef string `json:"mediaRef"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
	}
	e2eMust(t, json.Unmarshal([]byte(shotOut.Content), &shotPayload), p.stage+" unmarshal browser_screenshot payload")
	if shotPayload.TabID != localSnap.TabID || shotPayload.Width <= 0 || shotPayload.Height <= 0 ||
		"media://"+shotOut.Images[0].Path != shotPayload.MediaRef {
		t.Fatalf("%s unexpected browser_screenshot payload/image mismatch: payload=%+v img=%+v", p.stage, shotPayload, shotOut.Images[0])
	}
	assertDiskPNGExists(t, mediaOps, shotPayload.MediaRef, p.stage+" browser_screenshot PNG")

	// 5. link.open RPC 确定性路由：外链应用内打开、forceExternal 交系统浏览器、危险协议拦截、本地 .html 应用内打开。
	inAppLink := invokeBrowserLinkOpen(t, ctx, rt, p.sessID, map[string]any{
		"url":          webDocsURL,
		"sessionId":    p.sessID,
		"gestureToken": "gt-link-inapp",
	}, p.stage+" link.open in_app")
	if !inAppLink.Handled || inAppLink.Error != "" || inAppLink.TabID == "" {
		t.Fatalf("%s link.open expected in-app handled=true with tabId, got %+v", p.stage, inAppLink)
	}

	extLink := invokeBrowserLinkOpen(t, ctx, rt, p.sessID, map[string]any{
		"url":           webExternalURL,
		"sessionId":     p.sessID,
		"forceExternal": true,
	}, p.stage+" link.open external")
	if extLink.Handled || extLink.Error != "" {
		t.Fatalf("%s link.open forceExternal expected handled=false, got %+v", p.stage, extLink)
	}

	blockedLink := invokeBrowserLinkOpen(t, ctx, rt, p.sessID, map[string]any{
		"url":       "javascript:alert(1)",
		"sessionId": p.sessID,
	}, p.stage+" link.open blocked scheme")
	if !blockedLink.Handled || blockedLink.Error == "" {
		t.Fatalf("%s link.open javascript: must be blocked with handled=true and error, got %+v", p.stage, blockedLink)
	}

	localLink := invokeBrowserLinkOpen(t, ctx, rt, p.sessID, map[string]any{
		"url":       p.linkLocalHTMLPath,
		"sessionId": p.sessID,
	}, p.stage+" link.open local html")
	if !localLink.Handled || localLink.Error != "" || localLink.TabID == "" {
		t.Fatalf("%s link.open local .html expected handled=true with tabId, got %+v", p.stage, localLink)
	}

	// 6. web_surface.sync_mount / navigate / action（omnibox、approve_origin、过期 MountSeq 拒绝）。
	_, browserGen, err := rt.MountUI(ctx, webbrowser.PluginID, pluginapi.UIMountRequest{
		Kind:      pluginapi.UISlotPanel,
		SurfaceID: webBrowserPanelSurfID,
		SlotID:    webbrowser.PanelSlotID,
		SessionID: p.sessID,
		MountSeq:  p.baseMountSeq,
	})
	e2eMust(t, err, p.stage+" MountUI browser panel")
	recordTestSurfaceMount(rt, webbrowser.PluginID, webBrowserPanelSurfID, browserGen, p.baseMountSeq)

	bSync1 := invokeUIRPCJSON[pluginapi.WebSurfaceSyncMountRequest, pluginapi.WebSurfaceSyncMountResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCSyncMount,
		pluginapi.WebSurfaceSyncMountRequest{
			ResourceID: localSnap.TabID,
			MountSeq:   p.baseMountSeq,
			WindowID:   "win-main",
			IsPanel:    true,
			Visible:    true,
			Focused:    true,
		},
	)
	if !bSync1.OK || bSync1.MountSeq != p.baseMountSeq {
		t.Fatalf("%s unexpected initial browser sync_mount: %+v", p.stage, bSync1)
	}

	bSync2 := invokeUIRPCJSON[pluginapi.WebSurfaceSyncMountRequest, pluginapi.WebSurfaceSyncMountResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCSyncMount,
		pluginapi.WebSurfaceSyncMountRequest{
			ResourceID: localSnap.TabID,
			MountSeq:   p.activeMountSeq,
			WindowID:   "win-popout",
			Popout:     true,
			IsPanel:    true,
			Visible:    true,
			Focused:    true,
		},
	)
	if !bSync2.OK || bSync2.MountSeq != p.activeMountSeq || !bSync2.ReloadNeeded {
		t.Fatalf("%s expected browser sync_mount ReloadNeeded=true on popout change, got %+v", p.stage, bSync2)
	}

	// 过期 MountSeq 拒绝验证（sync_mount / state / navigate / action）。
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID,
		pluginapi.WebSurfaceRPCSyncMount, pluginapi.WebSurfaceSyncMountRequest{
			MountSeq: p.baseMountSeq,
		}, p.stage+" browser stale sync_mount")
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID,
		pluginapi.WebSurfaceRPCState, pluginapi.WebSurfaceStateRequest{
			MountSeq: p.baseMountSeq,
		}, p.stage+" browser stale state")
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID,
		pluginapi.WebSurfaceRPCNavigate, pluginapi.WebSurfaceNavigateRequest{
			Op:       "reload",
			MountSeq: p.baseMountSeq,
		}, p.stage+" browser stale navigate")
	assertUIRPCStaleMountSeqRejected(t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID,
		pluginapi.WebSurfaceRPCAction, pluginapi.WebSurfaceActionRequest{
			ActionID: "omnibox",
			Text:     webOmniboxDomainInput,
			MountSeq: p.baseMountSeq,
		}, p.stage+" browser stale action")

	// web_surface.navigate（goto + reload）。
	navGoto := invokeUIRPCJSON[pluginapi.WebSurfaceNavigateRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCNavigate,
		pluginapi.WebSurfaceNavigateRequest{
			Op:       "goto",
			URL:      webNavGotoURL,
			NewTab:   true,
			MountSeq: p.activeMountSeq,
		},
	)
	if !navGoto.OK || navGoto.ActiveID == "" {
		t.Fatalf("%s browser web_surface.navigate(goto) failed: %+v", p.stage, navGoto)
	}

	navReload := invokeUIRPCJSON[pluginapi.WebSurfaceNavigateRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCNavigate,
		pluginapi.WebSurfaceNavigateRequest{
			Op:         "reload",
			ResourceID: navGoto.ActiveID,
			MountSeq:   p.activeMountSeq,
		},
	)
	if !navReload.OK {
		t.Fatalf("%s browser web_surface.navigate(reload) failed: %+v", p.stage, navReload)
	}

	// web_surface.action(omnibox)：裸域名自动补全 https:// 并触发 HostActionOpenPanel。
	beforeBrowserPanel := rec.countHostActions(uischema.HostActionOpenPanel, webbrowser.PanelSlotID)
	omniResp := invokeUIRPCJSON[pluginapi.WebSurfaceActionRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCAction,
		pluginapi.WebSurfaceActionRequest{
			ActionID:     "omnibox",
			Text:         webOmniboxDomainInput,
			MountSeq:     p.activeMountSeq,
			GestureToken: "gt-browser-omnibox",
			Params:       map[string]string{"newTab": "true"},
		},
	)
	if !omniResp.OK || omniResp.ActiveID == "" {
		t.Fatalf("%s browser web_surface.action(omnibox) failed: %+v", p.stage, omniResp)
	}
	if after := rec.countHostActions(uischema.HostActionOpenPanel, webbrowser.PanelSlotID); after != beforeBrowserPanel+1 {
		t.Fatalf("%s omnibox expected HostActionOpenPanel(+1), before=%d after=%d", p.stage, beforeBrowserPanel, after)
	}
	stAfterOmni := invokeUIRPCJSON[pluginapi.WebSurfaceStateRequest, pluginapi.WebSurfaceStateResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCState,
		pluginapi.WebSurfaceStateRequest{MountSeq: p.activeMountSeq},
	)
	foundOmniTab := false
	for _, tab := range stAfterOmni.Tabs {
		if tab.ID == omniResp.ActiveID && tab.URL == webOmniboxResolvedURL {
			foundOmniTab = true
			break
		}
	}
	if !foundOmniTab {
		t.Fatalf("%s expected omnibox tab %s with URL %s, got %+v", p.stage, omniResp.ActiveID, webOmniboxResolvedURL, stAfterOmni.Tabs)
	}

	// web_surface.action(approve_origin)：先触发宿主对未批跨源站点 webGatedOrigin 拦截产生待审批项，再经 approve_origin 批准放行。
	gatedArgs, _ := json.Marshal(map[string]any{"url": webGatedURL, "newTab": true})
	gatedDenied := openTool.Execute(ctx, newToolCtx("call-br-gated-deny-"+p.stage, func(agent.ApprovalRequest) agent.ApprovalDecision {
		// 仅批准前端提示而不授权宿主，迫使宿主返回 Denied=true 并在插件侧登记待确认审批条。
		return agent.DecisionAllowOnce
	}), gatedArgs)
	if !gatedDenied.IsError {
		t.Fatalf("%s expected host-side gate to deny unapproved %s, got %+v", p.stage, webGatedOrigin, gatedDenied)
	}

	stPending := invokeUIRPCJSON[pluginapi.WebSurfaceStateRequest, pluginapi.WebSurfaceStateResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCState,
		pluginapi.WebSurfaceStateRequest{MountSeq: p.activeMountSeq},
	)
	var gatedApprovalID string
	for _, a := range stPending.Approvals {
		if a.Origin == webGatedOrigin {
			gatedApprovalID = a.ApprovalID
			break
		}
	}
	if gatedApprovalID == "" {
		t.Fatalf("%s expected pending approval for %s in web_surface.state, got %+v", p.stage, webGatedOrigin, stPending.Approvals)
	}

	approveResp := invokeUIRPCJSON[pluginapi.WebSurfaceActionRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCAction,
		pluginapi.WebSurfaceActionRequest{
			ActionID: "approve_origin",
			MountSeq: p.activeMountSeq,
			Params: map[string]string{
				"approvalId": gatedApprovalID,
				"origin":     webGatedOrigin,
				"url":        webGatedURL,
			},
		},
	)
	if !approveResp.OK || approveResp.ActiveID == "" {
		t.Fatalf("%s web_surface.action(approve_origin) failed: %+v", p.stage, approveResp)
	}

	// 批准后清理审批列表并经 stop_takeover 解除短路，再次调用 browser_open 应直接放行。
	stopResp := invokeUIRPCJSON[pluginapi.WebSurfaceActionRequest, pluginapi.WebSurfaceActionResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCAction,
		pluginapi.WebSurfaceActionRequest{ActionID: "stop_takeover", MountSeq: p.activeMountSeq},
	)
	if !stopResp.OK {
		t.Fatalf("%s stop_takeover failed: %+v", p.stage, stopResp)
	}
	gatedAllowed := openTool.Execute(ctx, newToolCtx("call-br-gated-allow-"+p.stage, nil), gatedArgs)
	if gatedAllowed.IsError || !strings.Contains(gatedAllowed.Content, webGatedURL) {
		t.Fatalf("%s browser_open after approve_origin must succeed, got %+v", p.stage, gatedAllowed)
	}

	stAfterApprove := invokeUIRPCJSON[pluginapi.WebSurfaceStateRequest, pluginapi.WebSurfaceStateResponse](
		t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, p.sessID, pluginapi.WebSurfaceRPCState,
		pluginapi.WebSurfaceStateRequest{MountSeq: p.activeMountSeq},
	)
	rawStateAfter, err := json.Marshal(stAfterApprove)
	e2eMust(t, err, p.stage+" marshal browser web_surface.state")
	assertNoSecretLeak(t, p.stage+" browser web_surface.state", string(rawStateAfter), portabilityDummyChromeCookie)
	for _, a := range stAfterApprove.Approvals {
		if a.ApprovalID == gatedApprovalID {
			t.Fatalf("%s approved entry %s must be removed from Approvals", p.stage, gatedApprovalID)
		}
	}
	if !strings.Contains(string(rawStateAfter), webGatedURL) {
		t.Fatalf("%s expected approved origin URL %s in browser tabs state", p.stage, webGatedURL)
	}

	// 7. SecBrowser 原生设置页（V24）：确认不再发布旧 SlotNativeSettings 表单文档（D26），
	// 并通过 browser.settings RPC 完成读取、Profile 列表、搜索引擎更新、书签增补、Chrome 同步确认/手势门禁与立即同步（零明文 Cookie 泄漏）。
	surfMu.Lock()
	legacyDocs := surfState.NativeSettingsFor(webbrowser.PluginID)
	surfMu.Unlock()
	if len(legacyDocs) != 0 {
		t.Fatalf("%s expected 0 legacy SlotNativeSettings docs after D26, got %d", p.stage, len(legacyDocs))
	}

	_, setGen, err := rt.MountUI(ctx, webbrowser.PluginID, pluginapi.UIMountRequest{
		Kind:      pluginapi.UISlotNativeSettings,
		SurfaceID: webbrowser.SettingsSlotID,
		SlotID:    webbrowser.SettingsSlotID,
		MountSeq:  p.baseMountSeq,
	})
	e2eMust(t, err, p.stage+" MountUI browser native_settings")
	recordTestSurfaceMount(rt, webbrowser.PluginID, webbrowser.SettingsSlotID, setGen, p.baseMountSeq)
	settingsGen = setGen

	callBrowserSettings := func(req pluginapi.WebBrowserSettingsRequest, label string) pluginapi.WebBrowserSettingsResponse {
		resp := invokeUIRPCJSON[pluginapi.WebBrowserSettingsRequest, pluginapi.WebBrowserSettingsResponse](
			t, ctx, rt, webbrowser.PluginID, webbrowser.SettingsSlotID, p.sessID, "browser.settings", req,
		)
		rawResp, mErr := json.Marshal(resp)
		e2eMust(t, mErr, p.stage+" marshal browser.settings "+label)
		assertNoSecretLeak(t, p.stage+" browser.settings "+label, string(rawResp), portabilityDummyChromeCookie)
		return resp
	}

	gotInit := callBrowserSettings(pluginapi.WebBrowserSettingsRequest{Op: "get"}, "get initial")
	if p.wantSearchEngine != "" && gotInit.Settings.SearchEngine != p.wantSearchEngine {
		t.Fatalf("%s expected initial searchEngine=%q, got %+v", p.stage, p.wantSearchEngine, gotInit.Settings)
	}
	gotProfiles := callBrowserSettings(pluginapi.WebBrowserSettingsRequest{Op: "list_profiles"}, "list_profiles")
	rawProfiles, _ := json.Marshal(gotProfiles.Settings.ChromeProfiles)
	if !strings.Contains(string(rawProfiles), "Work Profile") {
		t.Fatalf("%s expected Work Profile in list_profiles, got %s", p.stage, string(rawProfiles))
	}

	// 更新搜索引擎。
	nextSt := gotProfiles.Settings
	nextSt.SearchEngine = p.nextSearchEngine
	afterEngine := callBrowserSettings(pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &nextSt,
	}, "update search_engine")
	if afterEngine.Settings.SearchEngine != p.nextSearchEngine {
		t.Fatalf("%s expected updated searchEngine=%q, got %+v", p.stage, p.nextSearchEngine, afterEngine.Settings)
	}

	// 添加书签。
	afterBM := callBrowserSettings(pluginapi.WebBrowserSettingsRequest{
		Op: "add_bookmark",
		Bookmark: &pluginapi.BrowserBookmarkView{
			Title: p.nextBookmarkTitle,
			URL:   p.nextBookmarkURL,
		},
	}, "add_bookmark")
	rawBM, _ := json.Marshal(afterBM.Settings.Bookmarks)
	if !strings.Contains(string(rawBM), p.nextBookmarkURL) {
		t.Fatalf("%s expected bookmark %s in response, got %s", p.stage, p.nextBookmarkURL, string(rawBM))
	}

	// 首次启用 Chrome Cookie 同步必须经二次确认并携带 GestureToken，随后触发立即同步并核验零明文 Cookie 泄漏。
	if !p.expectSettingsSync {
		unconfirmed := afterBM.Settings
		unconfirmed.ChromeCookieSync = true
		unconfirmed.ChromeSyncConfirmed = false
		rawUnconf, _ := json.Marshal(pluginapi.WebBrowserSettingsRequest{Op: "update", Settings: &unconfirmed})
		if _, denyErr := rt.InvokeUIRPC(ctx, webbrowser.PluginID, setGen, p.baseMountSeq, pluginapi.UIRPCRequest{
			SurfaceID: webbrowser.SettingsSlotID, SessionID: p.sessID, Method: "browser.settings", Args: rawUnconf,
		}); denyErr == nil {
			t.Fatalf("%s expected unconfirmed chrome_cookie_sync rejected", p.stage)
		}

		noGesture := afterBM.Settings
		noGesture.ChromeCookieSync = true
		noGesture.ChromeSyncConfirmed = true
		rawNoGest, _ := json.Marshal(pluginapi.WebBrowserSettingsRequest{Op: "update", Settings: &noGesture})
		if _, denyErr := rt.InvokeUIRPC(ctx, webbrowser.PluginID, setGen, p.baseMountSeq, pluginapi.UIRPCRequest{
			SurfaceID: webbrowser.SettingsSlotID, SessionID: p.sessID, Method: "browser.settings", Args: rawNoGest,
		}); denyErr == nil {
			t.Fatalf("%s expected chrome_cookie_sync without gestureToken rejected", p.stage)
		}

		confirmed := callBrowserSettings(pluginapi.WebBrowserSettingsRequest{
			Op:           "update",
			Settings:     &noGesture,
			GestureToken: "gt-confirm-chrome-sync",
		}, "confirm chrome_cookie_sync")
		if !confirmed.Settings.ChromeCookieSync {
			t.Fatalf("%s expected ChromeCookieSync=true after confirmed update, got %+v", p.stage, confirmed.Settings)
		}
	}

	beforeSynced := webHost.settingsSnapshot().ChromeSyncStatus.SyncedCount
	_ = callBrowserSettings(pluginapi.WebBrowserSettingsRequest{
		Op:           "sync_chrome",
		GestureToken: "gt-sync-chrome-now",
	}, "sync_chrome")
	if got := webHost.settingsSnapshot(); got.SearchEngine != p.nextSearchEngine || got.ChromeSyncStatus.SyncedCount <= beforeSynced {
		t.Fatalf("%s unexpected persisted BrowserSettingsView: %+v", p.stage, got)
	}

	// 8. 验证 StartPaneItem（kind="link"）发布且归属 plume.browser。
	var brStart pluginsurface.StartPaneEntry
	e2eWaitUntil(t, 5*time.Second, p.stage+" plume.browser StartPaneItem(link) published", func() bool {
		surfMu.Lock()
		defer surfMu.Unlock()
		for _, item := range surfState.StartPaneItems(p.sessID) {
			if item.Owner != webbrowser.PluginID {
				continue
			}
			if p.wantStartGenNot != "" && item.Generation == p.wantStartGenNot {
				continue
			}
			brStart = item
			return true
		}
		return false
	})
	if brStart.Kind != "link" || brStart.TargetSlotID != webbrowser.PanelSlotID || brStart.ActionID != "open_browser_panel" {
		t.Fatalf("%s unexpected browser StartPaneItem: %+v", p.stage, brStart)
	}
	startPaneGen = brStart.Generation
	return settingsGen, startPaneGen
}

func TestPortabilityWeb(t *testing.T) {
	t.Setenv(pluginapi.EnvPluginLocale, "")
	ctx := context.Background()
	repoRoot := portabilityRepoRoot(t)

	// 0. 核实内嵌技能文档 skill_browser.md 存在且非空（将随目录零源码改写原样复制到仓库外模块）。
	skillRaw, err := os.ReadFile(filepath.Join(repoRoot, "internal", "plugin", "builtin", "web", "browser", "skill_browser.md"))
	e2eMust(t, err, "read builtin web/browser/skill_browser.md")
	if len(bytes.TrimSpace(skillRaw)) == 0 {
		t.Fatal("internal/plugin/builtin/web/browser/skill_browser.md must be non-empty")
	}

	// 1. 仓库外独立 Go 1.22.0 模块零源码改写冷构建 plume.preview@1.1.0 与 plume.browser@1.1.0。
	previewMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-web-preview/preview"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := preview.NewServer(pluginapi.Identity{
		ID:      "plume.preview",
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	browserMainSrc := `package main

import (
	"context"
	"os"

	"example.com/portable-web-browser/browser"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func main() {
	srv, _ := browser.NewServer(pluginapi.Identity{
		ID:      "plume.browser",
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	})
	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}
`
	previewBin, previewSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-web-preview",
		"preview",
		"internal/plugin/builtin/web/preview",
		previewMainSrc,
	)
	browserBin, browserSHA := buildOutOfRepoPortablePlugin(
		t,
		repoRoot,
		"example.com/portable-web-browser",
		"browser",
		"internal/plugin/builtin/web/browser",
		browserMainSrc,
	)

	// 2. 构造隔离临时目录与本地 .html 夹具（以及隔离区外对照文件）。
	dataDir := e2eEvalDir(t.TempDir())
	pluginsDir := filepath.Join(dataDir, "plugins")
	stagingDir := filepath.Join(dataDir, ".plugin-staging")
	workDir := e2eEvalDir(t.TempDir())
	mediaRoot := e2eEvalDir(t.TempDir())
	fixtureRoot := e2eEvalDir(t.TempDir())
	outsideRoot := e2eEvalDir(t.TempDir())

	previewLocalHTML := filepath.Join(fixtureRoot, "preview_card.html")
	e2eWriteFile(t, previewLocalHTML, []byte(`<!doctype html><html><head><title>Local Fixture Card</title></head><body><div id="app">Preview Widget</div><script>window.plume && window.plume.tweak && window.plume.tweak({});</script></body></html>`), 0o600)

	browserLocalHTML := filepath.Join(fixtureRoot, "browser_local.html")
	e2eWriteFile(t, browserLocalHTML, []byte(`<!doctype html><html><head><title>Isolated Local Browser Fixture</title></head><body><h1>Fixture Local Body</h1><button id="fixture-btn">Run Fixture Action</button></body></html>`), 0o600)

	linkLocalHTML := filepath.Join(fixtureRoot, "link_doc.html")
	e2eWriteFile(t, linkLocalHTML, []byte(`<!doctype html><html><head><title>Local Link Target</title></head><body><p>Deterministic local link route</p></body></html>`), 0o600)

	outsideHTML := filepath.Join(outsideRoot, "escape.html")
	e2eWriteFile(t, outsideHTML, []byte(`<!doctype html><html><head><title>Outside</title></head><body>blocked</body></html>`), 0o600)

	mediaOps := newPortabilityTempMediaOps(mediaRoot)
	webHost := newPortabilityWebHost(fixtureRoot, mediaOps)

	// 3. 构造官方 Ed25519 信任策略、第三方未授权密钥与伪造独立保留命名空间包。
	policy, officialPriv := newOfficialPlumeTrustPolicy(t, portableWebOfficialKeyID, []string{"plume.", "com.plumeai."})
	thirdPartyPriv := addThirdPartyTrustKey(t, &policy, portableWebThirdPartyKeyID, []string{"plume.", "thirdparty."})

	spoofStandaloneManifest, spoofStandaloneUI := withExternalWebHTMLSlotEntries(webpreview.Manifest(pluginapi.Identity{
		ID:      portableSpoofWebID,
		Version: "2.0.0",
		API:     pluginapi.V2_2Range,
	}))
	installOfficialSignedPlumePlugin(t, pluginsDir, spoofStandaloneManifest, previewBin, previewSHA, spoofStandaloneUI, portableWebThirdPartyKeyID, thirdPartyPriv)

	observingLauncher := newWebObservingSandboxLauncher(t)
	var surfMu sync.Mutex
	surfState := pluginsurface.NewState(nil)
	flowRec := &webFlowRecorder{}

	rt := NewWithConfig(pluginhost.Config{
		DataDir:    dataDir,
		StagingDir: stagingDir,
		PluginRoots: []pluginhost.PluginRoot{
			{Origin: pluginhost.OriginMarket, Dir: pluginsDir},
		},
		Launcher:        observingLauncher,
		TrustPolicy:     policy,
		CapabilityQuota: capgate.QuotaConfig{MaxRequests: 600, Window: time.Minute},
	}, func(fn func()) {
		surfMu.Lock()
		defer surfMu.Unlock()
		fn()
	})
	t.Cleanup(func() {
		_ = rt.Close(context.Background())
		observingLauncher.assertZeroResidual(t)
	})
	rt.Attach(surfState.SetSurfaces)
	rt.SetHostActionGestureVerifier(func(pluginID, generation, _, _, _, token string) bool {
		return pluginID != "" && generation != "" && strings.TrimSpace(token) != ""
	})
	rt.SetHostActionBridge(func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
		flowRec.recordHostAction(act)
		return json.RawMessage(`{"ok":true}`), nil
	})
	rt.SetUIHTMLPublishCallback(func(pluginID, instanceGen string, body pluginapi.UIPublishBody) {
		if instanceGen == "" {
			return
		}
		var payload any
		if len(body.Payload) > 0 {
			_ = json.Unmarshal(body.Payload, &payload)
		}
		flowRec.recordHTMLEvent(pluginID, body.SurfaceID, body.Event, payload)
	})

	agentReg := agent.NewRegistry()
	rt.BindAgent(agentReg)
	rt.BindExtendedCapabilities(capext.Deps{
		WebHost:  webHost,
		MediaOps: mediaOps,
		DataDir:  dataDir,
	})

	builtinPreviewManifest, builtinPreviewRun := webpreview.ContractSpec(pluginapi.Identity{
		ID:      webpreview.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	assertWebManifestZeroNetZeroSubproc(t, "builtin preview v1.0.0", builtinPreviewManifest, pluginapi.CapWebPreview)
	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinPreviewManifest,
		RunStream: builtinPreviewRun,
	}), "register builtin plume.preview@1.0.0")

	builtinBrowserManifest, builtinBrowserRun := webbrowser.ContractSpec(pluginapi.Identity{
		ID:      webbrowser.PluginID,
		Version: "1.0.0",
		API:     pluginapi.V2_2Range,
	})
	assertWebManifestZeroNetZeroSubproc(t, "builtin browser v1.0.0", builtinBrowserManifest, pluginapi.CapBrowser)
	e2eMust(t, rt.RegisterBuiltinContractPlugin(BuiltinContractSpec{
		Manifest:  builtinBrowserManifest,
		RunStream: builtinBrowserRun,
	}), "register builtin plume.browser@1.0.0")

	e2eMust(t, rt.RefreshAndSync(ctx), "initial RefreshAndSync")

	var (
		builtinPreviewGen      uint64
		builtinBrowserGen      uint64
		builtinPreviewStartGen string
		builtinBrowserSetGen   string
		builtinBrowserStartGen string
		marketPreviewGen2      uint64
		marketBrowserGen2      uint64
	)

	// 路径一：进程内 OriginBuiltin v1.0.0 全链路闭环。
	if !t.Run("Path1_BuiltinInProcess_v1_0_0", func(t *testing.T) {
		assertForgedBuiltinNamespaceRejected(t, rt, portableSpoofWebID)
		if _, leaked := agentReg.LookupFor("sess-web-p1", portableSpoofWebID+"/"+webpreview.ToolName, rt.ToolFilter()); leaked {
			t.Fatalf("forged %s must never register tools in agent.Registry", portableSpoofWebID)
		}

		assertCatalogPhaseReady(t, rt, webpreview.PluginID, pluginhost.OriginBuiltin)
		assertCatalogPhaseReady(t, rt, webbrowser.PluginID, pluginhost.OriginBuiltin)
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("builtin v1.0.0 must run in-process with 0 external procs, got %+v", stats)
		}
		for _, pid := range []string{webpreview.PluginID, webbrowser.PluginID} {
			if procPID, running := rt.Host().RunningPID(pid); !running || procPID != 0 {
				t.Fatalf("builtin %s expected running=true pid=0, got running=%v pid=%d", pid, running, procPID)
			}
		}

		var alive bool
		builtinPreviewGen, alive = rt.Host().InstanceGen(webpreview.PluginID)
		if !alive || builtinPreviewGen == 0 {
			t.Fatalf("expected active builtin preview InstanceGen > 0, got %d alive=%v", builtinPreviewGen, alive)
		}
		builtinBrowserGen, alive = rt.Host().InstanceGen(webbrowser.PluginID)
		if !alive || builtinBrowserGen == 0 {
			t.Fatalf("expected active builtin browser InstanceGen > 0, got %d alive=%v", builtinBrowserGen, alive)
		}

		_, builtinPreviewStartGen = assertPreviewWorkflowEndToEnd(t, ctx, rt, agentReg, webHost, mediaOps, &surfMu, surfState, flowRec, previewFlowParams{
			stage:          "Path1_Builtin",
			sessID:         "sess-web-p1",
			workDir:        workDir,
			localHTMLPath:  previewLocalHTML,
			outsidePath:    outsideHTML,
			baseMountSeq:   2,
			activeMountSeq: 5,
		})

		builtinBrowserSetGen, builtinBrowserStartGen = assertBrowserWorkflowEndToEnd(t, ctx, rt, agentReg, webHost, mediaOps, &surfMu, surfState, flowRec, browserFlowParams{
			stage:              "Path1_Builtin",
			sessID:             "sess-web-p1",
			workDir:            workDir,
			localHTMLPath:      browserLocalHTML,
			linkLocalHTMLPath:  linkLocalHTML,
			wantSearchEngine:   "bing",
			nextSearchEngine:   "google",
			nextBookmarkTitle:  "Plume Docs",
			nextBookmarkURL:    webBookmarkURL,
			expectSettingsSync: false,
			baseMountSeq:       2,
			activeMountSeq:     6,
		})
	}) {
		return
	}

	officialPreviewV11, officialPreviewUI := withExternalWebHTMLSlotEntries(webpreview.Manifest(pluginapi.Identity{
		ID:      webpreview.PluginID,
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	}))
	assertWebManifestZeroNetZeroSubproc(t, "official preview v1.1.0", officialPreviewV11, pluginapi.CapWebPreview)

	officialBrowserV11, officialBrowserUI := withExternalWebHTMLSlotEntries(webbrowser.Manifest(pluginapi.Identity{
		ID:      webbrowser.PluginID,
		Version: "1.1.0",
		API:     pluginapi.V2_2Range,
	}))
	assertWebManifestZeroNetZeroSubproc(t, "official browser v1.1.0", officialBrowserV11, pluginapi.CapBrowser)

	// 路径二：官方 Ed25519 签名市场包 v1.1.0 真实禁网禁派生 OS SandboxLauncher 接替 + 精确租约回收与互不误伤验证。
	if !t.Run("Path2_OfficialSignedSandbox_v1_1_0", func(t *testing.T) {
		installOfficialSignedPlumePlugin(t, pluginsDir, officialPreviewV11, previewBin, previewSHA, officialPreviewUI, portableWebOfficialKeyID, officialPriv)
		installOfficialSignedPlumePlugin(t, pluginsDir, officialBrowserV11, browserBin, browserSHA, officialBrowserUI, portableWebOfficialKeyID, officialPriv)
		e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync for official v1.1.0 supersede")

		previewPID := assertOfficialMarketSupersedesBuiltin(t, rt, webpreview.PluginID, "1.1.0")
		browserPID := assertOfficialMarketSupersedesBuiltin(t, rt, webbrowser.PluginID, "1.1.0")
		if previewPID == browserPID {
			t.Fatalf("expected distinct OS sandbox subprocess PIDs for preview and browser, both=%d", previewPID)
		}

		// 核实两款外部插件均在 AllowNetwork=false & AllowSubprocs=false 下运行且零外出网络套接字。
		assertWebSandboxPolicyStrict(t, observingLauncher, webpreview.PluginID, previewPID)
		assertWebSandboxPolicyStrict(t, observingLauncher, webbrowser.PluginID, browserPID)

		// 核实版本切换（v1.0.0 -> v1.1.0）后，旧代际内置租约均精确按 (PluginID, InstanceGen) 触发 RevokeLease 并回收句柄。
		builtinPreviewLease := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: builtinPreviewGen}
		builtinBrowserLease := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: builtinBrowserGen}
		e2eWaitUntil(t, 5*time.Second, "builtin preview & browser leases revoked on v1.1.0 supersede", func() bool {
			return webHost.IsLeaseRevoked(builtinPreviewLease) && webHost.IsLeaseRevoked(builtinBrowserLease)
		})
		prvCalls, prvReclaimed, _, _ := webHost.revokeStats(builtinPreviewLease)
		brCalls, _, brReclaimed, brTokReclaimed := webHost.revokeStats(builtinBrowserLease)
		if prvCalls == 0 || prvReclaimed == 0 {
			t.Fatalf("expected builtin preview lease %+v revoked with handles reclaimed, got calls=%d reclaimed=%d",
				builtinPreviewLease, prvCalls, prvReclaimed)
		}
		if brCalls == 0 || brReclaimed == 0 || brTokReclaimed == 0 {
			t.Fatalf("expected builtin browser lease %+v revoked with handles & tokens reclaimed, got calls=%d handles=%d tokens=%d",
				builtinBrowserLease, brCalls, brReclaimed, brTokReclaimed)
		}

		marketPreviewGen, aliveP := rt.Host().InstanceGen(webpreview.PluginID)
		marketBrowserGen, aliveB := rt.Host().InstanceGen(webbrowser.PluginID)
		if !aliveP || marketPreviewGen <= builtinPreviewGen || !aliveB || marketBrowserGen <= builtinBrowserGen {
			t.Fatalf("expected strictly advancing market InstanceGens: preview=%d(prev %d) browser=%d(prev %d)",
				marketPreviewGen, builtinPreviewGen, marketBrowserGen, builtinBrowserGen)
		}
		marketPreviewLease := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: marketPreviewGen}
		marketBrowserLease := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: marketBrowserGen}
		if webHost.IsLeaseRevoked(marketPreviewLease) || webHost.IsLeaseRevoked(marketBrowserLease) {
			t.Fatalf("fresh market v1.1.0 leases must NOT be revoked: preview=%v browser=%v",
				webHost.IsLeaseRevoked(marketPreviewLease), webHost.IsLeaseRevoked(marketBrowserLease))
		}

		// 在真实 OS 沙箱 v1.1.0 下完整跑通 plume.preview 与 plume.browser 双业务闭环（使用独立会话验证跨源门禁全走通）。
		_, _ = assertPreviewWorkflowEndToEnd(t, ctx, rt, agentReg, webHost, mediaOps, &surfMu, surfState, flowRec, previewFlowParams{
			stage:          "Path2_Sandbox_v1_1_0",
			sessID:         "sess-web-p2",
			workDir:        workDir,
			localHTMLPath:  previewLocalHTML,
			outsidePath:    outsideHTML,
			wantGenNot:     builtinPreviewStartGen,
			baseMountSeq:   10,
			activeMountSeq: 15,
		})

		_, _ = assertBrowserWorkflowEndToEnd(t, ctx, rt, agentReg, webHost, mediaOps, &surfMu, surfState, flowRec, browserFlowParams{
			stage:              "Path2_Sandbox_v1_1_0",
			sessID:             "sess-web-p2",
			workDir:            workDir,
			localHTMLPath:      browserLocalHTML,
			linkLocalHTMLPath:  linkLocalHTML,
			wantGenNot:         builtinBrowserSetGen,
			wantStartGenNot:    builtinBrowserStartGen,
			wantSearchEngine:   "google",
			nextSearchEngine:   "duckduckgo",
			nextBookmarkTitle:  "Sandbox Guide",
			nextBookmarkURL:    webSandboxBookmarkURL,
			expectSettingsSync: true,
			baseMountSeq:       10,
			activeMountSeq:     16,
		})

		// 再次复核运行中沙箱子进程零网络套接字。
		assertWebSandboxPolicyStrict(t, observingLauncher, webpreview.PluginID, previewPID)
		assertWebSandboxPolicyStrict(t, observingLauncher, webbrowser.PluginID, browserPID)

		// 精确租约隔离测试 1：仅停用 plume.preview，断言仅 (plume.preview, marketPreviewGen) 回收，绝不误伤 plume.browser！
		preDisablePrv, _ := webHost.activeHandlesFor(marketPreviewLease)
		_, preDisableBr := webHost.activeHandlesFor(marketBrowserLease)
		if preDisablePrv == 0 || preDisableBr == 0 {
			t.Fatalf("expected active handles before selective disable: preview=%d browser=%d", preDisablePrv, preDisableBr)
		}

		e2eMust(t, rt.SetPluginEnabled(ctx, webpreview.PluginID, false), "disable plume.preview v1.1.0")
		e2eWaitUntil(t, 8*time.Second, "plume.preview v1.1.0 exits and lease revoked", func() bool {
			pid, running := rt.Host().RunningPID(webpreview.PluginID)
			return !running && pid == 0 && !isDesktopTestPIDAlive(previewPID) && webHost.IsLeaseRevoked(marketPreviewLease)
		})
		if remPrv, _ := webHost.activeHandlesFor(marketPreviewLease); remPrv != 0 {
			t.Fatalf("disabled preview lease must reclaim all preview handles, remaining=%d", remPrv)
		}
		if webHost.IsLeaseRevoked(marketBrowserLease) {
			t.Fatal("disabling plume.preview must NEVER revoke plume.browser lease")
		}
		if _, stillBr := webHost.activeHandlesFor(marketBrowserLease); stillBr != preDisableBr {
			t.Fatalf("disabling plume.preview must NOT reclaim browser handles: before=%d after=%d", preDisableBr, stillBr)
		}
		// 确认 plume.browser 仍可正常响应 web_surface.state。
		brAliveState := invokeUIRPCJSON[pluginapi.WebSurfaceStateRequest, pluginapi.WebSurfaceStateResponse](
			t, ctx, rt, webbrowser.PluginID, webBrowserPanelSurfID, "sess-web-p2", pluginapi.WebSurfaceRPCState,
			pluginapi.WebSurfaceStateRequest{MountSeq: 16},
		)
		if brAliveState.Mode != "browser" || len(brAliveState.Tabs) == 0 {
			t.Fatalf("plume.browser must keep operating normally while plume.preview is disabled: %+v", brAliveState)
		}

		// 重新启用 plume.preview，验证新实例获得更高代际 marketPreviewGen2 且不被旧撤销误伤。
		e2eMust(t, rt.SetPluginEnabled(ctx, webpreview.PluginID, true), "re-enable plume.preview v1.1.0")
		reEnabledPreviewPID := assertOfficialMarketSupersedesBuiltin(t, rt, webpreview.PluginID, "1.1.0")
		assertWebSandboxPolicyStrict(t, observingLauncher, webpreview.PluginID, reEnabledPreviewPID)
		var okRePrv bool
		marketPreviewGen2, okRePrv = rt.Host().InstanceGen(webpreview.PluginID)
		if !okRePrv || marketPreviewGen2 <= marketPreviewGen {
			t.Fatalf("expected re-enabled preview InstanceGen > %d, got %d (ok=%v)", marketPreviewGen, marketPreviewGen2, okRePrv)
		}
		marketPreviewLease2 := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: marketPreviewGen2}
		if webHost.IsLeaseRevoked(marketPreviewLease2) {
			t.Fatalf("re-enabled preview lease %+v must not be revoked", marketPreviewLease2)
		}
		// 触发一次有状态预览创建，登记新代际句柄。
		prvTool, ok := agentReg.LookupFor("sess-web-p2", webpreview.PluginID+"/"+webpreview.ToolName, rt.ToolFilter())
		if !ok {
			t.Fatal("missing preview tool after re-enable")
		}
		reCheckIn, _ := json.Marshal(map[string]any{"title": "Re-enabled Check", "html": "<html><title>Re</title><body>ok</body></html>", "check": true})
		reCheckOut := prvTool.Execute(ctx, &agent.ToolContext{
			CallID:     "call-prv-reenable",
			SessionID:  "sess-web-p2",
			IsTopLevel: true,
			Scope:      workspace.Scope{CWD: workDir},
		}, reCheckIn)
		if reCheckOut.IsError {
			t.Fatalf("re-enabled preview check failed: %+v", reCheckOut)
		}

		// 精确租约隔离测试 2：仅停用 plume.browser，断言仅 (plume.browser, marketBrowserGen) 回收，绝不误伤新 plume.preview 实例！
		e2eMust(t, rt.SetPluginEnabled(ctx, webbrowser.PluginID, false), "disable plume.browser v1.1.0")
		e2eWaitUntil(t, 8*time.Second, "plume.browser v1.1.0 exits and lease revoked", func() bool {
			pid, running := rt.Host().RunningPID(webbrowser.PluginID)
			return !running && pid == 0 && !isDesktopTestPIDAlive(browserPID) && webHost.IsLeaseRevoked(marketBrowserLease)
		})
		if _, remBr := webHost.activeHandlesFor(marketBrowserLease); remBr != 0 {
			t.Fatalf("disabled browser lease must reclaim all browser handles, remaining=%d", remBr)
		}
		if webHost.IsLeaseRevoked(marketPreviewLease2) {
			t.Fatal("disabling plume.browser must NEVER revoke re-enabled plume.preview lease")
		}
		if stillPrv, _ := webHost.activeHandlesFor(marketPreviewLease2); stillPrv == 0 {
			t.Fatal("disabling plume.browser must NOT reclaim re-enabled preview handles")
		}

		// 重新启用 plume.browser 并建立一次有状态句柄，准备进入后续安全对抗与卸载回落阶段。
		e2eMust(t, rt.SetPluginEnabled(ctx, webbrowser.PluginID, true), "re-enable plume.browser v1.1.0")
		reEnabledBrowserPID := assertOfficialMarketSupersedesBuiltin(t, rt, webbrowser.PluginID, "1.1.0")
		assertWebSandboxPolicyStrict(t, observingLauncher, webbrowser.PluginID, reEnabledBrowserPID)
		var okReBr bool
		marketBrowserGen2, okReBr = rt.Host().InstanceGen(webbrowser.PluginID)
		if !okReBr || marketBrowserGen2 <= marketBrowserGen {
			t.Fatalf("expected re-enabled browser InstanceGen > %d, got %d (ok=%v)", marketBrowserGen, marketBrowserGen2, okReBr)
		}
		if reLink := invokeBrowserLinkOpen(t, ctx, rt, "sess-web-p2", map[string]any{
			"url":       linkLocalHTML,
			"sessionId": "sess-web-p2",
		}, "re-enabled browser link.open"); !reLink.Handled || reLink.TabID == "" {
			t.Fatalf("re-enabled browser link.open failed: %+v", reLink)
		}
	}) {
		return
	}

	// 路径三：安全对抗 — 第三方未授权密钥 v2.0.0 与篡改坏签 v2.0.0 绝不放行，均回落内置 v1.0.0。
	if !t.Run("Security_BadAndUnauthorizedSignatures_v2_0_0_Rejected", func(t *testing.T) {
		spoofPreviewV2, spoofPreviewUI := withExternalWebHTMLSlotEntries(webpreview.Manifest(pluginapi.Identity{
			ID:      webpreview.PluginID,
			Version: "2.0.0",
			API:     pluginapi.V2_2Range,
		}))
		spoofBrowserV2, spoofBrowserUI := withExternalWebHTMLSlotEntries(webbrowser.Manifest(pluginapi.Identity{
			ID:      webbrowser.PluginID,
			Version: "2.0.0",
			API:     pluginapi.V2_2Range,
		}))

		// 3A. 第三方未授权密钥（AllowReservedPlume=false）签名 v2.0.0 必须拒载并回落内置 v1.0.0。
		installOfficialSignedPlumePlugin(t, pluginsDir, spoofPreviewV2, previewBin, previewSHA, spoofPreviewUI, portableWebThirdPartyKeyID, thirdPartyPriv)
		installOfficialSignedPlumePlugin(t, pluginsDir, spoofBrowserV2, browserBin, browserSHA, spoofBrowserUI, portableWebThirdPartyKeyID, thirdPartyPriv)
		e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after third-party v2.0.0 spoof")

		assertFallbackToBuiltinInProcess(t, rt, webpreview.PluginID, "1.0.0")
		assertFallbackToBuiltinInProcess(t, rt, webbrowser.PluginID, "1.0.0")
		assertForgedBuiltinNamespaceRejected(t, rt, portableSpoofWebID)
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("third-party v2.0.0 spoof must launch 0 external procs, got %+v", stats)
		}

		// 确认先前市场 v1.1.0 预览与浏览器租约均已随退回内置被精确撤销，且已撤销租约调用 WebHost 必返 ErrLeaseRevoked。
		prevPrvLease := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: marketPreviewGen2}
		prevBrLease := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: marketBrowserGen2}
		e2eWaitUntil(t, 5*time.Second, "prior market preview & browser leases revoked on spoof fallback", func() bool {
			return webHost.IsLeaseRevoked(prevPrvLease) && webHost.IsLeaseRevoked(prevBrLease)
		})
		if _, err := webHost.PreviewList(ctx, prevPrvLease, pluginapi.WebPreviewListRequest{}); !errors.Is(err, capext.ErrLeaseRevoked) {
			t.Fatalf("revoked preview lease must return ErrLeaseRevoked, got %v", err)
		}
		if _, err := webHost.BrowserTabs(ctx, prevBrLease, pluginapi.WebBrowserTabsRequest{Op: "list"}); !errors.Is(err, capext.ErrLeaseRevoked) {
			t.Fatalf("revoked browser lease must return ErrLeaseRevoked, got %v", err)
		}

		// 3B. 官方密钥签发 v2.0.0 后篡改 manifest.sig 字节（真实 Ed25519 坏签）绝不放行。
		badPreviewDir := installOfficialSignedPlumePlugin(t, pluginsDir, spoofPreviewV2, previewBin, previewSHA, spoofPreviewUI, portableWebOfficialKeyID, officialPriv)
		badBrowserDir := installOfficialSignedPlumePlugin(t, pluginsDir, spoofBrowserV2, browserBin, browserSHA, spoofBrowserUI, portableWebOfficialKeyID, officialPriv)
		tamperManifestSignature(t, badPreviewDir)
		tamperManifestSignature(t, badBrowserDir)

		e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after corrupted Ed25519 signature v2.0.0")
		assertFallbackToBuiltinInProcess(t, rt, webpreview.PluginID, "1.0.0")
		assertFallbackToBuiltinInProcess(t, rt, webbrowser.PluginID, "1.0.0")
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("corrupted Ed25519 signature v2.0.0 must launch 0 external procs, got %+v", stats)
		}
	}) {
		return
	}

	// 路径四：重装官方签名 v1.1.0 -> 卸载市场包 -> 验证外部 PID 归零、租约精准回收与无损回落内置 v1.0.0 持续可用。
	t.Run("LosslessFallback_UninstallOfficialMarket", func(t *testing.T) {
		installOfficialSignedPlumePlugin(t, pluginsDir, officialPreviewV11, previewBin, previewSHA, officialPreviewUI, portableWebOfficialKeyID, officialPriv)
		installOfficialSignedPlumePlugin(t, pluginsDir, officialBrowserV11, browserBin, browserSHA, officialBrowserUI, portableWebOfficialKeyID, officialPriv)
		e2eMust(t, rt.RefreshAndSync(ctx), "re-install official v1.1.0 before uninstall fallback")

		prvPID := assertOfficialMarketSupersedesBuiltin(t, rt, webpreview.PluginID, "1.1.0")
		brPID := assertOfficialMarketSupersedesBuiltin(t, rt, webbrowser.PluginID, "1.1.0")
		assertWebSandboxPolicyStrict(t, observingLauncher, webpreview.PluginID, prvPID)
		assertWebSandboxPolicyStrict(t, observingLauncher, webbrowser.PluginID, brPID)

		preUninstallPrvGen, okP := rt.Host().InstanceGen(webpreview.PluginID)
		preUninstallBrGen, okB := rt.Host().InstanceGen(webbrowser.PluginID)
		if !okP || !okB || preUninstallPrvGen == 0 || preUninstallBrGen == 0 {
			t.Fatalf("expected active v1.1.0 InstanceGens before uninstall, got prv=%d(%v) br=%d(%v)",
				preUninstallPrvGen, okP, preUninstallBrGen, okB)
		}

		// 在卸载前各产生一条有状态句柄，确保卸载时验证真实 RevokeLease 回收。
		prvTool, ok := agentReg.LookupFor("sess-web-fb", webpreview.PluginID+"/"+webpreview.ToolName, rt.ToolFilter())
		if !ok {
			t.Fatal("missing preview tool before uninstall")
		}
		prePrvIn, _ := json.Marshal(map[string]any{"path": previewLocalHTML, "check": true})
		if out := prvTool.Execute(ctx, &agent.ToolContext{
			CallID:     "call-prv-pre-uninstall",
			SessionID:  "sess-web-fb",
			IsTopLevel: true,
			Scope:      workspace.Scope{CWD: workDir},
		}, prePrvIn); out.IsError {
			t.Fatalf("pre-uninstall preview check failed: %+v", out)
		}
		if res := invokeBrowserLinkOpen(t, ctx, rt, "sess-web-fb", map[string]any{
			"url":       linkLocalHTML,
			"sessionId": "sess-web-fb",
		}, "pre-uninstall link.open"); !res.Handled || res.TabID == "" {
			t.Fatalf("pre-uninstall browser link.open failed: %+v", res)
		}

		// 卸载全部市场包并刷新。
		e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, webpreview.PluginID)), "uninstall market plume.preview")
		e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, webbrowser.PluginID)), "uninstall market plume.browser")
		e2eMust(t, os.RemoveAll(filepath.Join(pluginsDir, portableSpoofWebID)), "remove spoof plugin dir")
		e2eMust(t, rt.RefreshAndSync(ctx), "RefreshAndSync after uninstalling market web packages")

		assertFallbackToBuiltinInProcess(t, rt, webpreview.PluginID, "1.0.0")
		assertFallbackToBuiltinInProcess(t, rt, webbrowser.PluginID, "1.0.0")
		assertCatalogPhaseReady(t, rt, webpreview.PluginID, pluginhost.OriginBuiltin)
		assertCatalogPhaseReady(t, rt, webbrowser.PluginID, pluginhost.OriginBuiltin)
		if stats := rt.Host().Stats(); stats.RunningProcs != 0 {
			t.Fatalf("expected 0 external RunningProcs after uninstall fallback, got %+v", stats)
		}
		for _, pid := range []string{webpreview.PluginID, webbrowser.PluginID} {
			entry, found := e2eFindEntry(rt, pid)
			if !found || len(entry.Shadows) != 0 {
				t.Fatalf("expected %s Shadows cleared after uninstall, found=%v shadows=%v", pid, found, entry.Shadows)
			}
		}

		// 卸载后的市场 v1.1.0 租约必须被精确撤销且句柄清零。
		uninstPrvLease := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: preUninstallPrvGen}
		uninstBrLease := capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: preUninstallBrGen}
		e2eWaitUntil(t, 5*time.Second, "uninstalled v1.1.0 preview & browser leases revoked", func() bool {
			return webHost.IsLeaseRevoked(uninstPrvLease) && webHost.IsLeaseRevoked(uninstBrLease)
		})
		if remP, _ := webHost.activeHandlesFor(uninstPrvLease); remP != 0 {
			t.Fatalf("uninstalled preview lease still has %d active handles", remP)
		}
		if _, remB := webHost.activeHandlesFor(uninstBrLease); remB != 0 {
			t.Fatalf("uninstalled browser lease still has %d active handles", remB)
		}

		// 验证无损回落内置 v1.0.0 后，预览与浏览器核心链路与持久化设置均持续正常可用。
		fbPrvTool, ok := agentReg.LookupFor("sess-web-fb", webpreview.PluginID+"/"+webpreview.ToolName, rt.ToolFilter())
		if !ok {
			t.Fatal("missing fallback builtin preview tool")
		}
		fbCheckIn, _ := json.Marshal(map[string]any{"path": previewLocalHTML, "check": true})
		fbCheckOut := fbPrvTool.Execute(ctx, &agent.ToolContext{
			CallID:     "call-prv-fb-check",
			SessionID:  "sess-web-fb",
			IsTopLevel: true,
			Scope:      workspace.Scope{CWD: workDir},
		}, fbCheckIn)
		if fbCheckOut.IsError {
			t.Fatalf("fallback builtin preview check failed: %+v", fbCheckOut)
		}
		var fbCheckDet webpreview.CardDetails
		e2eMust(t, json.Unmarshal(fbCheckOut.Details, &fbCheckDet), "unmarshal fallback check CardDetails")
		fbPubIn, _ := json.Marshal(map[string]any{"id": fbCheckDet.SnapshotID})
		if fbPubOut := fbPrvTool.Execute(ctx, &agent.ToolContext{
			CallID:     "call-prv-fb-pub",
			SessionID:  "sess-web-fb",
			IsTopLevel: true,
			Scope:      workspace.Scope{CWD: workDir},
		}, fbPubIn); fbPubOut.IsError {
			t.Fatalf("fallback builtin preview publish failed: %+v", fbPubOut)
		}

		fbLink := invokeBrowserLinkOpen(t, ctx, rt, "sess-web-fb", map[string]any{
			"url":       webDocsURL,
			"sessionId": "sess-web-fb",
		}, "fallback builtin link.open")
		if !fbLink.Handled || fbLink.TabID == "" {
			t.Fatalf("fallback builtin link.open failed: %+v", fbLink)
		}
		if st := webHost.settingsSnapshot(); st.SearchEngine != "duckduckgo" || len(st.Bookmarks) < 2 {
			t.Fatalf("fallback builtin must preserve persisted settings across transitions: %+v", st)
		}

		// 终审全链路沙箱策略：整个测试期间全部外部沙箱启动均为 AllowNetwork=false 且 AllowSubprocs=false。
		allLaunches := observingLauncher.allLaunches()
		if len(allLaunches) < 4 {
			t.Fatalf("expected >=4 real SandboxLauncher launches across test lifecycle, got %d", len(allLaunches))
		}
		for _, rec := range allLaunches {
			if rec.AllowNetwork || rec.AllowSubprocs {
				t.Fatalf("final sandbox audit failed: found unsafe launch %+v", rec)
			}
		}
		t.Logf(
			"portability_web_verified launches=%d allow_network=false allow_subprocs=false builtin_revoked_preview=%v builtin_revoked_browser=%v",
			len(allLaunches),
			webHost.IsLeaseRevoked(capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: builtinPreviewGen}),
			webHost.IsLeaseRevoked(capext.WebLease{PluginID: webbrowser.PluginID, InstanceGen: builtinBrowserGen}),
		)
	})
}

// TestPortabilityWebRejectsEmptyEntryAndRetiredHostNative 验证 I21 边界：
// 外置包声明无 Entry 的大页/面板/工具卡，或携带已退役 host_native / nativeView 字段，均被显式拒载。
func TestPortabilityWebRejectsEmptyEntryAndRetiredHostNative(t *testing.T) {
	jsBytes := []byte("export default {};\n")
	jsSHA := e2eSHA256Hex(jsBytes)
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "external_empty_entry_page",
			raw:  `{"manifestVersion":2,"id":"vendor.web.noentry.page","version":"1.0.0","displayName":"NoEntryPage","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"page","id":"web-page","title":"Web Page"}]}`,
		},
		{
			name: "external_empty_entry_panel",
			raw:  `{"manifestVersion":2,"id":"vendor.web.noentry.panel","version":"1.0.0","displayName":"NoEntryPanel","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"panel","id":"browser-panel","title":"Browser"}]}`,
		},
		{
			name: "external_empty_entry_tool_card",
			raw:  `{"manifestVersion":2,"id":"vendor.web.noentry.card","version":"1.0.0","displayName":"NoEntryCard","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"tool_card","id":"preview-card","tools":["preview"]}]}`,
		},
		{
			name: "external_retired_host_native",
			raw:  `{"manifestVersion":2,"id":"vendor.web.hostnative","version":"1.0.0","displayName":"HostNative","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"panel","id":"browser-panel","presentation":"host_native"}]}`,
		},
		{
			name: "external_retired_native_view",
			raw:  `{"manifestVersion":2,"id":"vendor.web.nativeview","version":"1.0.0","displayName":"NativeView","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + jsSHA + `"}},"uiSlots":[{"kind":"panel","id":"preview-panel","presentation":"host_native","nativeView":"web_surface"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tc.name)
			e2eWriteFile(t, filepath.Join(dir, "dist", "index.mjs"), jsBytes, 0o600)
			e2eWriteFile(t, filepath.Join(dir, "manifest.json"), []byte(tc.raw), 0o600)
			_, err := InspectLocalDir(dir)
			var perr *pluginapi.Error
			if !errors.As(err, &perr) || perr.Code != pluginapi.CodeInvalidManifest {
				t.Fatalf("%s expected CodeInvalidManifest, got %v", tc.name, err)
			}
		})
	}
}
