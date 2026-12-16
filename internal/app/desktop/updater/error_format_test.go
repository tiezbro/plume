// error_format_test.go 验证底层 OTA 网络、超时、代理、验签与权限错误能准确转译为友好本地化文案且绝不泄露内部 URL。
package updater

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"plume/internal/infra/locales"
	"plume/internal/infra/platform/ota"
)

type timeoutNetErr struct{}

func (timeoutNetErr) Error() string   { return "i/o timeout" }
func (timeoutNetErr) Timeout() bool   { return true }
func (timeoutNetErr) Temporary() bool { return true }

func TestFormatFriendlyUpdateErrorClassifiesAndHidesRawDetails(t *testing.T) {
	zh := locales.In("zh-Hans")
	en := locales.In("en")

	cases := []struct {
		name   string
		err    error
		wantZh string
		wantEn string
	}{
		{
			name:   "context deadline exceeded",
			err:    fmt.Errorf(`mygo: checking for updates: Get "https://github.com/wJiaaa/plume/releases/latest/download/update-darwin-arm64.json": %w`, context.DeadlineExceeded),
			wantZh: zh.UpdaterErrTimeout(),
			wantEn: en.UpdaterErrTimeout(),
		},
		{
			name:   "net timeout",
			err:    timeoutNetErr{},
			wantZh: zh.UpdaterErrTimeout(),
			wantEn: en.UpdaterErrTimeout(),
		},
		{
			name:   "dns or proxy error",
			err:    errors.New(`Get "https://github.com/wJiaaa/plume/releases/latest/download/update.json": proxyconnect tcp: dial tcp 127.0.0.1:7890: connect: connection refused`),
			wantZh: zh.UpdaterErrNetwork(),
			wantEn: en.UpdaterErrNetwork(),
		},
		{
			name:   "http 503",
			err:    errors.New("ota: manifest HTTP 503 Service Unavailable"),
			wantZh: zh.UpdaterErrServer(),
			wantEn: en.UpdaterErrServer(),
		},
		{
			name:   "http 404",
			err:    errors.New("ota: manifest HTTP 404 Not Found"),
			wantZh: zh.UpdaterErrNotFound(),
			wantEn: en.UpdaterErrNotFound(),
		},
		{
			name:   "invalid signature",
			err:    fmt.Errorf("verify failed: %w", ota.ErrInvalidSignature),
			wantZh: zh.UpdaterErrVerify(),
			wantEn: en.UpdaterErrVerify(),
		},
		{
			name:   "permission denied",
			err:    fmt.Errorf("replace bundle: %w", os.ErrPermission),
			wantZh: zh.UpdaterErrPermission(),
			wantEn: en.UpdaterErrPermission(),
		},
		{
			name:   "app translocation",
			err:    errors.New("cannot replace app on read-only /Volumes/Plume volume (App Translocation)"),
			wantZh: zh.UpdaterErrTranslocation(),
			wantEn: en.UpdaterErrTranslocation(),
		},
		{
			name:   "unknown generic error",
			err:    errors.New("unexpected opaque internal boom"),
			wantZh: zh.UpdaterErrGeneric(),
			wantEn: en.UpdaterErrGeneric(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotZh := FormatFriendlyUpdateError(zh, tc.err)
			if gotZh != tc.wantZh {
				t.Fatalf("zh mismatch:\n got: %q\nwant: %q", gotZh, tc.wantZh)
			}
			gotEn := FormatFriendlyUpdateError(en, tc.err)
			if gotEn != tc.wantEn {
				t.Fatalf("en mismatch:\n got: %q\nwant: %q", gotEn, tc.wantEn)
			}
			for _, leaked := range []string{"https://", "context deadline exceeded", "mygo:", "127.0.0.1", "opaque internal boom"} {
				if strings.Contains(gotZh, leaked) || strings.Contains(gotEn, leaked) {
					t.Fatalf("友好错误不应泄露原始底层文本 %q：zh=%q en=%q", leaked, gotZh, gotEn)
				}
			}
		})
	}
}
