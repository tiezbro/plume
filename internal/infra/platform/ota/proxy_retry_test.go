// proxy_retry_test.go 验证 macOS/Windows 系统代理解析、绕过规则、清单瞬时 503 重试与代理失败安全直连回落。
package ota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestParseDarwinAndWindowsSystemProxyAndBypass(t *testing.T) {
	scutilOut := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : internal.corp.example
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}`
	macCfg := parseDarwinScutilProxy(scutilOut)
	if macCfg.httpsProxy != "http://127.0.0.1:7890" || macCfg.socksProxy != "socks5://127.0.0.1:7891" {
		t.Fatalf("macOS scutil 代理解析异常：%+v", macCfg)
	}
	ghURL, _ := url.Parse("https://github.com/wJiaaa/plume/releases/latest/download/update-darwin-arm64.json")
	gotMac, err := pickSystemProxyURL(macCfg, ghURL)
	if err != nil || gotMac == nil || gotMac.String() != "http://127.0.0.1:7890" {
		t.Fatalf("GitHub HTTPS 请求应命中 macOS 系统代理：got=%v err=%v", gotMac, err)
	}
	bypassURL, _ := url.Parse("https://foo.local/manifest.json")
	if gotBypass, _ := pickSystemProxyURL(macCfg, bypassURL); gotBypass != nil {
		t.Fatalf("命中 ExceptionsList *.local 应绕过代理，got=%v", gotBypass)
	}

	winCfg := parseWindowsProxyServer("http=127.0.0.1:10809;https=127.0.0.1:10809;socks=127.0.0.1:10808", "<local>;*.lan;10.0.0.0/8")
	gotWin, err := pickSystemProxyURL(winCfg, ghURL)
	if err != nil || gotWin == nil || gotWin.String() != "http://127.0.0.1:10809" {
		t.Fatalf("Windows 分协议代理解析异常：got=%v err=%v", gotWin, err)
	}
	intranetURL, _ := url.Parse("https://intranet/update.json")
	if gotLocal, _ := pickSystemProxyURL(winCfg, intranetURL); gotLocal != nil {
		t.Fatalf("Windows <local> 规则应绕过无点内网主机，got=%v", gotLocal)
	}
	lanURL, _ := url.Parse("https://10.1.2.3/update.json")
	if gotCIDR, _ := pickSystemProxyURL(winCfg, lanURL); gotCIDR != nil {
		t.Fatalf("Windows CIDR 绕过规则未生效，got=%v", gotCIDR)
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
