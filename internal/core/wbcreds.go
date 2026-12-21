package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// 官方客户端域（workbuddy.cn）凭证。
//
// 账号池（auths/workbuddy-*.json）里的 CN 凭证是 codebuddy.cn 域的令牌，供网关/签到等功能使用；
// 而 WorkBuddy 5.13.1+ 官方客户端已经改用 workbuddy.cn 域，两个域的令牌互不认可：
// 把池里的旧域凭证写进官方登录位会在约 30 秒后被客户端注销，并连带作废池凭证。
//
// 这里单独保存通过「官方客户端」扫码通道（workbuddy.cn 设备授权）取得的凭证，
// 仅供切号写入官方登录位时使用，不覆盖账号池凭证、也不作为网关聊天凭证。

func (s *Service) workBuddyCredsDir() string {
	return filepath.Join(filepath.Dir(s.ConfigPath()), "wbcreds")
}

func (s *Service) workBuddyCredPath(uid string) string {
	return filepath.Join(s.workBuddyCredsDir(), uid+".json")
}

// SaveWorkBuddyClientCred 保存账号的官方客户端域凭证（扁平 JSON，LoadUpstreamCred 可直接解析）。
func (s *Service) SaveWorkBuddyClientCred(cred *UpstreamCred, nickname string) error {
	if cred == nil || !isSafeSnapshotUID(cred.UID) {
		return fmt.Errorf("无效的账号标识")
	}
	if cred.AccessToken == "" || cred.RefreshToken == "" {
		return fmt.Errorf("凭证缺少 accessToken/refreshToken")
	}
	if cred.Domain == "" {
		cred.Domain = "www.workbuddy.cn"
	}
	if cred.Realm == "" {
		cred.Realm = "workbuddy"
	}
	raw := OAuthCredentialJSON(cred, nickname)
	dir := s.workBuddyCredsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p := s.workBuddyCredPath(cred.UID)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// LoadWorkBuddyClientCred 读取账号的官方客户端域凭证；不存在或损坏时返回 error。
func (s *Service) LoadWorkBuddyClientCred(uid string) (*UpstreamCred, string, error) {
	if !isSafeSnapshotUID(uid) {
		return nil, "", fmt.Errorf("无效的账号标识")
	}
	cred, err := LoadUpstreamCred(s.workBuddyCredsDir(), uid+".json")
	if err != nil {
		return nil, "", err
	}
	var doc struct {
		Nickname string `json:"nickname"`
	}
	if raw, rerr := os.ReadFile(s.workBuddyCredPath(uid)); rerr == nil {
		_ = json.Unmarshal(raw, &doc)
	}
	if cred.Domain == "" {
		cred.Domain = "www.workbuddy.cn"
	}
	if cred.UID == "" {
		cred.UID = uid
	}
	return cred, doc.Nickname, nil
}

// HasWorkBuddyClientCred 是否已有该账号的官方客户端域凭证。
func (s *Service) HasWorkBuddyClientCred(uid string) bool {
	_, _, err := s.LoadWorkBuddyClientCred(uid)
	return err == nil
}
