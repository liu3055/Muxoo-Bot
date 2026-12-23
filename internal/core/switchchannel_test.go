package core

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// realm 推断：WorkBuddy 5.13+ 官方客户端域 workbuddy.cn 归为 workbuddy，
// 不能落成 cn（官方登录位文件没有 realm 字段，只能靠 domain 识别）。
func TestResolveRealmMapsWorkBuddyDomain(t *testing.T) {
	cases := []struct {
		explicit, domain, want string
	}{
		{"", "www.workbuddy.cn", "workbuddy"},
		{"", "workbuddy.cn", "workbuddy"},
		{"cn", "www.workbuddy.cn", "cn"}, // 显式 realm 优先
		{"", "www.codebuddy.cn", "cn"},
		{"", "codebuddy.cn", "cn"},
		{"", "www.workbuddy.ai", "global"},
	}
	for _, c := range cases {
		if got := resolveRealm(c.explicit, c.domain); got != c.want {
			t.Errorf("resolveRealm(%q, %q) = %q, want %q", c.explicit, c.domain, got, c.want)
		}
	}
}

// 切号通道：workbuddy 与 cn 同属国内版通道，只有 global 是另一通道。
func TestSwitchChannelTreatsWorkBuddyAndCNAsSameChannel(t *testing.T) {
	if switchChannel("workbuddy") != switchChannel("cn") {
		t.Fatal("workbuddy 与 cn 应视为同一（国内）通道")
	}
	if switchChannel("global") == switchChannel("cn") {
		t.Fatal("global 应与国内通道区分")
	}
	if switchChannelLabel("workbuddy") != "国内" || switchChannelLabel("cn") != "国内" || switchChannelLabel("global") != "国际" {
		t.Fatal("通道中文名异常")
	}
}

// 切号预检：官方当前登录是 workbuddy.cn 域（官方登录位无 realm 字段）时，
// 切到 realm=workbuddy 的仅客户端账号、realm=cn 的账号池账号都不应再被「跨通道」误拒；
// 切到国际版（global）账号才拒绝。
func TestClientSwitchPrecheckChannels(t *testing.T) {
	root := t.TempDir()
	t.Setenv("WORKBUDDY_CONFIG_DIR", root)

	authPath := filepath.Join(root, "auth", "workbuddy-desktop.info")
	if err := os.MkdirAll(filepath.Dir(authPath), 0o700); err != nil {
		t.Fatal(err)
	}
	official := []byte(`{"auth":{"accessToken":"x","refreshToken":"y","expiresAt":` +
		strconv.FormatInt(time.Now().Add(24*time.Hour).UnixMilli(), 10) +
		`,"domain":"www.workbuddy.cn"},"account":{"uid":"u-cur","nickname":"当前官方账号"}}`)
	if err := os.WriteFile(authPath, official, 0o600); err != nil {
		t.Fatal(err)
	}

	svc := newTestService(t)
	svc.config.Inject.ClientPath = filepath.Join(t.TempDir(), "no-such-client")
	seedCredential(t, svc.AuthDir(), "target-cn", 24*time.Hour)
	seedWorkBuddyCred(t, svc, "target-wb", "仅客户端账号", 24*time.Hour)
	globalBody := []byte(`{"accessToken":"at-global","refreshToken":"rt-global","expiresAt":` +
		strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10) +
		`,"domain":"www.workbuddy.ai","realm":"global","uid":"target-global","nickname":"国际版账号"}`)
	if _, err := ImportCredential(svc.AuthDir(), "workbuddy-target-global.json", globalBody); err != nil {
		t.Fatalf("写入国际版凭证失败: %v", err)
	}

	// 官方当前登录位解析出的 realm 应是 workbuddy
	preWB, err := svc.ClientSwitchPrecheck("target-wb")
	if err != nil {
		t.Fatalf("预检仅客户端账号失败: %v", err)
	}
	if preWB.OfficialRealm != "workbuddy" {
		t.Fatalf("官方当前 realm = %q, want workbuddy", preWB.OfficialRealm)
	}
	if strings.Contains(preWB.Warnings, "跨通道") {
		t.Fatalf("切到仅客户端账号不应报跨通道: %s", preWB.Warnings)
	}
	preCN, err := svc.ClientSwitchPrecheck("target-cn")
	if err != nil {
		t.Fatalf("预检国内池账号失败: %v", err)
	}
	if strings.Contains(preCN.Warnings, "跨通道") {
		t.Fatalf("切到国内池账号不应报跨通道: %s", preCN.Warnings)
	}
	preGlobal, err := svc.ClientSwitchPrecheck("target-global")
	if err != nil {
		t.Fatalf("预检国际版账号失败: %v", err)
	}
	if !strings.Contains(preGlobal.Warnings, "跨通道切换") || !strings.Contains(preGlobal.Warnings, "拒绝") {
		t.Fatalf("切到国际版账号应报跨通道拒绝: %s", preGlobal.Warnings)
	}
}

