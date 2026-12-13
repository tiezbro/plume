// cli_init_node.go 提供 plume-plugin init --runtime=node 的 TypeScript/Node + 隔离 HTML v2 脚手架生成模板。
package plugincli

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const samplePingSchemaJSON = `{"type":"object","additionalProperties":false,"properties":{"message":{"type":"string","description":"Optional message to echo back"}},"required":[]}`

func initNodeProject(absDir, pluginID, displayName, baseSlug string) error {
	distBytes := []byte(renderNodeDistEntry(pluginID))
	uiBytes := []byte(renderNodeUIHTML(pluginID, displayName))
	distSHA := bytesSHA256(distBytes)
	uiSHA := bytesSHA256(uiBytes)

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              pluginID,
		Version:         "0.1.0",
		DisplayName:     displayName,
		Description:     "Plume v2 Node + HTML plugin.",
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNode,
		Artifacts: map[string]pluginapi.Artifact{
			"any": {
				Path:   "dist/index.mjs",
				SHA256: distSHA,
				Size:   int64(len(distBytes)),
			},
		},
		UIAssets: []pluginapi.AssetDigest{
			{
				Path:   "ui/index.html",
				SHA256: uiSHA,
				Size:   int64(len(uiBytes)),
			},
		},
		Activation: pluginapi.ActivationSpec{
			Mode: pluginapi.ActivationOnDemand,
		},
		Tools: []pluginapi.ToolDef{{
			Name:        "ping",
			Title:       "Ping",
			Description: "Sample ping tool",
			ReadOnly:    true,
			InputSchema: json.RawMessage(samplePingSchemaJSON),
		}},
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSettingsRead, Reason: "Read plugin settings"},
			{Name: pluginapi.CapUIPublish, Reason: "Publish UI state updates"},
		},
		UISlots: []pluginapi.UISlotDecl{
			{Kind: pluginapi.UISlotPanel, ID: "main-panel", Title: displayName, Entry: "ui/index.html"},
			{Kind: pluginapi.UISlotSettings, ID: "settings", Title: "Settings", Entry: "ui/index.html"},
		},
	}
	if err := manifest.Validate(); err != nil {
		return fmt.Errorf("生成的 manifest.json 校验失败：%w", err)
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	manifestBytes = append(manifestBytes, '\n')

	buildMetaBytes, err := marshalBuildMeta(buildMetaFile{
		SDKVersion: DefaultSDKVersion,
		Runtime:    string(pluginapi.RuntimeNode),
		Target:     "any",
		Artifact:   "dist/index.mjs",
		SHA256:     distSHA,
		BuiltAt:    time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}

	files := map[string][]byte{
		"manifest.json":        manifestBytes,
		"package.json":         []byte(renderNodePackageJSON(baseSlug)),
		"src/index.ts":         []byte(renderNodeSourceTS(pluginID)),
		"dist/index.mjs":       distBytes,
		"dist/build.json":      buildMetaBytes,
		"ui/index.html":        uiBytes,
		"test/plugin.test.mjs": []byte(renderNodeTestMJS(pluginID)),
		"README.md":            []byte(renderNodeReadme(pluginID, displayName)),
	}
	return writeTemplateFiles(absDir, files)
}

func writeTemplateFiles(absDir string, files map[string][]byte) error {
	for rel, content := range files {
		full := filepath.Join(absDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return err
		}
		if err := writeFileAtomic(full, content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func renderNodePackageJSON(baseSlug string) string {
	return fmt.Sprintf(`{
  "name": %q,
  "version": "0.1.0",
  "private": true,
  "type": "module",
  "engines": {
    "node": ">=22.0.0"
  },
  "scripts": {
    "build": "esbuild src/index.ts --bundle --format=esm --platform=node --target=node22 --outfile=dist/index.mjs",
    "test": "node --test test/plugin.test.mjs"
  },
  "dependencies": {
    "@plumeai/plugin-sdk": "^2.0.0"
  },
  "devDependencies": {
    "esbuild": "^0.24.0",
    "typescript": "^5.7.0"
  }
}
`, baseSlug)
}

func renderNodeSourceTS(pluginID string) string {
	// 零依赖脚手架的源码与初始产物共用协议实现，首次 build 即可编译，避免两份入口行为漂移。
	return renderNodeDistEntry(pluginID)
}

func renderNodeDistEntry(pluginID string) string {
	return fmt.Sprintf(`import process from "node:process";
import readline from "node:readline";
import { pathToFileURL } from "node:url";

export const PLUGIN_ID = %q;
export const PLUGIN_VERSION = "0.1.0";

function okFrame(id, body) {
  return { v: 2, kind: "response", id, ok: true, body };
}

function errFrame(id, code, message) {
  return { v: 2, kind: "response", id, ok: false, error: { code, message, retryable: false } };
}

export async function handleRequest(env) {
  const { id, op, body = {} } = env;
  switch (op) {
    case "hello":
      if (body.pluginId !== PLUGIN_ID || body.pluginVersion !== PLUGIN_VERSION) {
        return errFrame(id, "incompatible", "plugin identity mismatch");
      }
      if (!body.api || body.api.major !== 2 || body.api.minMinor > 0) {
        return errFrame(id, "incompatible", "unsupported api version range");
      }
      return okFrame(id, {
        pluginId: PLUGIN_ID,
        pluginVersion: PLUGIN_VERSION,
        manifestSha256: body.manifestSha256,
        selected: { major: 2, minor: 0 },
        nonce: body.nonce,
        concurrency: 4,
        features: ["channels-v2"],
      });
    case "ping":
    case "ui.mount":
    case "shutdown":
      return okFrame(id, {});
    case "tool.call": {
      if (body.tool !== "ping") return errFrame(id, "not_found", "unknown tool");
      const input = body.input && typeof body.input === "object" && !Array.isArray(body.input) ? body.input : null;
      if (!input || (input.message !== undefined && typeof input.message !== "string")) {
        return errFrame(id, "invalid_argument", "message must be a string");
      }
      const reply = "pong:" + (input.message ?? "");
      return okFrame(id, { content: reply, output: { reply } });
    }
    case "ui.rpc":
      if (body.method !== "ping") return errFrame(id, "not_found", "unknown ui.rpc method");
      return okFrame(id, {
        result: { ok: true, pluginId: PLUGIN_ID, version: PLUGIN_VERSION, echo: body.args ?? null },
      });
    default:
      return errFrame(id, "unsupported", "unsupported op: " + String(op));
  }
}

export function runStdio() {
  console.log = (...args) => console.error(...args);
  const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  rl.on("line", async (line) => {
    if (!line) return;
    let env;
    try { env = JSON.parse(line); } catch { process.stderr.write("invalid json frame\n"); return; }
    if (!env || env.kind !== "request") return;
    const resp = await handleRequest(env);
    process.stdout.write(JSON.stringify(resp) + "\n");
    if (env.op === "shutdown") rl.close();
  });
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  runStdio();
}
`, pluginID)
}

func renderNodeUIHTML(pluginID, displayName string) string {
	safeTitle := html.EscapeString(displayName)
	safeID := html.EscapeString(pluginID)
	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>%s</title>
  <style>
    :root { color-scheme: light dark; }
    body { margin: 0; padding: 16px; background: var(--plume-bg, #fff); color: var(--plume-ink, #18181b); font-family: var(--plume-font-sans, system-ui, sans-serif); font-size: 13px; }
    .card { background: var(--plume-card, #f8fafc); border: 1px solid var(--plume-line, #e4e4e7); border-radius: var(--plume-radius, 8px); padding: 14px; }
    .muted { color: var(--plume-ink-muted, #71717a); font-family: var(--plume-font-mono, ui-monospace, monospace); font-size: 12px; }
    button { margin-top: 10px; background: var(--plume-accent, #2563eb); color: #fff; border: none; border-radius: 6px; padding: 6px 12px; cursor: pointer; }
    pre { margin: 10px 0 0; padding: 10px; background: var(--plume-bg, #fff); border: 1px solid var(--plume-line, #e4e4e7); border-radius: 6px; font-family: var(--plume-font-mono, ui-monospace, monospace); font-size: 12px; overflow-x: auto; }
  </style>
</head>
<body>
  <div class="card">
    <strong>%s</strong>
    <div class="muted">%s</div>
    <button id="ping-btn" type="button">Ping 后端</button>
    <pre id="output">就绪</pre>
  </div>
  <script>
    const out = document.getElementById("output");
    document.getElementById("ping-btn").addEventListener("click", async () => {
      if (!window.plume || !window.plume.remote) {
        out.textContent = "请在 Plume 插件视图中打开以使用 window.plume.remote.call";
        return;
      }
      try {
        const res = await window.plume.remote.call("ping", { from: "ui", at: Date.now() });
        out.textContent = JSON.stringify(res, null, 2);
        if (window.plume.notify) await window.plume.notify({ message: "后端响应成功", level: "success" });
      } catch (err) {
        out.textContent = String(err);
      }
    });
  </script>
</body>
</html>
`, safeTitle, safeTitle, safeID)
}

func renderNodeTestMJS(pluginID string) string {
	return fmt.Sprintf(`import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { PLUGIN_ID, PLUGIN_VERSION, handleRequest } from "../dist/index.mjs";

test("manifest declares v2 node runtime", () => {
  const manifest = JSON.parse(readFileSync(new URL("../manifest.json", import.meta.url), "utf8"));
  assert.equal(manifest.manifestVersion, 2);
  assert.equal(manifest.id, %q);
  assert.equal(manifest.runtime, "node");
});

test("hello, ping tool and ui.rpc follow Plume v2 wire protocol", async () => {
  const hello = await handleRequest({
    v: 2, kind: "request", id: "h:1", op: "hello",
    body: { pluginId: PLUGIN_ID, pluginVersion: PLUGIN_VERSION, manifestSha256: "a".repeat(64), api: { major: 2, minMinor: 0, maxMinor: 0 }, nonce: "0".repeat(32) },
  });
  assert.equal(hello.ok, true);
  assert.deepEqual(hello.body.selected, { major: 2, minor: 0 });

  const toolResp = await handleRequest({
    v: 2, kind: "request", id: "h:2", op: "tool.call",
    body: { callId: "c:1", tool: "ping", input: { message: "plume" } },
  });
  assert.equal(toolResp.ok, true);
  assert.equal(toolResp.body.content, "pong:plume");

  const rpcResp = await handleRequest({
    v: 2, kind: "request", id: "h:3", op: "ui.rpc",
    body: { surfaceId: "s:1", method: "ping", args: { ok: 1 } },
  });
  assert.equal(rpcResp.ok, true);
  assert.equal(rpcResp.body.result.ok, true);
});
`, pluginID)
}

func renderNodeReadme(pluginID, displayName string) string {
	return fmt.Sprintf("# %s\n\nPlume v2 Node + HTML 插件（ID：%s）。\n\n## 开发与验证\n\n```bash\nplume-plugin test .\nplume-plugin build .\nplume-plugin check .\nplume-plugin dev --once .\n```\n", displayName, pluginID)
}
