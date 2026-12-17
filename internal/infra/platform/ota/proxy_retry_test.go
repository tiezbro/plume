// proxy_retry_test.go 验证基于 mygo/netproxy 的系统代理路由、回环直连与清单瞬时 503 重试行为。
package ota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestResolveSystemProxyDelegatesToNetproxy(t *testing.T) {
	if got, err := resolveSystemProxy(nil); err != nil || got != nil {
		t.Fatalf("nil 请求应安全返回直连，got=%v err=%v", got, err)
	}

	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	t.Setenv("NO_PROXY", "bypass.example.com")

	ghReq, err := http.NewRequest(http.MethodGet, "https://github.com/wJiaaa/plume/releases/latest/download/update-darwin-arm64.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	gotProxy, err := resolveSystemProxy(ghReq)
	if err != nil || gotProxy == nil || gotProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("GitHub HTTPS 请求应命中代理：got=%v err=%v", gotProxy, err)
	}

	loopReq, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:18080/update.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotLoop, err := resolveSystemProxy(loopReq); err != nil || gotLoop != nil {
		t.Fatalf("回环地址应绕过代理直连，got=%v err=%v", gotLoop, err)
	}

	bypassReq, err := http.NewRequest(http.MethodGet, "https://bypass.example.com/update.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotBypass, err := resolveSystemProxy(bypassReq); err != nil || gotBypass != nil {
		t.Fatalf("命中 NO_PROXY 应绕过代理，got=%v err=%v", gotBypass, err)
	}

	if defaultOTAProxyTransport.Proxy == nil {
		t.Fatal("defaultOTAProxyTransport 应配置系统代理函数")
	}
	if defaultOTADirectTransport.Proxy != nil {
		t.Fatal("defaultOTADirectTransport 应保持直连无代理")
	}
}

func TestFetchVerifiedManifestRetriesTransient503(t *testing.T) {
	pub, priv, _, _, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	srcDir := t.TempDir()
	distDir := t.TempDir()
	if err := WritePrivateKeyFile(srcDir+"/Plume", []byte("binary-v032")); err != nil {
		t.Fatal(err)
	}
	out, err := BuildReleaseArtifacts(ReleaseBuildOptions{
		Version:    "0.3.2",
		Channel:    ChannelStable,
		Platform:   runtime.GOOS,
		Arch:       runtime.GOARCH,
		SourcePath: srcDir,
		OutputDir:  distDir,
		BaseURL:    "https://github.com/wJiaaa/plume/releases/download/v0.3.2",
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("BuildReleaseArtifacts: %v", err)
	}
	rawManifest, err := os.ReadFile(out.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 1 {
			http.Error(w, "temporary gateway timeout", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(rawManifest)
	}))
	defer srv.Close()

	eng, err := NewEngine(EngineConfig{
		CurrentVersion: "0.3.1",
		CurrentAppPath: srcDir,
		ManifestURL:    srv.URL + "/update.json",
		PublicKey:      pub,
		WorkDir:        t.TempDir(),
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := eng.Check(context.Background())
	if err != nil {
		t.Fatalf("首次 503 后自动重试应成功，实际失败：%v", err)
	}
	if !res.Available || res.TargetVersion != "0.3.2" {
		t.Fatalf("检查结果异常：%+v", res)
	}
	if hits.Load() != 2 {
		t.Fatalf("期望精确发生 1 次失败 + 1 次重试，实际请求次数=%d", hits.Load())
	}
}
