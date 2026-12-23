package core

import (
	"encoding/json"
	"io"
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

// 仅客户端账号：与池账号同权——网关选号、账号任务（签到等）都参与，凭证走 wbcreds。
func TestClientOnlyAccountUsesWorkBuddyCredForTasks(t *testing.T) {
	svc := newTestService(t)
	seedWorkBuddyCred(t, svc, "wb-only-1", "仅客户端账号", 30*24*time.Hour) // 有效期充足：不触发临期续期，直接签到

	// 网关选号与池账号一致：仅客户端账号也在候选中
	if a, ok := svc.gateway.pickAccount(); !ok || a.UID != "wb-only-1" {
		t.Fatalf("网关应能选中仅客户端账号: ok=%v %+v", ok, a)
	}

	var checkinAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == upstreamCheckinPath {
			checkinAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"code":0,"msg":"OK","data":{"credit":100}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	}))
	defer up.Close()

	sch := NewScheduler(svc)
	// 所有域都指向假上游：签到后的连登/抽奖/盲盒等附带动作也走本地假服务
	sch.up.baseCN, sch.up.baseGlobal, sch.up.baseWorkBuddy = up.URL, up.URL, up.URL
	sch.up.billingCN, sch.up.billingGlobal = up.URL, up.URL

	// 全池任务包含仅客户端账号
	run := sch.RunFor(TaskCheckin, "manual", nil)
	if run.Total != 1 || run.Success != 1 || run.Failed != 0 || run.Skipped != 0 {
		t.Fatalf("仅客户端账号应正常参与签到任务: %+v", run)
	}
	if checkinAuth != "Bearer at-wb-wb-only-1" {
		t.Fatalf("签到请求未使用 wbcreds 凭证: Authorization=%q", checkinAuth)
	}
	if len(run.Details) != 1 || !strings.Contains(run.Details[0].Message, "签到成功") {
		t.Fatalf("签到结果异常: %+v", run.Details)
	}

	// 显式点名同样正常执行
	run = sch.RunFor(TaskCheckin, "manual", []string{"wb-only-1"})
	if run.Total != 1 || run.Success != 1 {
		t.Fatalf("点名仅客户端账号应正常执行: %+v", run)
	}
}

