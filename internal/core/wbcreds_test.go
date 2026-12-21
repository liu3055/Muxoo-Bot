package core

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

// 官方客户端域凭证（wbcreds）读写与防串号。
func TestWorkBuddyCredRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	s := &Service{configPath: filepath.Join(tmp, "config.json")}
	uid := "2cc2a44d-4e1e-46e6-aa2f-8926c09f1b23"
	cred := &UpstreamCred{
		UID: uid, AccessToken: "at-1", RefreshToken: "rt-1",
		Domain: "www.workbuddy.cn", Realm: "workbuddy", ExpiresAtUnix: 1800000000,
	}
	if s.HasWorkBuddyClientCred(uid) {
		t.Fatal("初始不应存在")
	}
	if err := s.SaveWorkBuddyClientCred(cred, "测试账号"); err != nil {
		t.Fatal(err)
	}
	if !s.HasWorkBuddyClientCred(uid) {
		t.Fatal("保存后应存在")
	}
	got, nick, err := s.LoadWorkBuddyClientCred(uid)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken != "at-1" || got.RefreshToken != "rt-1" || got.Realm != "workbuddy" ||
		got.Domain != "www.workbuddy.cn" || got.UID != uid || nick != "测试账号" {
		t.Fatalf("往返不一致: %+v nick=%q", got, nick)
	}
	// 非法 uid（路径穿越）拒绝写入
	if err := s.SaveWorkBuddyClientCred(&UpstreamCred{UID: "../evil", AccessToken: "a", RefreshToken: "r"}, ""); err == nil {
		t.Fatal("非法 uid 应拒绝")
	}
	// 不串号
	if s.HasWorkBuddyClientCred("e9f07975-6719-43b6-a3be-a600663d0087") {
		t.Fatal("不同 uid 不应读到他人凭证")
	}
}

// workbuddy 域凭证构造的官方登录位必须带 workbuddy.cn 域与明文 token（官方 codec 对字符串透传）。
func TestBuildOfficialAuthFileForWorkBuddyRealm(t *testing.T) {
	cred := &UpstreamCred{
		UID: "u-1", AccessToken: "at", RefreshToken: "rt",
		Domain: "www.workbuddy.cn", Realm: "workbuddy", ExpiresAtUnix: 1900000000,
	}
	raw, err := buildOfficialAuthFile(cred, "昵称")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Account struct {
			UID      string `json:"uid"`
			Nickname string `json:"nickname"`
		} `json:"account"`
		Auth struct {
			Domain       string `json:"domain"`
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
		} `json:"auth"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Account.UID != "u-1" || doc.Auth.Domain != "www.workbuddy.cn" ||
		doc.Auth.AccessToken != "at" || doc.Auth.RefreshToken != "rt" {
		t.Fatalf("登录文件字段异常: %+v", doc)
	}
	if got := clientSessionUID(raw); got != "u-1" {
		t.Fatalf("clientSessionUID=%q", got)
	}
}

// workbuddy 域使用官方客户端域名 www.workbuddy.cn 与对应的 Origin 头。
func TestWorkBuddyRealmUsesOfficialDomain(t *testing.T) {
	c := newUpstreamClient()
	if got := c.chatBase("workbuddy"); got != "https://www.workbuddy.cn" {
		t.Fatalf("chatBase(workbuddy)=%q", got)
	}
	if got := c.chatBase("cn"); got != "https://copilot.tencent.com" {
		t.Fatalf("chatBase(cn)=%q", got)
	}
	req, _ := http.NewRequest("GET", "https://example.invalid", nil)
	c.setLoginHeaders(req, "workbuddy")
	if got := req.Header.Get("Origin"); got != "https://www.workbuddy.cn" {
		t.Fatalf("Origin=%q", got)
	}
	req2, _ := http.NewRequest("GET", "https://example.invalid", nil)
	c.setLoginHeaders(req2, "cn")
	if got := req2.Header.Get("Origin"); got != "https://www.codebuddy.cn" {
		t.Fatalf("cn Origin=%q", got)
	}
}
