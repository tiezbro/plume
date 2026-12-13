// contributors_test.go 验证外部插件贡献者与内置插件在全部扩展槽上的合并派发、外部设置页回落及面板清理行为。
package plugins

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
)

type extFullStub struct {
	id             string
	panelKind      string
	railPageID     string
	slashName      string
	settingsID     string
	slashHandled   []string
	cleanedTabs    []string
	renderedPlugin []string
}

var (
	_ SidebarContributor            = (*extFullStub)(nil)
	_ ChatCardContributor           = (*extFullStub)(nil)
	_ PanelTabContributor           = (*extFullStub)(nil)
	_ CommandContributor            = (*extFullStub)(nil)
	_ SlashCommandExecutor          = (*extFullStub)(nil)
	_ MentionContributor            = (*extFullStub)(nil)
	_ SelectionActionContributor    = (*extFullStub)(nil)
	_ QueueActionContributor        = (*extFullStub)(nil)
	_ ComposerAboveContributor      = (*extFullStub)(nil)
	_ EnvironmentSectionContributor = (*extFullStub)(nil)
	_ RailPageContributor           = (*extFullStub)(nil)
	_ NotificationContributor       = (*extFullStub)(nil)
	_ ExternalSettingsProvider      = (*extFullStub)(nil)
)

func (e *extFullStub) SessionBadges(_ SidebarSessionReq, _ locales.Messages) []SidebarBadge {
	return []SidebarBadge{{Key: e.id, Label: e.id}}
}
func (e *extFullStub) SessionMenuItems(_ SidebarSessionReq, _ locales.Messages) []SidebarMenuItem {
	return []SidebarMenuItem{{Key: e.id, Placement: SidebarMenuMain, Title: e.id}}
}
func (e *extFullStub) InterceptSessionClick(_ string, _ ui.Modifiers) bool {
	return false
}
func (e *extFullStub) MatchToolCard(req ToolCardReq) bool { return req.ToolName == e.id }
func (e *extFullStub) BuildToolCard(_ locales.Messages, _ ToolCardReq) {
}
func (e *extFullStub) MatchDeliveryRow(req DeliveryRowReq) bool { return req.DeliveryKind == e.id }
func (e *extFullStub) BuildDeliveryRow(_ locales.Messages, _ DeliveryRowReq) {
}
func (e *extFullStub) PanelSpecs(_ locales.Messages) []PluginPanelSpec {
	if e.panelKind == "" {
		return nil
	}
	return []PluginPanelSpec{{Kind: e.panelKind, Title: e.id, Order: 1}}
}
func (e *extFullStub) BuildPanelBody(_ locales.Messages, _ PanelBodyReq) {
}
func (e *extFullStub) CleanupPanelTab(tabID int, kind string) {
	e.cleanedTabs = append(e.cleanedTabs, kind)
	_ = tabID
}
func (e *extFullStub) PanelConsumesEscape(_ int, _ string) bool { return false }
func (e *extFullStub) CmdKEntries(_ string, _ locales.Messages) []PluginCmdKEntry {
	return []PluginCmdKEntry{{ID: e.id, Title: e.id}}
}
func (e *extFullStub) SlashCommands(_ locales.Messages) []commands.Entry {
	return []commands.Entry{{Name: e.slashName}}
}
func (e *extFullStub) HandleGlobalShortcut(_ string) bool { return false }
func (e *extFullStub) ExecuteSlashCommand(_, name, args string) bool {
	if name != e.slashName {
		return false
	}
	e.slashHandled = append(e.slashHandled, name+":"+args)
	return true
}
func (e *extFullStub) MentionItems(_ MentionQuery, _ locales.Messages) []MentionItem {
	return []MentionItem{{ID: e.id, InsertText: "@" + e.id, Priority: 1}}
}
func (e *extFullStub) SelectionActions(_ SelectionActionReq, _ locales.Messages) []SelectionActionItem {
	return []SelectionActionItem{{Key: e.id, Label: e.id}}
}
func (e *extFullStub) QueueActions(_ QueueActionReq, _ locales.Messages) []QueueActionItem {
	return []QueueActionItem{{Key: e.id, Label: e.id}}
}
func (e *extFullStub) BuildComposerAbove(_ locales.Messages, _ ComposerAboveReq) {
}
func (e *extFullStub) EnvironmentSections(_ EnvironmentSectionReq, _ locales.Messages) []environment.SectionSnapshot {
	return []environment.SectionSnapshot{{ID: environment.SectionID(e.id), Place: environment.PlaceBackground}}
}
func (e *extFullStub) RailPages(_ locales.Messages) []RailPageSpec {
	if e.railPageID == "" {
		return nil
	}
	return []RailPageSpec{{ID: e.railPageID, Title: e.id, Order: 1}}
}
func (e *extFullStub) BuildRailPage(_ locales.Messages, _ string, _, _ float32) {
}
func (e *extFullStub) NotificationItems(_ locales.Messages) []NotificationItem {
	return []NotificationItem{{ID: e.id, Title: e.id, Priority: 1}}
}
func (e *extFullStub) HasPluginSettings(pluginID string) bool {
	return e.settingsID != "" && pluginID == e.settingsID
}
func (e *extFullStub) BuildPluginSettingsBody(pluginID string) {
	e.renderedPlugin = append(e.renderedPlugin, pluginID)
}