// 仅客户端账号（wbcreds）参与网关聊天选号与转发：转发使用 wbcreds 凭证（workbuddy.cn 域），
// 健康统计也计入。
func TestGatewayChatViaClientOnlyAccount(t *testing.T) {
	svc := newTestService(t)
	seedWorkBuddyCred(t, svc, "wb-only-1", "仅客户端账号", 30*24*time.Hour)
	var gotAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, upstreamChatPath) {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		fl.Flush()
	}))
	defer up.Close()
	svc.gateway.up.baseWorkBuddy = up.URL
	if err := svc.gateway.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("网关启动失败: %v", err)
	}
	t.Cleanup(func() { _ = svc.gateway.Stop() })
	base := "http://" + svc.gateway.Addr()

	// 健康统计包含仅客户端账号
	resp, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatalf("healthz 失败: %v", err)
	}
	var health struct {
		Accounts struct {
			Total  int `json:"total"`
			Online int `json:"online"`
		} `json:"accounts"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&health)
	resp.Body.Close()
	if health.Accounts.Total != 1 || health.Accounts.Online != 1 {
		t.Fatalf("healthz 应统计仅客户端账号: %+v", health)
	}

	res := postChat(t, base, svc.GetConfig().APIKey, `{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`)
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("仅客户端账号转发失败: %d %s", res.StatusCode, body)
	}
	if gotAuth != "Bearer at-wb-wb-only-1" {
		t.Fatalf("网关转发未使用 wbcreds 凭证: %q", gotAuth)
	}
	if !strings.Contains(string(body), "hi") {
		t.Fatalf("响应未中继上游内容: %s", body)
	}
}

// 仅客户端账号的保活刷新：读 wbcreds、刷新后写回 wbcreds，不污染账号池目录。
func TestKeepaliveRefreshWritesBackToWorkBuddyCred(t *testing.T) {
	svc := newTestService(t)
	seedWorkBuddyCred(t, svc, "wb-only-1", "仅客户端账号", 2*time.Hour) // 落在 168h 临期窗口内 → 触发刷新

	var gotPath, gotRefresh, gotAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == upstreamRefreshPath {
			gotPath, gotRefresh, gotAuth = r.URL.Path, r.Header.Get("X-Refresh-Token"), r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"accessToken":"at-refreshed","refreshToken":"rt-refreshed","expiresIn":7200,"domain":"www.workbuddy.cn"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	}))
	defer up.Close()

	sch := NewScheduler(svc)
	sch.up.baseCN, sch.up.baseGlobal, sch.up.baseWorkBuddy = up.URL, up.URL, up.URL
	sch.up.billingCN, sch.up.billingGlobal = up.URL, up.URL

	acc, ok := svc.FindAccount("wb-only-1")
	if !ok {
		t.Fatal("未找到仅客户端账号")
	}
	det := sch.doKeepalive(acc)
	if det.Status != TaskSuccess || !strings.Contains(det.Message, "token 已刷新") {
		t.Fatalf("仅客户端账号保活失败: %+v", det)
	}
	if gotPath != upstreamRefreshPath || gotRefresh != "rt-wb-wb-only-1" || gotAuth != "Bearer at-wb-wb-only-1" {
		t.Fatalf("刷新请求异常: path=%q refresh=%q auth=%q", gotPath, gotRefresh, gotAuth)
	}
	cred, nick, err := svc.LoadWorkBuddyClientCred("wb-only-1")
	if err != nil {
		t.Fatalf("刷新后读取 wbcreds 失败: %v", err)
	}
	if cred.AccessToken != "at-refreshed" || cred.RefreshToken != "rt-refreshed" || nick != "仅客户端账号" {
		t.Fatalf("刷新结果未写回 wbcreds: %+v nick=%q", cred, nick)
	}
	if pool := LoadCredentials(svc.AuthDir()); len(pool) != 0 {
		t.Fatalf("仅客户端账号刷新不应写入账号池目录: %+v", pool)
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

// 仅客户端账号保活：wbcreds 已被官方客户端消费（快照比 wbcreds 新）时，不再用旧 RT 刷新
// （避免 12153 误标「需重新登录」），如实记为 skipped 且账号保持在线。
func TestKeepaliveSkipsConsumedWorkBuddyCred(t *testing.T) {
	svc := newTestService(t)
	const uid = "wb-consumed"
	seedWorkBuddyCred(t, svc, uid, "仅客户端账号", 2*time.Hour) // 临期窗口内，本会触发刷新
	writeSnapshotForTest(t, svc, uid, time.Now().Add(time.Minute))

	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == upstreamRefreshPath {
			hits++
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	}))
	defer up.Close()
	sch := NewScheduler(svc)
	sch.up.baseCN, sch.up.baseGlobal, sch.up.baseWorkBuddy = up.URL, up.URL, up.URL
	sch.up.billingCN, sch.up.billingGlobal = up.URL, up.URL

	acc, ok := svc.FindAccount(uid)
	if !ok {
		t.Fatal("未找到仅客户端账号")
	}
	det := sch.doKeepalive(acc)
	if det.Status != TaskSkipped || !strings.Contains(det.Message, "被官方客户端刷新轮换") {
		t.Fatalf("应跳过刷新并说明原因: %+v", det)
	}
	if hits != 0 {
		t.Fatalf("wbcreds 已被消费时不应调用刷新接口，实际调用 %d 次", hits)
	}
	if st := svc.Store().AccountState(uid); st.NeedsRelogin {
		t.Fatalf("不应把账号标为需重新登录: %+v", st)
	}
	if cred, _, err := svc.LoadWorkBuddyClientCred(uid); err != nil || cred.RefreshToken != "rt-wb-"+uid {
		t.Fatalf("wbcreds 不应被改动: %+v err=%v", cred, err)
	}
}

// 仅客户端账号重新扫码后（wbcreds 比快照新）：保活仍正常刷新并写回 wbcreds，
// 官方登录快照（切号用）保持不动——两条凭证链互不干扰。
func TestKeepaliveRefreshesFreshWorkBuddyCredDespiteOldSnapshot(t *testing.T) {
	svc := newTestService(t)
	const uid = "wb-fresh"
	seedWorkBuddyCred(t, svc, uid, "仅客户端账号", 2*time.Hour)
	snapPath := writeSnapshotForTest(t, svc, uid, time.Now().Add(-2*time.Hour))
	oldSnap, _ := os.ReadFile(snapPath)

	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == upstreamRefreshPath {
			hits++
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"accessToken":"at-refreshed","refreshToken":"rt-refreshed","expiresIn":7200,"domain":"www.workbuddy.cn"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	}))
	defer up.Close()
	sch := NewScheduler(svc)
	sch.up.baseCN, sch.up.baseGlobal, sch.up.baseWorkBuddy = up.URL, up.URL, up.URL
	sch.up.billingCN, sch.up.billingGlobal = up.URL, up.URL

	acc, _ := svc.FindAccount(uid)
	det := sch.doKeepalive(acc)
	if det.Status != TaskSuccess || !strings.Contains(det.Message, "token 已刷新") {
		t.Fatalf("wbcreds 比快照新时应正常刷新: %+v", det)
	}
	if hits != 1 {
		t.Fatalf("刷新接口调用次数 = %d, want 1", hits)
	}
	if cred, _, _ := svc.LoadWorkBuddyClientCred(uid); cred.AccessToken != "at-refreshed" || cred.RefreshToken != "rt-refreshed" {
		t.Fatalf("刷新结果未写回 wbcreds: %+v", cred)
	}
	if nowSnap, _ := os.ReadFile(snapPath); string(nowSnap) != string(oldSnap) {
		t.Fatal("保活刷新不应改动官方登录快照")
	}
}

// 保活成功（凭证仍有效、余额查询成功）时应清掉此前残留的「需重新登录」标记。
func TestKeepaliveSuccessClearsStaleReloginFlag(t *testing.T) {
	svc := newTestService(t)
	const uid = "wb-stale-flag"
	seedWorkBuddyCred(t, svc, uid, "仅客户端账号", 600*time.Hour) // 有效期充足，走「未刷新」分支
	svc.Store().MutateAccountState(uid, func(st *AccountState) {
		st.NeedsRelogin = true
		st.Note = "refresh token 被服务端拒绝，需重新授权登录"
	})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{}}`))
	}))
	defer up.Close()
	sch := NewScheduler(svc)
	sch.up.baseCN, sch.up.baseGlobal, sch.up.baseWorkBuddy = up.URL, up.URL, up.URL
	sch.up.billingCN, sch.up.billingGlobal = up.URL, up.URL

	acc, _ := svc.FindAccount(uid)
	det := sch.doKeepalive(acc)
	if det.Status != TaskSuccess {
		t.Fatalf("保活应成功: %+v", det)
	}
	if st := svc.Store().AccountState(uid); st.NeedsRelogin || st.Note != "" {
		t.Fatalf("保活成功后应清除需重新登录标记: %+v", st)
	}
}
