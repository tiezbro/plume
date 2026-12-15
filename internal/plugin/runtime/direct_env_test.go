// direct_env_test.go 验证 Windows 直跑基础环境合并注册表最新 PATH 与 API Key 并保留安静变量与大小写去重。
package pluginruntime

import (
	"strings"
	"testing"
)

func TestMergeWindowsDirectBaseEnv(t *testing.T) {
	cmdEnv := []string{
		"PATH=C:\\OldBin;C:\\Plume\\rg",
		"TERM=dumb",
		"NO_COLOR=1",
		"OPENAI_API_KEY=stale-key",
		"EXISTING_ONLY=keep",
	}
	freshEnv := []string{
		"Path=C:\\Users\\demo\\AppData\\Roaming\\npm;C:\\OldBin\\;C:\\Tools",
		"openai_api_key=fresh-registry-key",
		"NEW_REG_TOKEN=reg-val",
	}

	merged := mergeWindowsDirectBaseEnv(cmdEnv, freshEnv)
	kv := make(map[string]string, len(merged))
	seenUpper := make(map[string]int, len(merged))
	for _, entry := range merged {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("invalid env entry %q", entry)
		}
		upper := strings.ToUpper(k)
		seenUpper[upper]++
		if seenUpper[upper] > 1 {
			t.Fatalf("duplicate case-insensitive env key %q in %v", k, merged)
		}
		kv[upper] = v
	}

	wantPath := `C:\Users\demo\AppData\Roaming\npm;C:\OldBin\;C:\Tools;C:\Plume\rg`
	if kv["PATH"] != wantPath {
		t.Fatalf("merged Windows PATH = %q, want %q", kv["PATH"], wantPath)
	}
	if kv["OPENAI_API_KEY"] != "fresh-registry-key" {
		t.Fatalf("expected registry API key override, got %q", kv["OPENAI_API_KEY"])
	}
	if kv["NEW_REG_TOKEN"] != "reg-val" || kv["TERM"] != "dumb" || kv["NO_COLOR"] != "1" || kv["EXISTING_ONLY"] != "keep" {
		t.Fatalf("unexpected merged env values: %v", kv)
	}

	// freshEnv 为空时直接保留原 cmdEnv。
	if got := mergeWindowsDirectBaseEnv(cmdEnv, nil); len(got) != len(cmdEnv) {
		t.Fatalf("empty freshEnv should return cmdEnv unchanged, got %v", got)
	}
}
