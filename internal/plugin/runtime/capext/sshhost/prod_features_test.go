// prod_features_test.go 覆盖生产级 SSH 能力回归：跨平台 ~/.ssh/config 解析（含 Include/通配/否定）、
// 无密码私钥/加密私钥认证、KnownHost 域名归一与显式替换，以及 macOS 远端指标解析。
package sshhost

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestParseSSHConfigIncludeWildcardAndNegation(t *testing.T) {
	dir := t.TempDir()
	confD := filepath.Join(dir, "config.d")
	if err := os.MkdirAll(confD, 0o700); err != nil {
		t.Fatal(err)
	}
	subCfg := `
Host nas my-nas
  HostName 192.168.1.50
  Port 2222
  User admin
  IdentityFile ~/.ssh/id_nas
  ProxyJump jump-box
`
	if err := os.WriteFile(filepath.Join(confD, "nas.conf"), []byte(subCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	mainCfg := `
Include config.d/*.conf

Host prod-api
  HostName 10.0.1.8

Host * !nas
  User ops
  Port 2200
  IdentityFile ~/.ssh/id_default
`
	mainPath := filepath.Join(dir, "config")
	if err := os.WriteFile(mainPath, []byte(mainCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	hosts, err := ParseSSHConfigFile(mainPath, "fallback")
	if err != nil {
		t.Fatalf("ParseSSHConfigFile failed: %v", err)
	}
	byAlias := map[string]LocalConfigHost{}
	for _, h := range hosts {
		byAlias[h.Alias] = h
	}
	nas, ok := byAlias["nas"]
	if !ok {
		t.Fatalf("missing alias nas, got=%+v", hosts)
	}
	if nas.HostName != "192.168.1.50" || nas.Port != 2222 || nas.User != "admin" || nas.IdentityFile != "~/.ssh/id_nas" || nas.ProxyJump != "jump-box" {
		t.Fatalf("unexpected nas entry: %+v", nas)
	}
	prod, ok := byAlias["prod-api"]
	if !ok {
		t.Fatalf("missing alias prod-api, got=%+v", hosts)
	}
	if prod.HostName != "10.0.1.8" || prod.Port != 2200 || prod.User != "ops" || prod.IdentityFile != "~/.ssh/id_default" {
		t.Fatalf("wildcard merge failed for prod-api: %+v", prod)
	}
}

func TestStoreKeyAuthNoPasswordAndKnownHostCaseInsensitiveReplace(t *testing.T) {
	st, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// 私钥/自动认证允许无密码入库并加密保存口令与脱敏。
	pub, err := st.Upsert(HostInput{
		Name:       "NAS",
		Address:    "NAS.Local",
		Port:       22,
		User:       "root",
		AuthType:   AuthTypeKey,
		KeyPath:    "~/.ssh/id_ed25519",
		Passphrase: "super-secret-passphrase",
		ProxyJump:  "bastion",
	})
	if err != nil {
		t.Fatalf("Upsert key host failed: %v", err)
	}
	if pub.HasPassword || !pub.HasPassphrase || pub.AuthType != AuthTypeKey || pub.ProxyJump != "bastion" {
		t.Fatalf("unexpected public host: %+v", pub)
	}
	if got := st.RedactHostSecrets("err with super-secret-passphrase here"); strings.Contains(got, "super-secret-passphrase") {
		t.Fatalf("passphrase was not redacted: %q", got)
	}

	// KnownHosts 域名大小写归一与显式 Replace 覆盖。
	if err := st.TrustHostKeyIfAbsent("NAS.LOCAL:22", "ssh-ed25519", "SHA256:oldfp"); err != nil {
		t.Fatal(err)
	}
	if kh, ok := st.KnownHost("nas.local:22"); !ok || kh.Fingerprint != "SHA256:oldfp" {
		t.Fatalf("case-insensitive KnownHost lookup failed: ok=%v kh=%+v", ok, kh)
	}
	if err := st.TrustHostKeyIfAbsent("nas.local:22", "ssh-ed25519", "SHA256:newfp"); err == nil {
		t.Fatal("TrustHostKeyIfAbsent must reject mismatched fingerprint")
	}
	if err := st.TrustHostKey("nas.local:22", "ssh-ed25519", "SHA256:newfp"); err != nil {
		t.Fatalf("explicit TrustHostKey replace failed: %v", err)
	}
	if kh, ok := st.KnownHost("NAS.Local:22"); !ok || kh.Fingerprint != "SHA256:newfp" {
		t.Fatalf("replaced fingerprint not persisted: ok=%v kh=%+v", ok, kh)
	}
}

func TestBuildAuthMethodsWithEncryptedPrivateKey(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("my-key-pass"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_test")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := buildAuthMethods(Host{AuthType: AuthTypeKey, KeyPath: keyPath}); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("expected passphrase required error, got %v", err)
	}
	methods, cleanup, err := buildAuthMethods(Host{AuthType: AuthTypeKey, KeyPath: keyPath, Passphrase: "my-key-pass"})
	if err != nil {
		t.Fatalf("expected encrypted key auth success, got %v", err)
	}
	if cleanup != nil {
		cleanup()
	}
	if len(methods) == 0 {
		t.Fatal("expected non-empty ssh.AuthMethod slice")
	}
}

func TestParseMetricsOutputDarwinAndUnsupportedSuppression(t *testing.T) {
	raw := strings.Join([]string{
		"__DARWIN__",
		"CPU usage: 12.5% user, 7.5% sys, 80.0% idle",
		"17179869184",
		"Mach Virtual Memory Statistics: (page size of 16384 bytes)",
		"Pages free:                               100000.",
		"Pages speculative:                         20000.",
		"__DISK__",
		"/dev/disk3s1 488245288 200000000 288245288 41% /",
		"__NET_DARWIN__",
		"1048576 524288",
	}, "\n")
	now := time.Now()
	snap, _ := ParseMetricsOutput(raw, RawMetricsSample{}, false, now)
	if snap.CPUPercent < 19.9 || snap.CPUPercent > 20.1 {
		t.Fatalf("expected Darwin CPU ~20%%, got %.2f", snap.CPUPercent)
	}
	if snap.MemTotalBytes != 17179869184 || snap.MemUsedBytes == 0 || snap.DiskTotalBytes == 0 {
		t.Fatalf("unexpected Darwin mem/disk snapshot: %+v", snap)
	}
}
