// workspace_fileuri_test.go 验证 DecodeFileURI 与 ExpandAndAbs 对 POSIX 及 Windows file:// URI 的解码与边界防护。
package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDecodeFileURIForOS(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		goos string
		want string
	}{
		{
			name: "posix_basic",
			raw:  "file:///tmp/project/main.go",
			goos: "darwin",
			want: "/tmp/project/main.go",
		},
		{
			name: "posix_percent_encoded_space",
			raw:  "file:///tmp/my%20project/hello%20world.txt",
			goos: "linux",
			want: "/tmp/my project/hello world.txt",
		},
		{
			name: "posix_localhost",
			raw:  "file://localhost/var/data/file.go",
			goos: "darwin",
			want: "/var/data/file.go",
		},
		{
			name: "posix_remote_host_untouched",
			raw:  "file://remote-host/etc/passwd",
			goos: "linux",
			want: "file://remote-host/etc/passwd",
		},
		{
			name: "windows_triple_slash_drive",
			raw:  "file:///C:/Users/demo/my%20repo/main.go",
			goos: "windows",
			want: `C:\Users\demo\my repo\main.go`,
		},
		{
			name: "windows_encoded_colon_drive",
			raw:  "file:///d%3A/work/app.go",
			goos: "windows",
			want: `d:\work\app.go`,
		},
		{
			name: "windows_double_slash_drive",
			raw:  "file://c:/work/app.go",
			goos: "windows",
			want: `C:\work\app.go`,
		},
		{
			name: "windows_unc_share",
			raw:  "file://fileserver/share/dir/a.txt",
			goos: "windows",
			want: `\\fileserver\share\dir\a.txt`,
		},
		{
			name: "non_file_uri_untouched",
			raw:  "https://example.com/a.go",
			goos: "darwin",
			want: "https://example.com/a.go",
		},
		{
			name: "nul_byte_rejected",
			raw:  "file:///tmp/evil%00.go",
			goos: "darwin",
			want: "file:///tmp/evil%00.go",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeFileURIForOS(tc.raw, tc.goos); got != tc.want {
				t.Fatalf("decodeFileURIForOS(%q, %q) = %q, want %q", tc.raw, tc.goos, got, tc.want)
			}
		})
	}
}

func TestExpandAndAbsDecodesFileURI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(target, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := Canonical(target)
	slash := filepath.ToSlash(target)
	var uri string
	if runtime.GOOS == "windows" {
		uri = "file:///" + strings.ReplaceAll(slash, " ", "%20")
	} else {
		uri = "file://" + strings.ReplaceAll(slash, " ", "%20")
	}
	got := ExpandAndAbs(dir, uri)
	if got != want {
		t.Fatalf("ExpandAndAbs(%q) = %q, want %q", uri, got, want)
	}
}