// 切换后看护：登录位稳定后补存官方登录快照（覆盖 verify 提前成功时抓到的中间态快照）。
func TestWatchSwitchedSessionCapturesSettledSnapshot(t *testing.T) {
	svc := newTestService(t)
	const uid = "uid-settle"
	authFile := filepath.Join(t.TempDir(), "workbuddy-desktop.info")
	raw := []byte(`{"account":{"uid":"` + uid + `","nickname":"目标"},"auth":{"accessToken":"at-1","refreshToken":"rt-1","domain":"www.workbuddy.cn"}}`)
	if err := os.WriteFile(authFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// 模拟 verify 提前成功时抓到的旧快照（迁移中间态）
	if err := os.MkdirAll(filepath.Dir(svc.officialSessionSnapshotPath(uid)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.officialSessionSnapshotPath(uid), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.watchSwitchedSessionFor(uid, authFile, "", "wbcreds", svc.clientSwitchBackupDir(), 2200*time.Millisecond)
	got, err := os.ReadFile(svc.officialSessionSnapshotPath(uid))
	if err != nil {
		t.Fatalf("读取快照失败: %v", err)
	}
	if string(got) != string(raw) {
		t.Fatalf("稳定后应补存最新登录位为快照，got=%q", string(got))
	}
}

// 凭证来源选择：wbcreds 比官方登录快照更新时，应优先 wbcreds（旧快照可能已被 revoke）。
func TestWorkBuddyCredNewerThanSnapshot(t *testing.T) {
	svc := newTestService(t)
	const uid = "uid-1"
	seedWorkBuddyCred(t, svc, uid, "测试账号", 24*time.Hour)
	snap := svc.officialSessionSnapshotPath(uid)
	if err := os.MkdirAll(filepath.Dir(snap), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snap, []byte("snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(svc.workBuddyCredPath(uid), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(snap, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if svc.workBuddyCredNewerThanSnapshot(uid) {
		t.Fatal("wbcreds 更旧时不应优先 wbcreds")
	}
	if err := os.Chtimes(snap, old.Add(-time.Hour), old.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !svc.workBuddyCredNewerThanSnapshot(uid) {
		t.Fatal("wbcreds 比快照新时应优先 wbcreds")
	}
	if err := os.Remove(snap); err != nil {
		t.Fatal(err)
	}
	if svc.workBuddyCredNewerThanSnapshot(uid) {
		t.Fatal("没有快照时不应判定 wbcreds 更新")
	}
}

// writeSnapshotForTest 写一份属于 uid 的官方登录快照（内容合法即可，uid 会被校验）。
func writeSnapshotForTest(t *testing.T, svc *Service, uid string, mod time.Time) string {
	t.Helper()
	p := svc.officialSessionSnapshotPath(uid)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"account":{"uid":"` + uid + `","nickname":"测试"},"auth":{"accessToken":"at-snap-` + uid +
		`","refreshToken":"rt-snap-` + uid + `","domain":"www.workbuddy.cn"}}`)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// 切号凭证来源：有官方登录快照时始终优先快照，即使 wbcreds 更新也不消费 wbcreds
// （wbcreds 留给账号任务/保活独立续期）；没有快照时才回退 wbcreds。
func TestLoadSwitchTargetCredPrefersSnapshotOverNewerWorkBuddyCred(t *testing.T) {
	svc := newTestService(t)
	const uid = "uid-pref"
	seedWorkBuddyCred(t, svc, uid, "测试账号", 24*time.Hour)
	snapPath := writeSnapshotForTest(t, svc, uid, time.Now().Add(-2*time.Hour))

	if !svc.workBuddyCredNewerThanSnapshot(uid) {
		t.Fatal("前置条件：wbcreds 应比快照新")
	}
	gotSnap, wb := svc.loadSwitchTargetCred(uid)
	if gotSnap == nil || wb != nil {
		t.Fatalf("有快照时应优先返回快照（不消费 wbcreds）: snap=%v wb=%+v", gotSnap != nil, wb)
	}
	if !strings.Contains(string(gotSnap), "at-snap-"+uid) {
		t.Fatalf("返回的快照内容异常: %s", gotSnap)
	}

	if err := os.Remove(snapPath); err != nil {
		t.Fatal(err)
	}
	gotSnap, wb = svc.loadSwitchTargetCred(uid)
	if gotSnap != nil || wb == nil || wb.UID != uid || wb.AccessToken != "at-wb-"+uid {
		t.Fatalf("无快照时应回退 wbcreds: snap=%v wb=%+v", gotSnap != nil, wb)
	}
}

// wbcreds 是否已被官方客户端消费（快照比 wbcreds 新且属于同一账号）。
func TestWorkBuddyCredConsumedByClient(t *testing.T) {
	svc := newTestService(t)
	const uid = "uid-consumed"
	seedWorkBuddyCred(t, svc, uid, "测试账号", 24*time.Hour)

	if consumed, _ := svc.workBuddyCredConsumedByClient(uid); consumed {
		t.Fatal("没有快照时不应判定 wbcreds 已被消费")
	}
	// 快照比 wbcreds 旧 → 未被消费（例如重新扫码后 wbcreds 更新）
	writeSnapshotForTest(t, svc, uid, time.Now().Add(-2*time.Hour))
	if consumed, _ := svc.workBuddyCredConsumedByClient(uid); consumed {
		t.Fatal("快照比 wbcreds 旧时不应判定已被消费")
	}
	// 快照比 wbcreds 新 → 已被官方客户端消费（客户端用 wbcreds 登录并刷新过）
	writeSnapshotForTest(t, svc, uid, time.Now().Add(time.Minute))
	consumed, snapAt := svc.workBuddyCredConsumedByClient(uid)
	if !consumed || snapAt.IsZero() {
		t.Fatal("快照比 wbcreds 新时应判定 wbcreds 已被官方客户端消费")
	}
	// 快照属于别的账号 → 不算
	writeSnapshotForTest(t, svc, "other-uid", time.Now().Add(time.Minute))
	// other-uid 写的是 other-uid 的快照；覆盖写一份 uid 文件但内容 uid 不符
	p := svc.officialSessionSnapshotPath(uid)
	if err := os.WriteFile(p, []byte(`{"account":{"uid":"someone-else"},"auth":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if consumed, _ := svc.workBuddyCredConsumedByClient(uid); consumed {
		t.Fatal("快照 uid 与账号不一致时不应判定已被消费")
	}
}
