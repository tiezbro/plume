// store_xlsx_test.go 验证租约匹配、Vault 加密/损坏隔离/兼容/零密码出线与 .xlsx 安全解析及受控导入。
package sshhost

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"plume/internal/infra/storage/vault"
)

func TestLeaseValidationAndMatching(t *testing.T) {
	l1 := Lease{PluginID: " plume.ssh ", InstanceGen: 1}
	if !l1.Valid() || l1.Normalized().PluginID != "plume.ssh" {
		t.Fatalf("Lease.Normalized 异常: %+v", l1.Normalized())
	}
	if (Lease{}).Valid() || (Lease{PluginID: "   "}).Valid() {
		t.Fatal("空 PluginID 租约必须返回 Valid()=false")
	}
	if !l1.Matches(Lease{PluginID: "plume.ssh", InstanceGen: 1}) {
		t.Fatal("同 PluginID 且同 InstanceGen 应匹配")
	}
	if l1.Matches(Lease{PluginID: "plume.ssh", InstanceGen: 2}) {
		t.Fatal("不同 InstanceGen 不应匹配")
	}
	if l1.Matches(Lease{PluginID: "plume.ssh", InstanceGen: 0}) {
		t.Fatal("任一方 InstanceGen > 0 时与 0 不应匹配")
	}
	if (Lease{PluginID: "plume.ssh", InstanceGen: 0}).Matches(l1) {
		t.Fatal("0 与非零 InstanceGen 不应匹配")
	}
	if !(Lease{PluginID: "plume.ssh"}).Matches(Lease{PluginID: "plume.ssh"}) {
		t.Fatal("双方 InstanceGen 均为 0 且同 PluginID 时应匹配")
	}
	if l1.Matches(Lease{PluginID: "plume.other", InstanceGen: 1}) {
		t.Fatal("不同 PluginID 不应匹配")
	}
}