func TestExternalContributorsMergedDispatchAndSettingsAndCleanup(t *testing.T) {
	reg := NewRegistry()

	builtin := &fullStubPlugin{
		manifest:   BuiltinManifest{ID: "plume.builtin-one", DefaultEnabled: true, CanDisable: true},
		priority:   10,
		panelKind:  "builtin-panel",
		railPageID: "builtin-page",
	}
	if err := reg.Register(builtin); err != nil {
		t.Fatal(err)
	}

	var enabled atomic.Bool
	enabled.Store(true)
	ext := &extFullStub{
		id:         "vendor.ext",
		panelKind:  "ext:vendor.ext:board",
		railPageID: "ext:vendor.ext:home",
		slashName:  "jira",
		settingsID: "vendor.ext",
	}
	_ = reg.RegisterExternalContributor(ExternalContributor{
		ID:          "vendor.ext",
		Priority:    5,
		Contributor: ext,
		Enabled:     enabled.Load,
	})

	if got := reg.SidebarContributors(); len(got) != 2 {
		t.Fatalf("SidebarContributors len = %d, want 2", len(got))
	}
	if badges := reg.SidebarBadges(SidebarSessionReq{SessionID: "s1"}, locales.Messages{}); len(badges) != 2 || badges[0].Key != "vendor.ext" {
		t.Fatalf("expected external badge ordered first by priority, got %+v", badges)
	}
	if got := reg.PanelTabContributors(); len(got) != 2 {
		t.Fatalf("PanelTabContributors len = %d, want 2", len(got))
	}
	if pc := reg.PanelTabContributorFor("ext:vendor.ext:board", locales.Messages{}); pc == nil {
		t.Fatal("expected external PanelTabContributorFor match")
	}
	if got := reg.RailPageContributors(); len(got) != 2 {
		t.Fatalf("RailPageContributors len = %d, want 2", len(got))
	}
	if rc := reg.RailPageContributorFor("ext:vendor.ext:home", locales.Messages{}); rc == nil {
		t.Fatal("expected external RailPageContributorFor match")
	}
	if got := reg.CommandContributors(); len(got) != 2 {
		t.Fatalf("CommandContributors len = %d, want 2", len(got))
	}
	if !reg.HasSlashCommand("/jira") {
		t.Fatal("expected external slash command to be visible")
	}
	if !reg.ExecuteSlashCommand("s1", "jira", "PLM-1") || !slices.Equal(ext.slashHandled, []string{"jira:PLM-1"}) {
		t.Fatalf("expected external ExecuteSlashCommand to run, handled=%v", ext.slashHandled)
	}
	if got := reg.MentionContributors(); len(got) != 2 {
		t.Fatalf("MentionContributors len = %d, want 2", len(got))
	}
	if items := reg.MentionItems(MentionQuery{Query: "v"}, locales.Messages{}); len(items) != 2 || items[0].ID != "vendor.ext" {
		t.Fatalf("unexpected MentionItems: %+v", items)
	}
	if len(reg.ChatCardContributors()) != 2 || reg.FindToolCardContributor(ToolCardReq{ToolName: "vendor.ext"}) == nil {
		t.Fatal("expected external ChatCardContributor match")
	}
	if len(reg.SelectionActionContributors()) != 2 || len(reg.QueueActionContributors()) != 2 ||
		len(reg.ComposerAboveContributors()) != 2 || len(reg.EnvironmentSectionContributors()) != 2 ||
		len(reg.NotificationContributors()) != 2 {
		t.Fatal("expected external contributor included across all merged contributor slots")
	}

	// 外部设置页通过 ExternalSettingsProvider 按 pluginID 回落命中。
	sc := reg.SettingsContributorFor("vendor.ext")
	if sc == nil {
		t.Fatal("expected external SettingsContributorFor match")
	}
	sc.BuildSettingsBody(locales.Messages{})
	if !slices.Equal(ext.renderedPlugin, []string{"vendor.ext"}) {
		t.Fatalf("expected BuildPluginSettingsBody called with vendor.ext, got %v", ext.renderedPlugin)
	}
	if reg.SettingsContributorFor("vendor.other") != nil {
		t.Fatal("unexpected SettingsContributorFor match for plugin without settings")
	}
	if reg.SettingsContributorFor("plume.builtin-one") == nil {
		t.Fatal("expected builtin SettingsContributorFor match")
	}

	// 停用外部贡献者后，常规查询与设置页跳过该条目，但 CleanupPanelTab 仍负责回收已开面板资源。
	enabled.Store(false)
	if len(reg.SidebarContributors()) != 1 || len(reg.PanelTabContributors()) != 1 ||
		len(reg.RailPageContributors()) != 1 || len(reg.CommandContributors()) != 1 ||
		len(reg.MentionContributors()) != 1 {
		t.Fatal("disabled external contributor should be excluded from active dispatch")
	}
	if reg.SettingsContributorFor("vendor.ext") != nil {
		t.Fatal("disabled external contributor should not serve SettingsContributorFor")
	}
	reg.CleanupPanelTab(42, "ext:vendor.ext:board")
	if !slices.Equal(ext.cleanedTabs, []string{"ext:vendor.ext:board"}) {
		t.Fatalf("expected CleanupPanelTab to notify external contributor even when disabled, got %v", ext.cleanedTabs)
	}
}

