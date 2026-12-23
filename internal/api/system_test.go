package api

import "testing"

func TestCompareVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.1", "1.0.0", 1},
		{"1.0", "1.0.0", 0}, // 缺段补 0
		{"2.0", "1.9.9", 1}, // 逐段比较，不做数值拼接
		{"1.10.0", "1.9.0", 1},
		{"0.9", "1.0", -1},
		{"", "0.0.1", -1}, // 全按 0 处理
	}
	for _, c := range cases {
		if got := compareVersion(c.a, c.b); got != c.want {
			t.Fatalf("compareVersion(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPickUpdateAsset(t *testing.T) {
	assets := []ghAsset{
		{Name: "workbuddy-desktop-1.1.0-linux-amd64.AppImage"},
		{Name: "workbuddy-desktop-1.1.0-darwin-arm64.dmg"},
		{Name: "workbuddy-desktop-1.1.0-darwin-amd64.dmg"},
		{Name: "workbuddy-desktop-1.1.0-windows-installer.exe"},
		{Name: "source-code.zip"},
	}
	if got := pickUpdateAsset(assets, "darwin", "arm64"); got == nil || got.Name != assets[1].Name {
		t.Fatalf("darwin/arm64 应精确匹配: %+v", got)
	}
	if got := pickUpdateAsset(assets, "windows", "amd64"); got == nil || got.Name != assets[3].Name {
		t.Fatalf("windows 应匹配安装包: %+v", got)
	}
	if got := pickUpdateAsset(assets, "linux", "amd64"); got == nil || got.Name != assets[0].Name {
		t.Fatalf("linux 应匹配 AppImage: %+v", got)
	}
	if got := pickUpdateAsset(assets, "freebsd", "amd64"); got != nil {
		t.Fatalf("未知平台不应匹配: %+v", got)
	}
}

func TestParseReleaseDownload(t *testing.T) {
	tag, name, ok := parseReleaseDownload("https://github.com/" + updateRepo + "/releases/download/v1.0.23/Muxoo-Bot-v1.0.23-windows-amd64.exe")
	if !ok || tag != "v1.0.23" || name != "Muxoo-Bot-v1.0.23-windows-amd64.exe" {
		t.Fatalf("解析 Release 直链失败: tag=%q name=%q ok=%v", tag, name, ok)
	}
	for _, bad := range []string{
		"https://github.com/other/repo/releases/download/v1/a.exe",
		"https://example.com/" + updateRepo + "/releases/download/v1/a.exe",
		"https://github.com/" + updateRepo + "/releases/download/v1",
		"://bad",
	} {
		if _, _, ok := parseReleaseDownload(bad); ok {
			t.Fatalf("应拒绝非更新通道地址: %s", bad)
		}
	}
}

func TestParseChecksumText(t *testing.T) {
	const file = "Muxoo-Bot-v1.0.23-windows-amd64.exe"
	h := "2fa98134616460afabe675da8680594cb55bb123939b7d976e002f2bb07ae509"
	for _, body := range []string{
		h + "  " + file + "\n",
		"sha256 " + h + "  " + file + "\n",
		"deadbeef  other.exe\n" + h + "  " + file + "\n",
	} {
		got, ok := parseChecksumText(body, file)
		if !ok || got != h {
			t.Fatalf("解析校验清单失败: ok=%v got=%q", ok, got)
		}
	}
	if _, ok := parseChecksumText("deadbeef  other.exe\n", file); ok {
		t.Fatal("文件名不匹配时不应命中")
	}
}