func TestStoreEncryptedCRUDCorruptQuarantineAndSecretIsolation(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	st, err := openStoreWithClock(dir, func() time.Time { return now })
	if err != nil {
		t.Fatalf("OpenStore 失败: %v", err)
	}

	h1, err := st.Upsert(HostInput{
		Name:     "alpha",
		Group:    "prod",
		Address:  "198.51.100.1",
		Port:     22,
		User:     "ops",
		Password: "super-secret-password-1",
		Tags:     []string{"web,prod"},
	})
	if err != nil {
		t.Fatalf("Upsert h1 失败: %v", err)
	}
	h2, err := st.Upsert(HostInput{
		Name:     "beta",
		Group:    "prod",
		Address:  "198.51.100.2",
		Port:     2222,
		User:     "root",
		Password: "super-secret-password-2",
		Favorite: true,
	})
	if err != nil {
		t.Fatalf("Upsert h2 失败: %v", err)
	}
	if err := st.TouchConnected(h1.ID); err != nil {
		t.Fatalf("TouchConnected 失败: %v", err)
	}

	// 1. 磁盘密文与既有 vault.PluginSecrets("plume.ssh") 100% 兼容且不含明文密码。
	rawVault, err := os.ReadFile(filepath.Join(dir, hostsVaultFilename))
	if err != nil {
		t.Fatalf("读取 ssh-hosts.vault 失败: %v", err)
	}
	if strings.Contains(string(rawVault), "super-secret-password") {
		t.Fatal("主机库密文文件绝不得包含明文密码")
	}
	plain, ok, uerr := vault.New(dir).PluginSecrets("plume.ssh").Unseal(strings.TrimSpace(string(rawVault)))
	if uerr != nil || !ok || !strings.Contains(plain, "alpha") {
		t.Fatalf("应与 vault.PluginSecrets(\"plume.ssh\") 兼容解密: ok=%v err=%v", ok, uerr)
	}

	// 2. PublicHost 序列化结果绝不含密码字段或明文密码。
	pubJSON, _ := json.Marshal(st.ListPublic("", ""))
	if strings.Contains(string(pubJSON), "super-secret-password") || strings.Contains(string(pubJSON), `"password"`) {
		t.Fatalf("PublicHost 序列化不得泄露密码: %s", pubJSON)
	}

	// 3. 排序：收藏优先。
	list := st.ListPublic("", "")
	if len(list) != 2 || list[0].ID != h2.ID || list[1].ID != h1.ID {
		t.Fatalf("收藏应排在首位: %+v", list)
	}
	if groups := st.Groups(); len(groups) != 1 || groups[0] != "prod" {
		t.Fatalf("Groups 异常: %+v", groups)
	}
	if _, err := st.ToggleFavorite(h1.ID); err != nil {
		t.Fatalf("ToggleFavorite 失败: %v", err)
	}

	// 4. 编辑留空密码保留原密码。
	if _, err := st.Upsert(HostInput{
		ID:      h1.ID,
		Name:    "alpha-renamed",
		Group:   "prod",
		Address: "198.51.100.1",
		Port:    22,
		User:    "ops",
	}); err != nil {
		t.Fatalf("留空密码更新失败: %v", err)
	}
	sec, found := st.getSecretHost(h1.ID)
	if !found || sec.Password != "super-secret-password-1" {
		t.Fatalf("留空密码应保留原密码: found=%v pwd=%q", found, sec.Password)
	}

	// 5. RedactHostSecrets 按长度降序单遍脱敏且不破坏 [REDACTED]。
	if _, err := st.Upsert(HostInput{
		Name: "short-red", Address: "198.51.100.3", Port: 22, User: "ops", Password: "RED",
	}); err != nil {
		t.Fatal(err)
	}
	redacted := st.RedactHostSecrets("p1=super-secret-password-1 p2=super-secret-password-2 k=RED ok")
	if strings.Contains(redacted, "super-secret-password") || strings.Contains(redacted, "k=RED") {
		t.Fatalf("RedactHostSecrets 存在明文泄露: %q", redacted)
	}
	if strings.Count(redacted, "[REDACTED]") != 3 {
		t.Fatalf("RedactHostSecrets 占位符数量异常: %q", redacted)
	}

	// 6. 损坏密文改名 .bad-<ts> 隔离并重开空库。
	if err := os.WriteFile(filepath.Join(dir, hostsVaultFilename), []byte("corrupted-ciphertext\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := openStoreWithClock(dir, func() time.Time { return now.Add(time.Minute) })
	if err != nil {
		t.Fatalf("损坏密文应隔离并重开空库: %v", err)
	}
	badPath := reopened.RecoveredFrom()
	if !strings.Contains(badPath, hostsVaultFilename+".bad-") {
		t.Fatalf("期望生成 .bad-<ts> 备份，got=%q", badPath)
	}
	if _, err := os.Stat(badPath); err != nil {
		t.Fatalf("隔离备份应存在: %v", err)
	}
	if len(reopened.ListPublic("", "")) != 0 {
		t.Fatalf("隔离重开后应为空库")
	}
}

func TestStoreKeyUnreadablePreservesVaultAndKeyInvalidQuarantines(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0000 权限测试仅在非 root Unix 上执行")
	}
	dir := t.TempDir()
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(HostInput{Name: "keep", Address: "198.51.100.7", Port: 22, User: "ops", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	vaultPath := filepath.Join(dir, hostsVaultFilename)
	keyPath := filepath.Join(dir, "vault.key")
	origVault, err := os.ReadFile(vaultPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(keyPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(keyPath, 0o600) })

	if _, err := OpenStore(dir); !errors.Is(err, vault.ErrKeyUnreadable) {
		t.Fatalf("临时不可读必须返回 vault.ErrKeyUnreadable，got=%v", err)
	}
	afterVault, err := os.ReadFile(vaultPath)
	if err != nil || !bytes.Equal(origVault, afterVault) {
		t.Fatalf("ErrKeyUnreadable 不得破坏原主机库文件")
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("short-bad-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := OpenStore(dir)
	if err != nil || !strings.Contains(rec.RecoveredFrom(), ".bad-") {
		t.Fatalf("ErrKeyInvalid 应触发 .bad-<ts> 隔离重开空库: rec=%v err=%v", rec, err)
	}
}

func TestXLSXTemplatePublicPreviewFormulaZipBombAndAuthorizedImport(t *testing.T) {
	dir := t.TempDir()
	svc, err := NewService(ServiceOptions{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	lease := Lease{PluginID: PluginID, InstanceGen: 1}
	authDir := t.TempDir()
	otherDir := t.TempDir()

	// 未授权目录导出模板必须被拒。
	if _, err := svc.ExportTemplateToAuthorizedDir(lease, otherDir, "tpl.xlsx"); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf("未授权目录导出模板应返回 ErrPathNotAuthorized，got=%v", err)
	}
	if err := svc.AuthorizeLocalDir(lease.PluginID, authDir); err != nil {
		t.Fatal(err)
	}
	tplPath, err := svc.ExportTemplateToAuthorizedDir(lease, authDir, "ssh-template.xlsx")
	if err != nil {
		t.Fatalf("授权目录导出模板失败: %v", err)
	}
	pubPrev, err := svc.PreviewXLSXFromFile(lease, tplPath)
	if err != nil || len(pubPrev.Rows) != 1 || !pubPrev.Rows[0].HasPassword || !pubPrev.Rows[0].Selectable {
		t.Fatalf("脱敏预览异常: %+v err=%v", pubPrev, err)
	}
	pubRaw, _ := json.Marshal(pubPrev)
	if strings.Contains(string(pubRaw), "replace-me") || strings.Contains(string(pubRaw), `"password"`) {
		t.Fatalf("PublicImportPreview 绝不得包含明文密码: %s", pubRaw)
	}

	// 未授权文件导入必须严格返回 ErrPathNotAuthorized。
	unauthXLSX := filepath.Join(otherDir, "unauth.xlsx")
	rawRows, err := BuildXLSXBytes([][]string{
		{"名称", "主机地址", "端口", "用户名", "密码", "分组", "标签", "备注"},
		{"n1", "198.51.100.11", "22", "ops", "secret-pw", "g1", "web", ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unauthXLSX, rawRows, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportXLSXFromFile(lease, unauthXLSX, nil); !errors.Is(err, ErrPathNotAuthorized) {
		t.Fatalf("未授权 .xlsx 导入必须返回 ErrPathNotAuthorized，got=%v", err)
	}

	// 公式注入与密码列风险检测 + ZIP Bomb 防护。
	mixedPath := filepath.Join(authDir, "mixed.xlsx")
	mixedBytes, err := BuildXLSXBytes([][]string{
		{"名称", "主机地址", "端口", "用户名", "密码", "分组", "标签", "备注"},
		{"safe-1", "198.51.100.21", "22", "ops", "good-pass-1", "prod", "web", "ok"},
		{" =CMD|calc", "198.51.100.22", "22", "ops", "good-pass-2", "prod", "", ""},
		{"pwd-risk", "198.51.100.23", "22", "ops", "=secret-formula-pwd", "prod", "", ""},
		{"\ttab-risk", "198.51.100.24", "22", "ops", "good-pass-4", "prod", "", ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mixedPath, mixedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	mixedPrev, err := svc.PreviewXLSXFromFile(lease, mixedPath)
	if err != nil || mixedPrev.ValidCount != 1 || mixedPrev.FormulaCount != 3 {
		t.Fatalf("公式注入拦截计数异常: %+v err=%v", mixedPrev, err)
	}
	mixedRaw, _ := json.Marshal(mixedPrev)
	if strings.Contains(string(mixedRaw), "good-pass") || strings.Contains(string(mixedRaw), "secret-formula-pwd") {
		t.Fatalf("脱敏预览不得泄露密码或公式密码原文: %s", mixedRaw)
	}

	// 即便传入包含公式行号的选择集，ImportXLSXFromFile 仍只落盘合法非公式行。
	commitRes, err := svc.ImportXLSXFromFile(lease, mixedPath, []int{2, 3, 4, 5})
	if err != nil || commitRes.Imported != 1 || commitRes.Skipped != 3 {
		t.Fatalf("ImportXLSXFromFile 期望导入 1 跳过 3: res=%+v err=%v", commitRes, err)
	}

	// 结构化行导入：合法行（含无密码 auto/key/agent）入库且保留 AuthType/KeyPath/Passphrase/ProxyJump，重复、显式 password 缺密码与公式行跳过。
	structRes, err := svc.ImportStructuredRows(lease, []HostInput{
		{Name: "struct-ok", Address: "198.51.100.31", Port: 22, User: "ops", Password: "pw1"},
		{Name: "struct-dup", Address: "198.51.100.31", Port: 22, User: "ops", Password: "pw2"},
		{Name: "=evil", Address: "198.51.100.32", Port: 22, User: "ops", Password: "pw3"},
		{Name: "cfg-auto", Address: "198.51.100.33", Port: 2222, User: "ubuntu", AuthType: AuthTypeAuto, KeyPath: "~/.ssh/id_ed25519", Passphrase: "pph", ProxyJump: "bastion", Group: "SSH Config"},
		{Name: "cfg-key", Address: "198.51.100.34", Port: 22, User: "root", AuthType: AuthTypeKey, KeyPath: "~/.ssh/prod.pem"},
		{Name: "cfg-agent", Address: "198.51.100.35", Port: 22, User: "deploy", AuthType: AuthTypeAgent},
		{Name: "pwd-missing", Address: "198.51.100.36", Port: 22, User: "ops", AuthType: AuthTypePassword},
		{Name: "key-formula", Address: "198.51.100.37", Port: 22, User: "ops", AuthType: AuthTypeKey, KeyPath: "=cmd|calc"},
		{Name: "jump-formula", Address: "198.51.100.38", Port: 22, User: "ops", AuthType: AuthTypeAuto, ProxyJump: "@evil"},
	})
	if err != nil || structRes.Imported != 4 || structRes.Skipped != 5 {
		t.Fatalf("ImportStructuredRows 异常: res=%+v err=%v", structRes, err)
	}
	autoHost, foundAuto := svc.Store().findSecretHostByNameOrID("cfg-auto")
	if !foundAuto || autoHost.AuthType != AuthTypeAuto || autoHost.KeyPath != "~/.ssh/id_ed25519" || autoHost.Passphrase != "pph" || autoHost.ProxyJump != "bastion" {
		t.Fatalf("无密码 ssh config 主机字段未完整落库: found=%v host=%+v", foundAuto, autoHost)
	}

	// ZIP Bomb（> 16 MiB）拦截验证。
	bombPath := filepath.Join(authDir, "bomb.xlsx")
	var bombBuf bytes.Buffer
	zw := zip.NewWriter(&bombBuf)
	w, err := zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`<worksheet><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>`))
	chunk := bytes.Repeat([]byte("A"), 1024*1024)
	for i := 0; i < 17; i++ {
		_, _ = w.Write(chunk)
	}
	_, _ = w.Write([]byte(`</t></is></c></row></sheetData></worksheet>`))
	_ = zw.Close()
	if err := os.WriteFile(bombPath, bombBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PreviewXLSXFromFile(lease, bombPath); !errors.Is(err, ErrXLSXLimitExceeded) {
		t.Fatalf("ZIP Bomb 必须返回 ErrXLSXLimitExceeded，got=%v", err)
	}
}