type stubExternalWelcomeLine struct {
	has  bool
	text string
}

func (s *stubExternalWelcomeLine) HasWelcomeLine() bool                       { return s.has }
func (s *stubExternalWelcomeLine) CurrentWelcomeLine(string) (string, bool)   { return s.text, true }
func (s *stubExternalWelcomeLine) RefreshWelcomeLine(context.Context, string) {}

func TestExternalWelcomeLineContributorMergedAndToggleable(t *testing.T) {
	reg := NewRegistry()
	if reg.ActiveWelcomeLineContributor() != nil {
		t.Fatal("expected nil ActiveWelcomeLineContributor on empty registry")
	}
	var enabled atomic.Bool
	enabled.Store(true)
	ext := &stubExternalWelcomeLine{has: true, text: "Stay calm"}
	unreg := reg.RegisterExternalContributor(ExternalContributor{
		ID:          "plume.external-ui-adapter",
		Contributor: ext,
		Enabled:     enabled.Load,
	})
	wc := reg.ActiveWelcomeLineContributor()
	if wc == nil {
		t.Fatal("expected external WelcomeLineContributor included in ActiveWelcomeLineContributor")
	}
	if got, ready := wc.CurrentWelcomeLine("en"); !ready || got != "Stay calm" {
		t.Fatalf("unexpected external welcome line: got=%q ready=%v", got, ready)
	}
	enabled.Store(false)
	if reg.ActiveWelcomeLineContributor() != nil {
		t.Fatal("disabled external WelcomeLineContributor must be excluded")
	}
	enabled.Store(true)
	unreg()
	if reg.ActiveWelcomeLineContributor() != nil {
		t.Fatal("unregistered external WelcomeLineContributor must be excluded")
	}
}

// TestLegacyContributorInterfaceCountCeiling 冻结旧式 Go Contributor 接口数量上限（只减不增），并防止已删除的 SidebarRowStyleContributor 回流。
func TestLegacyContributorInterfaceCountCeiling(t *testing.T) {
	const maxLegacyContributorInterfaces = 35
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve current test file path")
	}
	pkgDir := filepath.Dir(thisFile)
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(pkgDir, name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ts.Name.IsExported() {
					continue
				}
				if _, isIface := ts.Type.(*ast.InterfaceType); !isIface {
					continue
				}
				if strings.HasSuffix(ts.Name.Name, "Contributor") {
					names = append(names, ts.Name.Name)
				}
			}
		}
	}
	slices.Sort(names)
	if slices.Contains(names, "SidebarRowStyleContributor") {
		t.Fatalf("SidebarRowStyleContributor must stay physically deleted, found in %v", names)
	}
	if len(names) > maxLegacyContributorInterfaces {
		t.Fatalf("legacy Go Contributor interface count regressed: got %d > ceiling %d (%v)", len(names), maxLegacyContributorInterfaces, names)
	}
}
