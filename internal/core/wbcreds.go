package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 官方客户端域（workbuddy.cn）凭证。
//
// 账号池（auths/workbuddy-*.json）里的 CN 凭证是 codebuddy.cn 域的令牌，供网关/签到等功能使用；
// 而 WorkBuddy 5.13.1+ 官方客户端已经改用 workbuddy.cn 域，两个域的令牌互不认可：
// 把池里的旧域凭证写进官方登录位会在约 30 秒后被客户端注销，并连带作废池凭证。
//
// 这里单独保存通过「官方客户端」扫码通道（workbuddy.cn 设备授权）取得的凭证：
//   - 切号时写入官方登录位；
//   - 账号任务（签到/旅行/保活/成长/查余额/用量）按账号来源读取它，刷新后的 token 也写回这里；
//   - 不覆盖账号池凭证，也不参与网关选号/转发（网关仍只使用账号池 auth_dir 里的凭证）。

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

// LoadWorkBuddyClientCreds 扫描 wbcreds 目录，返回全部官方客户端域凭证快照。
// 返回的 Credential 带 ClientOnly=true、File="wbcreds/<uid>.json"、Realm 固定为 workbuddy；
// 解析失败的文件也返回（按文件名兜底 UID，状态会推导为 invalid），便于在账号列表里看到并删除。
func (s *Service) LoadWorkBuddyClientCreds() []Credential {
	dir := s.workBuddyCredsDir()
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		return nil
	}
	sort.Strings(files)
	out := make([]Credential, 0, len(files))
	for _, f := range files {
		base := filepath.Base(f)
		uid := strings.TrimSuffix(base, ".json")
		if !isSafeSnapshotUID(uid) {
			continue
		}
		raw, rerr := os.ReadFile(f)
		if rerr != nil {
			out = append(out, Credential{File: "wbcreds/" + base, UID: uid, ClientOnly: true})
			continue
		}
		c, perr := ParseCredential(f, raw)
		if perr != nil {
			out = append(out, Credential{File: "wbcreds/" + base, UID: uid, ClientOnly: true})
			continue
		}
		c.File = "wbcreds/" + base
		c.ClientOnly = true
		// 官方客户端域凭证固定属于 workbuddy 域；文件缺少 realm 时 ParseCredential 会按
		// domain（www.workbuddy.cn）推断成 cn，这里强制纠正回 workbuddy。
		c.Realm = "workbuddy"
		if c.Domain == "" {
			c.Domain = "www.workbuddy.cn"
		}
		if c.UID == "" {
			c.UID = uid
		}
		out = append(out, *c)
	}
	return out
}

// DeleteWorkBuddyClientCred 删除账号的官方客户端域凭证文件，返回是否确实删除了文件。
func (s *Service) DeleteWorkBuddyClientCred(uid string) (bool, error) {
	if !isSafeSnapshotUID(uid) {
		return false, fmt.Errorf("无效的账号标识")
	}
	p := s.workBuddyCredPath(uid)
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// DeleteAccountCredentials 删除账号的全部凭证：账号池凭证（auth_dir）、官方客户端域凭证
// （wbcreds/）以及官方登录快照（clientswitch/sessions/）。返回被删除的相对路径列表；
// 两处凭证都没有时返回错误（与旧 DeleteCredential 的「账号没有对应凭证文件」语义一致）。
func (s *Service) DeleteAccountCredentials(uid string) ([]string, error) {
	var removed []string
	poolFile, poolErr := DeleteCredential(s.GetConfig().AuthDir, uid)
	if poolErr == nil {
		removed = append(removed, poolFile)
	} else if !strings.Contains(poolErr.Error(), "没有对应凭证文件") {
		return removed, poolErr
	}
	ok, werr := s.DeleteWorkBuddyClientCred(uid)
	if werr != nil {
		return removed, werr
	}
	if ok {
		removed = append(removed, "wbcreds/"+uid+".json")
	}
	if len(removed) == 0 {
		return nil, fmt.Errorf("账号 %s 没有对应凭证文件", uid)
	}
	// 账号已删除，顺带清掉该账号的官方登录快照（失败不影响删除结果）
	if isSafeSnapshotUID(uid) {
		_ = os.Remove(s.officialSessionSnapshotPath(uid))
	}
	return removed, nil
}
