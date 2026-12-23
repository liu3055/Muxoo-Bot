package core

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// seedWorkBuddyCred 往 wbcreds 目录写入一份官方客户端域凭证（realm=workbuddy）。
func seedWorkBuddyCred(t *testing.T, s *Service, uid, nick string, ttl time.Duration) {
	t.Helper()
	cred := &UpstreamCred{
		UID: uid, AccessToken: "at-wb-" + uid, RefreshToken: "rt-wb-" + uid,
		Domain: "www.workbuddy.cn", Realm: "workbuddy",
		ExpiresAtUnix: time.Now().Add(ttl).Unix(),
	}
	if err := s.SaveWorkBuddyClientCred(cred, nick); err != nil {
		t.Fatalf("写入 wbcreds 失败: %v", err)
	}
}

// 仅官方客户端授权的账号（wbcreds）应出现在账号列表并可被定位，但不属于账号池。
func TestAccountsIncludeClientOnlyAndExcludeFromPool(t *testing.T) {
	svc := newTestService(t)
	seedCredential(t, svc.AuthDir(), "pool-1", 24*time.Hour)
	seedWorkBuddyCred(t, svc, "pool-1", "池账号", 24*time.Hour)
	seedWorkBuddyCred(t, svc, "wb-only-1", "仅客户端账号", 24*time.Hour)

	all := svc.Accounts()
	if len(all) != 2 {
		t.Fatalf("账号列表数量 = %d, want 2（池账号 + 仅客户端账号，同 uid 不重复）: %+v", len(all), all)
	}
	byUID := map[string]Account{}
	for _, a := range all {
		byUID[a.UID] = a
	}

	poolAcc, ok := byUID["pool-1"]
	if !ok {
		t.Fatal("账号池账号缺失")
	}
	if poolAcc.ClientOnly || !poolAcc.HasClientCred {
		t.Fatalf("账号池账号应 non-clientOnly 且 HasClientCred=true: %+v", poolAcc)
	}
	if poolAcc.Realm != "cn" {
		t.Fatalf("账号池账号 realm = %q, want cn", poolAcc.Realm)
	}

	wbAcc, ok := byUID["wb-only-1"]
	if !ok {
		t.Fatal("仅客户端账号未出现在账号列表中")
	}
	if !wbAcc.ClientOnly || !wbAcc.HasClientCred {
		t.Fatalf("仅客户端账号 clientOnly/hasClientCred 标记异常: %+v", wbAcc)
	}
	if wbAcc.Realm != "workbuddy" || wbAcc.Domain != "www.workbuddy.cn" {
		t.Fatalf("仅客户端账号域异常: realm=%q domain=%q", wbAcc.Realm, wbAcc.Domain)
	}
	if wbAcc.Credential != "wbcreds/wb-only-1.json" {
		t.Fatalf("仅客户端账号凭证标识 = %q", wbAcc.Credential)
	}
	if wbAcc.Nickname != "仅客户端账号" || wbAcc.Status != "online" || wbAcc.ExpiresIn <= 0 {
		t.Fatalf("仅客户端账号字段异常: %+v", wbAcc)
	}
	if !strings.Contains(wbAcc.Note, "仅保存了官方客户端登录凭证") {
		t.Fatalf("仅客户端账号缺少说明 note=%q", wbAcc.Note)
	}

	// 账号池只含 auth_dir 下的凭证
	pool := svc.PoolAccounts()
	if len(pool) != 1 || pool[0].UID != "pool-1" {
		t.Fatalf("PoolAccounts = %+v, want 仅 pool-1", pool)
	}

	// FindAccount 能定位仅客户端账号（详情 / 切号预检依赖）
	found, ok := svc.FindAccount("wb-only-1")
	if !ok || !found.ClientOnly {
		t.Fatalf("FindAccount 未定位到仅客户端账号: ok=%v %+v", ok, found)
	}

	// AccountCred 对仅客户端账号读 wbcreds
	cred, err := svc.AccountCred(found)
	if err != nil || cred.Realm != "workbuddy" || cred.AccessToken != "at-wb-wb-only-1" {
		t.Fatalf("AccountCred(仅客户端) = %+v err=%v", cred, err)
	}
}

// 仅客户端账号不应被网关选中，也不参与池任务（被点名时如实记 skipped）。
func TestClientOnlyAccountIsolatedFromPool(t *testing.T) {
	svc := newTestService(t)
	seedWorkBuddyCred(t, svc, "wb-only-1", "仅客户端账号", 24*time.Hour)

	if a, ok := svc.gateway.pickAccount(); ok {
		t.Fatalf("网关不应选中仅客户端账号: %+v", a)
	}

	sch := NewScheduler(svc)
	if run := sch.RunFor(TaskCheckin, "manual", nil); run.Total != 0 {
		t.Fatalf("全池任务不应包含仅客户端账号: %+v", run)
	}
	run := sch.RunFor(TaskCheckin, "manual", []string{"wb-only-1"})
	if run.Total != 1 || run.Skipped != 1 || run.Failed != 0 || run.Success != 0 {
		t.Fatalf("点名仅客户端账号应记为 skipped: %+v", run)
	}
	if len(run.Details) != 1 || run.Details[0].Status != TaskSkipped || !strings.Contains(run.Details[0].Message, "仅官方客户端") {
		t.Fatalf("跳过原因未标明仅官方客户端: %+v", run.Details)
	}
}

