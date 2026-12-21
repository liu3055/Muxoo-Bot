package core

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 回归背景：WorkBuddy 5.13.1+ 把登录位从
//
//	%LOCALAPPDATA%\CodeBuddyExtension\Data\Public\auth\workbuddy-desktop.info
//
// 迁移到了
//
//	~\.workbuddy\auth\workbuddy-desktop.info（旧位置只剩 .migrated 标记）
//
// 旧实现仍读写旧路径：切换时写入的凭证官方根本不读，预检读到的“当前账号”也是过期残留。

func TestResolveOfficialAuthFilePath(t *testing.T) {
	tmp := t.TempDir()
	newPath := filepath.Join(tmp, "new", "workbuddy-desktop.info")
	legacy := filepath.Join(tmp, "legacy", "workbuddy-desktop.info")
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(p string) {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bothDirReset := func() {
		for _, p := range []string{newPath, legacy, newPath + ".migrated", newPath + ".logged-out", legacy + ".logged-out"} {
			_ = os.Remove(p)
		}
	}

	bothDirReset()
	if got := resolveOfficialAuthFilePath(newPath, legacy); got != newPath {
		t.Fatalf("新旧都不存在时应默认新路径，得到 %q", got)
	}

	bothDirReset()
	write(legacy)
	if got := resolveOfficialAuthFilePath(newPath, legacy); got != legacy {
		t.Fatalf("只有旧登录位（5.13.0 及更早）应回退旧路径，得到 %q", got)
	}

	bothDirReset()
	write(legacy)
	write(newPath)
	if got := resolveOfficialAuthFilePath(newPath, legacy); got != newPath {
		t.Fatalf("新登录位已存在应优先新路径，得到 %q", got)
	}

	bothDirReset()
	write(legacy)
	write(newPath + ".migrated")
	if got := resolveOfficialAuthFilePath(newPath, legacy); got != newPath {
		t.Fatalf("存在 .migrated 迁移标记时应使用新路径（即使新登录位尚未生成），得到 %q", got)
	}

	bothDirReset()
	write(legacy)
	write(newPath + ".logged-out")
	if got := resolveOfficialAuthFilePath(newPath, legacy); got != newPath {
		t.Fatalf("新位置有登出标记时应使用新路径，得到 %q", got)
	}
}

// 官方 5.13.x 的登录位把 token 包在 $wbEncrypted 信封里，但 account.uid 仍是明文，
// 预检必须仍能读出当前登录账号。
func TestClientSessionUIDEncryptedShape(t *testing.T) {
	raw := []byte(`{
	  "auth": {
	    "accessToken": {"$wbEncrypted": 1, "envelope": "abc"},
	    "refreshToken": {"$wbEncrypted": 1, "envelope": "def"},
	    "tokenType": "Bearer"
	  },
	  "account": {"uid": "2cc2a44d-4e1e-46e6-aa2f-8926c09f1b23", "nickname": {"$wbEncrypted": 1, "envelope": "ghi"}},
	  "accounts": [{"uid": "2cc2a44d-4e1e-46e6-aa2f-8926c09f1b23"}]
	}`)
	if got := clientSessionUID(raw); got != "2cc2a44d-4e1e-46e6-aa2f-8926c09f1b23" {
		t.Fatalf("加密信封形态下应读出 account.uid，得到 %q", got)
	}
}

// 官方登录域识别：新登录位默认 workbuddy.cn 域，旧路径时代是 codebuddy.cn 域。
func TestOfficialClientRealmDomain(t *testing.T) {
	newPath := filepath.Join("home", ".workbuddy", "auth", "workbuddy-desktop.info")
	if got := officialClientRealmDomain(newPath, nil); got != "www.workbuddy.cn" {
		t.Fatalf("无文件内容的新路径应默认 workbuddy.cn，得到 %q", got)
	}
	raw := []byte(`{"auth":{"domain":"www.workbuddy.cn","accessToken":"x"}}`)
	if got := officialClientRealmDomain(newPath, raw); got != "www.workbuddy.cn" {
		t.Fatalf("应从 auth.domain 读出 www.workbuddy.cn，得到 %q", got)
	}
	legacy, _ := legacyOfficialClientAuthFile()
	if got := officialClientRealmDomain(legacy, nil); got != "www.codebuddy.cn" {
		t.Fatalf("旧版登录位应视为 codebuddy.cn 域，得到 %q", got)
	}
}

func TestOfficialSessionSnapshot(t *testing.T) {
	tmp := t.TempDir()
	s := &Service{configPath: filepath.Join(tmp, "config.json")}
	uid := "d5fdae29-0417-4d06-869f-e07d01de044c"
	raw := []byte(`{"account":{"uid":"` + uid + `"},"auth":{"accessToken":"enc","refreshToken":"enc"}}`)

	if _, ok := s.loadOfficialSessionSnapshot(uid); ok {
		t.Fatal("尚未保存时 load 应返回 false")
	}
	s.saveOfficialSessionSnapshot(uid, raw)
	got, ok := s.loadOfficialSessionSnapshot(uid)
	if !ok || !bytes.Equal(got, raw) {
		t.Fatalf("保存后可原样读回快照: ok=%v len=%d", ok, len(got))
	}
	// 快照位于 clientswitch/sessions 子目录，不应混进「备份列表」
	if list := s.ClientSwitchBackups(); len(list) != 0 {
		t.Fatalf("账号快照不应出现在备份列表: %+v", list)
	}
	// 不能串号：别的 uid 不能拿到这份快照
	if _, ok := s.loadOfficialSessionSnapshot("e9f07975-6719-43b6-a3be-a600663d0087"); ok {
		t.Fatal("不同 uid 不应读到他人的快照")
	}
	// 快照文件内容 uid 与目标不符时拒绝（防文件被替换/串号）
	badUID := "e9f07975-6719-43b6-a3be-a600663d0087"
	s.saveOfficialSessionSnapshot(badUID, raw) // 内容 uid 仍是 d5fdae29
	if _, ok := s.loadOfficialSessionSnapshot(badUID); ok {
		t.Fatal("快照内 account.uid 与目标不一致时应拒绝使用")
	}
	// 非法 uid（路径穿越）不落盘、不读取
	s.saveOfficialSessionSnapshot("../evil", raw)
	if _, err := os.Stat(filepath.Join(tmp, "clientswitch", "evil.info")); err == nil {
		t.Fatal("非法 uid 不应写出快照文件")
	}
	if _, ok := s.loadOfficialSessionSnapshot("../evil"); ok {
		t.Fatal("非法 uid 不应返回快照")
	}
}

// 客户端接受凭证后会重写登录位（刷新/落盘新令牌）：应提前判成功，而不是等满 90 秒。
func TestVerifyClientSessionEarlySuccess(t *testing.T) {
	dir := t.TempDir()
	authFile := filepath.Join(dir, "workbuddy-desktop.info")
	uid := "d5fdae29-0417-4d06-869f-e07d01de044c"
	write := func(tok string) {
		raw := []byte(`{"account":{"uid":"` + uid + `"},"auth":{"accessToken":"` + tok + `","refreshToken":"` + tok + `"}}`)
		if err := os.WriteFile(authFile, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a")
	go func() {
		time.Sleep(700 * time.Millisecond)
		write("refreshed-token-longer") // 模拟客户端刷新后重写登录位
	}()
	start := time.Now()
	if err := verifyClientSession(authFile, uid, 10*time.Second); err != nil {
		t.Fatalf("登录位被客户端重写后应判成功: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("应在客户端落盘后提前判定成功，实际耗时 %v", d)
	}
}

// 客户端拒绝凭证时写回登出标记：必须判失败。
func TestVerifyClientSessionDetectsLogoutMarker(t *testing.T) {
	dir := t.TempDir()
	authFile := filepath.Join(dir, "workbuddy-desktop.info")
	uid := "d5fdae29-0417-4d06-869f-e07d01de044c"
	raw := []byte(`{"account":{"uid":"` + uid + `"},"auth":{"accessToken":"a","refreshToken":"b"}}`)
	if err := os.WriteFile(authFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = os.WriteFile(officialAuthLogoutMarker(authFile), []byte("{}"), 0o600)
	}()
	if err := verifyClientSession(authFile, uid, 10*time.Second); err == nil {
		t.Fatal("客户端写出登出标记时应判失败")
	}
}
