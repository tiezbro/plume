package pluginsdk_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestAppearanceClientAndPublishDocumentForSurface(t *testing.T) {
	srv := pluginsdk.New(pluginapi.Identity{ID: "com.example.skin", Version: "1.0.0", API: pluginapi.V2_5Range})
	if srv.Identity().API != pluginapi.V2_5Range {
		t.Fatalf("expected explicit SDK API range V2_5Range, got %+v", srv.Identity().API)
	}

	if err := srv.Tool("apply_demo", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		st, err := run.Host.Appearance().ApplyOverride(ctx, pluginapi.AppearanceOverrideRequest{
			Skin: pluginapi.AppearanceResolvedSkin{
				ID:   "demo-dark",
				Name: "Demo Dark",
				Base: "dark",
				Colors: map[string]string{
					"root": "#111318",
				},
			},
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		if st.Source != "runtime" || st.ActiveSkin == nil || st.ActiveSkin.ID != "demo-dark" {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "unexpected appearance state")
		}
		if _, err := run.Host.Appearance().SetGrain(ctx, pluginapi.AppearanceGrainRequest{Grain: "subtle"}); err != nil {
			return pluginapi.ToolResult{}, err
		}
		if _, err := run.Host.Appearance().SetSystemTheme(ctx, pluginapi.AppearanceSystemThemeRequest{
			ThemeSource:  "dark",
			GestureToken: "gt:test-1",
		}); err != nil {
			return pluginapi.ToolResult{}, err
		}

		// 验证 PublishDocumentForSurface 可定向发布 > 64 KiB 但 <= 128 KiB 的 SlotModal 文档。
		modalDoc := uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotModal,
			ID:            "skin-modal",
			Title:         "Skin Studio",
		}
		for range 40 {
			modalDoc.Nodes = append(modalDoc.Nodes, uischema.Node{
				Kind: uischema.NodeText,
				Text: strings.Repeat("m", 1800),
			})
		}
		if err := run.Host.PublishDocumentForSurface(ctx, "skin-modal", "skin-modal", 1, modalDoc); err != nil {
			return pluginapi.ToolResult{}, err
		}

		// 同体积的 SlotSidebarFooter（超过 64 KiB）必须被拒载。
		footerDoc := modalDoc
		footerDoc.Slot = uischema.SlotSidebarFooter
		if err := run.Host.PublishDocumentForSurface(ctx, "skin-quick", "skin-quick", 1, footerDoc); err == nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "oversized footer doc should fail")
		}
		return pluginapi.ToolResult{Content: "ok"}, nil
	}); err != nil {
		t.Fatalf("register tool: %v", err)
	}

	h := plugintest.New(t, srv, plugintest.WithCapabilities(
		pluginapi.CapAppearanceRead,
		pluginapi.CapAppearanceWrite,
		pluginapi.CapUIPublish,
	))
	res, err := h.CallTool("apply_demo", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool failed: %v", err)
	}
	if res.Result.Content != "ok" {
		t.Fatalf("unexpected tool content: %q", res.Result.Content)
	}
	pubs := h.PublishedUIs()
	if len(pubs) != 1 || pubs[0].SurfaceID != "skin-modal" || pubs[0].SlotID != "skin-modal" || len(pubs[0].Document) <= uischema.MaxDocumentBytes {
		t.Fatalf("unexpected published modal snapshot: %+v", pubs)
	}
}