// 删除账号：同时清理账号池凭证、wbcreds 与官方登录快照；仅客户端账号只删 wbcreds。
func TestDeleteAccountCredentials(t *testing.T) {
	svc := newTestService(t)
	seedCredential(t, svc.AuthDir(), "pool-1", time.Hour)
	seedWorkBuddyCred(t, svc, "pool-1", "", time.Hour)
	seedWorkBuddyCred(t, svc, "wb-only-1", "仅客户端账号", time.Hour)
	// 官方登录快照（删除时一并清理）
	snap := svc.officialSessionSnapshotPath("wb-only-1")
	if err := os.MkdirAll(filepath.Dir(snap), 0o700); err != nil {
		t.Fatalf("建快照目录失败: %v", err)
	}
	if err := os.WriteFile(snap, []byte("snapshot"), 0o600); err != nil {
		t.Fatalf("写快照失败: %v", err)
	}

	removed, err := svc.DeleteAccountCredentials("pool-1")
	if err != nil || len(removed) != 2 {
		t.Fatalf("删除池+客户端账号: removed=%v err=%v", removed, err)
	}
	if _, ok := svc.FindAccount("pool-1"); ok {
		t.Fatal("pool-1 删除后仍可定位")
	}
	if _, err := svc.DeleteAccountCredentials("pool-1"); err == nil {
		t.Fatal("重复删除应报错")
	}

	removed, err = svc.DeleteAccountCredentials("wb-only-1")
	if err != nil || len(removed) != 1 || removed[0] != "wbcreds/wb-only-1.json" {
		t.Fatalf("删除仅客户端账号: removed=%v err=%v", removed, err)
	}
	if _, ok := svc.FindAccount("wb-only-1"); ok {
		t.Fatal("wb-only-1 删除后仍可定位")
	}
	if fileExists(snap) {
		t.Fatal("删除账号后官方登录快照应被清理")
	}
	if _, err := svc.DeleteAccountCredentials("ghost"); err == nil {
		t.Fatal("不存在账号应报错")
	}
}

// TestAccountsProbeDataDir 对一份真实数据目录拷贝做只读探查（设置 BUDDYBOT_PROBE_DIR 才执行）：
// 打印账号列表合并结果，便于核对「仅客户端」账号是否出现且未重复。
func TestAccountsProbeDataDir(t *testing.T) {
	dir := os.Getenv("BUDDYBOT_PROBE_DIR")
	if dir == "" {
		t.Skip("未设置 BUDDYBOT_PROBE_DIR")
	}
	svc := NewServiceAt(dir)
	cfg := svc.GetConfig()
	cfg.AuthDir = filepath.Join(dir, "auths")
	if err := svc.UpdateConfig(cfg); err != nil {
		t.Fatalf("写配置失败: %v", err)
	}
	for _, a := range svc.Accounts() {
		t.Logf("ALL uid=%s nick=%s realm=%s status=%s clientOnly=%v hasClientCred=%v cred=%s note=%s",
			a.UID, a.Nickname, a.Realm, a.Status, a.ClientOnly, a.HasClientCred, a.Credential, a.Note)
	}
	for _, a := range svc.PoolAccounts() {
		t.Logf("POOL uid=%s nick=%s realm=%s status=%s", a.UID, a.Nickname, a.Realm, a.Status)
	}
}

// 仅客户端账号查余额走 wbcreds（workbuddy 域），不依赖账号池文件。
func TestRefreshBalanceNowForClientOnlyAccount(t *testing.T) {
	svc := newTestService(t)
	seedWorkBuddyCred(t, svc, "wb-only-1", "仅客户端账号", 24*time.Hour)
	var gotAuth, gotDomain string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotDomain = r.Header.Get("X-Domain")
		if r.URL.Path != meterResourcePath {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"Response":{"Data":{"Accounts":[
			{"CapacityRemain":321,"CapacityUsed":10,"CapacitySize":400,"CycleEndTime":""}]}}}}`))
	}))
	defer up.Close()

	s := NewScheduler(svc)
	s.up.billingCN = up.URL
	acc, err := s.RefreshBalanceNow("wb-only-1")
	if err != nil {
		t.Fatalf("仅客户端账号查余额失败: %v", err)
	}
	if !acc.CreditsKnown || acc.Credits != 321 {
		t.Fatalf("余额未写回: %+v", acc)
	}
	if gotAuth != "Bearer at-wb-wb-only-1" || gotDomain != "www.workbuddy.cn" {
		t.Fatalf("余额请求未使用 wbcreds: auth=%q domain=%q", gotAuth, gotDomain)
	}
}
