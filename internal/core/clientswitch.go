package core

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ============================================================
// 客户端账号切换（写入官方登录文件 + 重启客户端）
//
// 思路对齐 workbuddy-switch / WorkDaddy（思路复刻、实现自写）：
//   1. 备份官方当前登录文件（可随时手工还原）
//   2. 退出官方客户端
//   3. 把账号池中目标账号的凭证写入官方固定登录位（原子写，0600）
//   4. 重新启动客户端，写入的账号即当前登录
//
// 两个必做补丁（否则写入等于没写 / 会话丢失）：
//   - 清 `<登录位>.logged-out`：客户端登出时写的标记，启动恢复见它直接判未登录；
//   - 克隆会话到目标账号（clientsession_clone.go）：客户端侧边栏按账号过滤，
//     不克隆则新登录账号看不到当前账号的历史会话。
//
// 防御逻辑（对齐 WorkDaddy resolveAuthTarget 的校验思路）：
//   - 跨通道拒绝：官方当前登录与目标账号 realm 不同（国内/国际）时拒绝切换；
//   - 坏数据拒绝：官方登录文件存在但解析失败时不覆盖（防止毁掉现有登录）。
// ============================================================

// EventClientSwitch 客户端切换进度事件（step: backup/stop/write/start/done/error）
const EventClientSwitch = "clientswitch:progress"

// clientVerifyWaitAfterStart 切换后等客户端启动 + store/refresh 落盘的确认窗口。
// Electron 冷启动 + 读登录位 + token 刷新/落盘在真实机上可达 ~90s，20s 会过期导致
// 「假成功」：客户端稍后拒绝凭证并 clean()（写登标记 + 删登录文件）→ 登录随之失效。
const clientVerifyWaitAfterStart = 90 * time.Second

// clientSwitchWatchWindow 切换成功后的后台看护窗口。
// WorkBuddy 5.13+ 启动后会异步做「明文→密文迁移 + 首次 token 刷新」，实测存在内部两个认证
// 存储没同步上新令牌的情况：切换瞬间验证通过后约 30~60 秒，客户端自己刷新失败并登出
// （界面弹「登录已失效」）。看护窗口内监测登录位：一旦目标账号被登出，自动回滚到切换前的
// 登录备份并重启客户端；登录位稳定后则补存客户端刷新后的最新官方登录快照。
const clientSwitchWatchWindow = 90 * time.Second

// OfficialClientAuthFile 官方客户端当前实际读写的登录位路径。
//
// WorkBuddy 5.13.1+ 把登录位从「扩展数据目录/Data/Public/auth」迁移到了
// 「共享配置目录/auth」：<家目录>\.workbuddy\auth\workbuddy-desktop.info
// （可用 WORKBUDDY_CONFIG_DIR 覆盖）。迁移完成后旧位置的文件不再被读取——
// 旧实现一直写旧位置，导致切换后官方客户端仍然读它自己的新登录位（表现为原账号）。
// 判定口径对齐官方 resolveAuthFileForSyncRead：新位置有文件/登出标记、存在迁移标记
// （<新路径>.migrated）或旧位置不存在时用新位置，否则回退旧位置（兼容 5.13.0 及更早）。
func OfficialClientAuthFile() (string, error) {
	configRoot := strings.TrimSpace(os.Getenv("WORKBUDDY_CONFIG_DIR"))
	if configRoot == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		configRoot = filepath.Join(home, ".workbuddy")
	}
	newPath := filepath.Join(configRoot, "auth", "workbuddy-desktop.info")
	legacy, err := legacyOfficialClientAuthFile()
	if err != nil {
		return newPath, nil
	}
	return resolveOfficialAuthFilePath(newPath, legacy), nil
}

// legacyOfficialClientAuthFile 5.13.0 及更早版本的登录位（扩展数据目录/Data/Public/auth）。
func legacyOfficialClientAuthFile() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support",
			"CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"), nil
	case "windows":
		local, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(local, "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"), nil
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".config", "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"), nil
	}
}

// resolveOfficialAuthFilePath 判定新版（<配置目录>/auth）还是旧版登录位生效。
func resolveOfficialAuthFilePath(newPath, legacy string) string {
	hasState := func(p string) bool {
		return fileExists(p) || fileExists(p+".logged-out")
	}
	if hasState(newPath) || fileExists(newPath+".migrated") || !hasState(legacy) {
		return newPath
	}
	return legacy
}

// findOfficialClient 探测官方客户端（显式路径优先；macOS 扫描 /Applications）。
func findOfficialClient(explicit string) (bin string, appDir string, err error) {
	if p := strings.TrimSpace(explicit); p != "" {
		if st, serr := os.Stat(p); serr == nil && !st.IsDir() {
			return p, filepath.Dir(filepath.Dir(p)), nil
		}
		return "", "", fmt.Errorf("指定的客户端路径不存在: %s", p)
	}
	switch runtime.GOOS {
	case "darwin":
		matches, _ := filepath.Glob("/Applications/WorkBuddy*.app/Contents/MacOS/Electron")
		if len(matches) == 0 {
			return "", "", fmt.Errorf("未在 /Applications 下找到 WorkBuddy 客户端，可在设置中指定路径")
		}
		return matches[0], filepath.Dir(filepath.Dir(matches[0])), nil
	case "windows":
		local, e := os.UserCacheDir()
		if e != nil {
			return "", "", e
		}
		// 旧版安装器：%LocalAppData%\Programs\WorkBuddy*\WorkBuddy.exe
		// 新版安装器：%ProgramFiles%\WorkBuddy\WorkBuddy.exe（启动器，真实进程在 versions\<ver>\WorkBuddy-app.exe）
		var patterns []string
		patterns = append(patterns,
			filepath.Join(local, "Programs", "WorkBuddy*", "WorkBuddy.exe"),
			filepath.Join(local, "Programs", "WorkBuddy*", "WorkBuddy-app.exe"),
		)
		if pf := strings.TrimSpace(os.Getenv("ProgramFiles")); pf != "" {
			patterns = append(patterns,
				filepath.Join(pf, "WorkBuddy", "WorkBuddy.exe"),
				filepath.Join(pf, "WorkBuddy", "WorkBuddy-app.exe"),
			)
		}
		for _, pattern := range patterns {
			matches, _ := filepath.Glob(pattern)
			if len(matches) > 0 {
				return matches[0], filepath.Dir(matches[0]), nil
			}
		}
		return "", "", fmt.Errorf("未找到 WorkBuddy 客户端，可在设置中指定路径")
	default:
		return "", "", fmt.Errorf("当前平台（%s）暂不支持自动探测客户端，请手动指定", runtime.GOOS)
	}
}

// ClientSwitchPrecheck 切换前检查结果（前端据此渲染确认信息）
type ClientSwitchPrecheck struct {
	UID              string               `json:"uid"`
	Nickname         string               `json:"nickname"`
	TargetRealm      string               `json:"targetRealm"`
	OfficialAuthFile string               `json:"officialAuthFile"`
	OfficialExists   bool                 `json:"officialExists"`
	OfficialRealm    string               `json:"officialRealm"` // 当前官方登录区域（解析失败为空）
	ClientFound      bool                 `json:"clientFound"`
	ClientPath       string               `json:"clientPath"`
	ClientRunning    bool                 `json:"clientRunning"`
	BackupDir        string               `json:"backupDir"`
	CurrentUID       string               `json:"currentUid,omitempty"`    // 官方当前登录 uid（明文，取不到为空）
	LogoutMarker     bool                 `json:"logoutMarker"`            // 存在客户端登出标记（启动时会忽略登录文件）
	LocalSessions    int                  `json:"localSessions,omitempty"` // 当前账号可迁移的本地会话数
	Sessions         []ClientSessionBrief `json:"sessions,omitempty"`      // 当前账号可克隆的本地会话（供切号时勾选）
	Warnings         string               `json:"warnings,omitempty"`
}

// ClientSwitchPrecheck 切换前检查：目标账号、官方登录位状态、客户端探测。
func (s *Service) ClientSwitchPrecheck(uid string) (*ClientSwitchPrecheck, error) {
	pre := &ClientSwitchPrecheck{}
	acc, ok := s.FindAccount(uid)
	if !ok {
		return nil, fmt.Errorf("账号 %s 不存在", uid)
	}
	pre.UID, pre.Nickname, pre.TargetRealm = uid, acc.Nickname, acc.Realm

	authFile, err := OfficialClientAuthFile()
	if err != nil {
		return nil, err
	}
	pre.OfficialAuthFile = authFile
	if raw, err := os.ReadFile(authFile); err == nil {
		pre.OfficialExists = true
		pre.CurrentUID = clientSessionUID(raw)
		// 每次预检都顺手把官方登录位按账号留一份快照：官方客户端运行期间会持续刷新当前
		// 账号令牌（加密写回），这里持续刷新快照可保证之后切回该账号时拿到的是最新一代。
		s.saveOfficialSessionSnapshot(pre.CurrentUID, raw)
		if c, perr := ParseCredential(authFile, raw); perr == nil && c != nil {
			pre.OfficialRealm = c.Realm
		} else {
			pre.Warnings = joinWarn(pre.Warnings, "官方登录文件存在但无法解析——为保护现有登录，本次切换将拒绝执行")
		}
	}
	// 客户端登出时会留下 <登录位>.logged-out，启动恢复逻辑见到它就直接判未登录，
	// 因此切换必须顺手清理，否则写入的凭证永远不生效。
	pre.LogoutMarker = fileExists(officialAuthLogoutMarker(authFile))
	if pre.LogoutMarker {
		pre.Warnings = joinWarn(pre.Warnings, "官方客户端处于登出状态（存在登出标记），切换时会自动清理")
	}
	if pre.CurrentUID != "" && pre.CurrentUID != uid {
		pre.LocalSessions = clientLocalSessionCount(pre.CurrentUID)
		if pre.LocalSessions > 0 && !clientSessionCloneSupportedAt(workbuddyRoot()) {
			pre.Warnings = joinWarn(pre.Warnings,
				"客户端数据目录缺少 projects/ 或 sessions 表，本次切换不会克隆会话（目标账号看不到当前账号的历史会话）")
		}
		// 可勾选的会话清单（切号时由用户挑要复制哪些；上游默认是全量复制）
		if pre.LocalSessions > 0 {
			pre.Sessions = clientLocalSessionsAt(workbuddyRoot(), pre.CurrentUID)
		}
	}
	if pre.OfficialRealm != "" && pre.TargetRealm != "" &&
		switchChannel(pre.OfficialRealm) != switchChannel(pre.TargetRealm) {
		pre.Warnings = joinWarn(pre.Warnings, fmt.Sprintf(
			"跨通道切换：官方当前为%s版，目标账号为%s版，已拒绝（请先在官方客户端登录同通道账号）",
			switchChannelLabel(pre.OfficialRealm), switchChannelLabel(pre.TargetRealm)))
	}

	bin, _, ferr := findOfficialClient(s.GetConfig().Inject.ClientPath)
	if ferr == nil {
		pre.ClientFound, pre.ClientPath = true, bin
		pre.ClientRunning = clientProcessRunning(bin)
	} else {
		pre.Warnings = joinWarn(pre.Warnings, ferr.Error())
	}
	pre.BackupDir = s.clientSwitchBackupDir()
	return pre, nil
}

// switchChannel 切号通道归一：cn（账号池旧登录域 codebuddy.cn）与 workbuddy（WorkBuddy 5.13+
// 官方客户端登录域 workbuddy.cn）同属国内版通道，可以互相切换；只有跨到 global（国际版）才拒绝。
// 官方当前登录位按 domain 解析出 workbuddy，而账号池里的国内账号 realm 是 cn，直接比较字符串
// 会把「国内账号 ⇄ 官方客户端」误判成跨通道。
func switchChannel(realm string) string {
	if strings.EqualFold(strings.TrimSpace(realm), "global") {
		return "global"
	}
	return "cn"
}

// switchChannelLabel 通道的中文展示名（用于警告/报错文案）。
func switchChannelLabel(realm string) string {
	if switchChannel(realm) == "global" {
		return "国际"
	}
	return "国内"
}

func joinWarn(a, b string) string {
	if a == "" {
		return b
	}
	return a + "；" + b
}

func (s *Service) clientSwitchBackupDir() string {
	return filepath.Join(filepath.Dir(s.ConfigPath()), "clientswitch")
}

// ---------- 账号级官方登录快照（离开官方客户端时保存，用于切回时兜底） ----------
//
// 官方客户端以账号 A 登录期间会持续刷新 A 的令牌，只写回它自己的登录位（加密信封）；
// 账号池里 A 的副本从此落后一代，等到之后再切回 A 时 refresh token 已被服务端轮换作废。
// 因此在切走之前（客户端退出后）把当前登录位原文按 uid 存一份快照：
// 之后切回 A 时若池内刷新被拒，直接把这份官方原文写回登录位即可（令牌仍是官方加密格式，
// 只有官方客户端自己能解密，Muxoo-Bot 不做解密）。
func isSafeSnapshotUID(uid string) bool {
	if uid == "" || len(uid) > 128 {
		return false
	}
	for _, r := range uid {
		if r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			continue
		}
		return false
	}
	return true
}

func (s *Service) officialSessionSnapshotPath(uid string) string {
	return filepath.Join(s.clientSwitchBackupDir(), "sessions", uid+".info")
}

func (s *Service) saveOfficialSessionSnapshot(uid string, raw []byte) {
	if !isSafeSnapshotUID(uid) || len(raw) == 0 {
		return
	}
	p := s.officialSessionSnapshotPath(uid)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
	}
}

func (s *Service) loadOfficialSessionSnapshot(uid string) ([]byte, bool) {
	if !isSafeSnapshotUID(uid) {
		return nil, false
	}
	raw, err := os.ReadFile(s.officialSessionSnapshotPath(uid))
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	// 防串号：快照里记录的账号 uid 必须就是目标账号
	if clientSessionUID(raw) != uid {
		return nil, false
	}
	return raw, true
}

// workBuddyCredNewerThanSnapshot 账号的官方客户端域凭证（wbcreds/<uid>.json）是否比官方登录快照
// （clientswitch/sessions/<uid>.info）更新。
func (s *Service) workBuddyCredNewerThanSnapshot(uid string) bool {
	wbInfo, err := os.Stat(s.workBuddyCredPath(uid))
	if err != nil {
		return false
	}
	snapInfo, err := os.Stat(s.officialSessionSnapshotPath(uid))
	if err != nil {
		return false
	}
	return wbInfo.ModTime().After(snapInfo.ModTime())
}

// loadSwitchTargetCred 读取切号目标可用的官方域凭证：**有官方登录快照就优先快照**，即使
// wbcreds 更新时间更晚也不用 wbcreds。
//   - 快照是官方客户端自己刷新后的最新一代，写回它客户端可直接续上原有登录链；
//   - wbcreds（扫码得到的独立会话）一旦被写进登录位，客户端启动刷新就会轮换掉它的 RT，
//     使 wbcreds 变成失效旧一代。切号不消费 wbcreds，它才能留给账号任务/保活独立续期；
//   - 快照失效（verify 失败）时仍会自动回退用 wbcreds 重试，不影响可用性。
func (s *Service) loadSwitchTargetCred(uid string) (snapshot []byte, wb *UpstreamCred) {
	if raw, ok := s.loadOfficialSessionSnapshot(uid); ok {
		return raw, nil
	}
	if wb, _, err := s.LoadWorkBuddyClientCred(uid); err == nil && wb != nil {
		return nil, wb
	}
	return nil, nil
}

// workBuddyCredConsumedByClient 仅客户端账号的 wbcreds 是否已被官方客户端「消费」：
// wbcreds 存在，且该账号的官方登录快照比 wbcreds 更新（客户端用这份 wbcreds 登录后
// 刷新过令牌并写出新快照）。此时 wbcreds 里的 refresh token 很可能已被轮换失效，
// 保活/任务续期不应再拿它去刷新（否则会被 12153 拒绝并误标「需重新登录」）。
// 返回 (是否已消费, 快照修改时间)。
func (s *Service) workBuddyCredConsumedByClient(uid string) (bool, time.Time) {
	if !isSafeSnapshotUID(uid) {
		return false, time.Time{}
	}
	wbInfo, err := os.Stat(s.workBuddyCredPath(uid))
	if err != nil {
		return false, time.Time{}
	}
	snapPath := s.officialSessionSnapshotPath(uid)
	raw, err := os.ReadFile(snapPath)
	if err != nil || len(raw) == 0 || clientSessionUID(raw) != uid {
		return false, time.Time{}
	}
	snapInfo, err := os.Stat(snapPath)
	if err != nil {
		return false, time.Time{}
	}
	if snapInfo.ModTime().After(wbInfo.ModTime()) {
		return true, snapInfo.ModTime()
	}
	return false, time.Time{}
}

// officialClientRealmDomain 官方客户端当前登录位使用的认证域：
//   - 新版（5.13.1+，~/.workbuddy/auth）→ www.workbuddy.cn（以文件内 auth.domain 为准）
//   - 旧版（扩展数据目录）→ www.codebuddy.cn
//
// 账号池里的 CN 凭证是旧 codebuddy.cn 登录域的令牌；官方 5.13+ 改用 workbuddy.cn 域，
// 两个域的令牌互不认可。把池凭证写进新登录位，客户端启动能短暂显示账户，但自己刷新时
// 会在 workbuddy.cn 拿到 401 并在约 30 秒后自动登出，同时触发服务端 refresh token
// 复用检测把整条令牌家族作废（池内凭证也随之失效）。所以切换前必须校验登录域。
func officialClientRealmDomain(authFile string, raw []byte) string {
	if len(raw) > 0 {
		var doc struct {
			Auth struct {
				Domain string `json:"domain"`
			} `json:"auth"`
		}
		if json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.Auth.Domain) != "" {
			return strings.TrimSpace(doc.Auth.Domain)
		}
	}
	if legacy, err := legacyOfficialClientAuthFile(); err == nil && legacy != "" &&
		filepath.Clean(authFile) == filepath.Clean(legacy) {
		return "www.codebuddy.cn"
	}
	return "www.workbuddy.cn"
}

// switchLog 把切号关键步骤追加写到 <clientswitch>/switch.log，便于事后排查
// 「切了没生效 / 会话没复制 / 目标没匹配」这类只能看现场日志的问题。
func switchLog(dir, format string, args ...any) {
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "switch.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(time.Now().Format("2006-01-02 15:04:05.000 ") + fmt.Sprintf(format, args...) + "\n")
}

// officialAuthLogoutMarker 客户端登出标记路径（官方 asar：getLogoutMarkerPath = `${authFile}.logged-out`）。
// 客户端退出登录时写入，启动恢复时存在即忽略登录位文件。
func officialAuthLogoutMarker(authFile string) string {
	return authFile + ".logged-out"
}

// clearLogoutMarker 删除登出标记（及其 retire 残留），无标记时视为成功。
func clearLogoutMarker(authFile string) error {
	marker := officialAuthLogoutMarker(authFile)
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		return err
	}
	// retireLogoutMarker 会重命名为 <marker>.retired.<pid>.<uuid> 再删除，异常退出可能留残留
	if matches, err := filepath.Glob(marker + ".retired.*"); err == nil {
		for _, p := range matches {
			_ = os.Remove(p)
		}
	}
	return nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// clientLocalSessionCount 统计某账号名下可迁移的本地会话数（云端会话归服务端，不迁移）。
func clientLocalSessionCount(uid string) int {
	return clientLocalSessionCountAt(workbuddyDBPath(), uid)
}

func clientLocalSessionCountAt(dbPath, uid string) int {
	if uid == "" {
		return 0
	}
	if _, err := os.Stat(dbPath); err != nil {
		return 0
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(3000)")
	if err != nil {
		return 0
	}
	defer db.Close()
	var n int
	q := `SELECT COUNT(*) FROM sessions WHERE user_id = ? AND transport = 'local'`
	if columnExistsDB(db, "sessions", "deleted_at") {
		q += ` AND deleted_at IS NULL`
	}
	// 已归档的会话 WorkBuddy 侧边栏不显示，不算「可迁移的会话」
	if columnExistsDB(db, "sessions", "status") {
		q += ` AND status != 'archived'`
	}
	if err := db.QueryRow(q, uid).Scan(&n); err != nil {
		return 0
	}
	return n
}

// migrateClientSessions 旧实现（把 fromUID 名下的本地会话改归属到 toUID）已被
// 会话克隆取代：改归属会把源账号会话整批搬走，切回来就没了。克隆实现见
// clientsession_clone.go 的 cloneClientSessions —— 源账号原样保留，只给目标账号
// 一份新 id 的副本（正文 jsonl + sessions 行 + edge-sync 云端映射）。

// ClientSwitchAccount 执行切换四步流水线，每步发进度事件。同步执行（整体约 5-10 秒）。
//
// 会话克隆沿用上游默认：把当前账号名下的本地会话全部克隆一份给目标账号。
func (s *Service) ClientSwitchAccount(uid string) error {
	return s.clientSwitchAccount(uid, nil)
}

// ClientSwitchAccountWithSessions 执行切换，但只克隆 sessionIds 指定的会话。
//
// sessionIds 为空（一个都没勾）时**不复制任何会话**：目标账号看不到源账号的历史，
// 但也不会产生副本——这正是「切号时复制我勾选的会话」要的语义。
func (s *Service) ClientSwitchAccountWithSessions(uid string, sessionIds []string) error {
	selected := map[string]bool{}
	for _, id := range sessionIds {
		if id != "" {
			selected[id] = true
		}
	}
	return s.clientSwitchAccount(uid, selected)
}

// clientSwitchAccount 切换流水线实现。selected 为 nil = 全量克隆；
// 非 nil 时只克隆白名单内的会话（空白名单 = 不克隆）。
func (s *Service) clientSwitchAccount(uid string, selected map[string]bool) error {
	// 切号是「停客户端 → 克隆会话 → 改写登录位 → 启动 → 验证」的多步流程，期间用户
	// 重复点击会并发改写登录位/反复停启客户端：前一次的重试会把后一次写的登录位报成
	// 「被改写成别的账号」，两次的验证/回滚互相踩，表现为「点很多次才成功」。这里加互斥锁。
	if !s.switchBusy.CompareAndSwap(false, true) {
		return fmt.Errorf("已有一次账号切换正在进行中，请等待它完成，不要重复点击（进度可看界面步骤提示）")
	}
	defer s.switchBusy.Store(false)

	acc, ok := s.FindAccount(uid)
	if !ok {
		return fmt.Errorf("账号 %s 不存在", uid)
	}
	pre, err := s.ClientSwitchPrecheck(uid)
	if err != nil {
		return err
	}
	if strings.Contains(pre.Warnings, "拒绝") {
		return fmt.Errorf("%s", pre.Warnings)
	}
	if !pre.ClientFound {
		return fmt.Errorf("未找到官方客户端，无法切换")
	}

	switchStep := func(step, message string) {
		EmitEvent(EventClientSwitch, map[string]any{"step": step, "uid": uid, "message": message})
	}

	logDir := s.clientSwitchBackupDir()
	if selected == nil {
		switchLog(logDir, "start target=%s(%s) currentUID=%s clientRunning=%v clientFound=%v localSessions=%d preSessions=%d selected=[ALL]",
			uid, acc.Nickname, pre.CurrentUID, pre.ClientRunning, pre.ClientFound, pre.LocalSessions, len(pre.Sessions))
	} else {
		keys := make([]string, 0, len(selected))
		for k := range selected {
			keys = append(keys, k)
		}
		switchLog(logDir, "start target=%s(%s) currentUID=%s clientRunning=%v clientFound=%v localSessions=%d preSessions=%d selected=%d ids=%v",
			uid, acc.Nickname, pre.CurrentUID, pre.ClientRunning, pre.ClientFound, pre.LocalSessions, len(pre.Sessions), len(keys), keys)
	}

	// 目标账号 == 官方登录位当前账号：不需要刷新池凭证、也不需要重写登录文件
	// （官方登录位里的令牌才是该账号最新一代；用池里的旧副本重写反而会把它降级）。
	// 只需确保客户端以该账号重启即可——否则「已经是这个账号」也会因池副本失效而报错。
	sameAccount := pre.CurrentUID != "" && pre.CurrentUID == uid

	curRaw, _ := os.ReadFile(pre.OfficialAuthFile)
	authDomain := officialClientRealmDomain(pre.OfficialAuthFile, curRaw)

	// 0. 决定本次写入的凭证来源（优先级从高到低）：
	//   a) 目标账号 == 官方当前账号：直接用官方登录位，不刷新不重写；
	//   b) 目标账号有「官方登录快照」（最后一次离开官方客户端时保存的原文，令牌是官方登录域
	//      当前一代）：直接写回快照，完全不动账号池凭证；**有快照时始终优先快照**，即使 wbcreds
	//      更新也不用它——切号不消费 wbcreds，让它留给账号任务/保活独立续期；
	//   c) 目标账号有「官方客户端域凭证」（wbcreds/<uid>.json，由 Muxoo 的「官方客户端」扫码通道
	//      在 workbuddy.cn 域签发）：没有快照（首次切过去）或快照验证失败重试时使用；
	//   d) 账号池凭证：仅当它的登录域与官方客户端当前登录域一致时才可用（旧版客户端 5.13.0-）；
	//      域不一致直接拒绝——WorkBuddy 5.13+ 已改用 workbuddy.cn 域，池里的旧域令牌写进去会
	//      先显示登录成功、约 30 秒后被客户端自动注销，还会因 RT 复用把池凭证一并作废。
	var cred *UpstreamCred
	var snapshotPayload []byte // 非空 = 直接写回该账号的官方登录快照原文
	credSource := ""
	snapRaw, wbCred := s.loadSwitchTargetCred(uid)
	useSnapshot := func() {
		snapshotPayload = snapRaw
		credSource = "snapshot"
		switchLog(logDir, "cred source=snapshot target=%s bytes=%d", uid, len(snapRaw))
		switchStep("refresh", "使用该账号上次离开官方客户端时保存的登录快照（无需刷新账号池凭证）")
	}
	if sameAccount {
		switchStep("refresh", "目标账号已是官方客户端当前登录账号，跳过凭证刷新与登录位重写")
	} else if snapRaw != nil {
		if s.workBuddyCredNewerThanSnapshot(uid) {
			switchLog(logDir, "cred prefer snapshot over newer wbcreds target=%s", uid)
		}
		useSnapshot()
	} else if wbCred != nil {
		if wbCred.UID != "" && wbCred.UID != uid {
			return fmt.Errorf("官方客户端授权凭证属于账号 %s，与目标账号 %s 不一致，请重新扫码授权", wbCred.UID, uid)
		}
		cred = wbCred
		if pre.CurrentUID == "" {
			credSource = "wbcreds-no-current"
			switchLog(logDir, "cred source=wbcreds(no-current) target=%s domain=%s expiresAt=%d", uid, wbCred.Domain, wbCred.ExpiresAtUnix)
			switchStep("refresh", "官方客户端当前未登录，使用该账号的官方客户端授权凭证（workbuddy.cn 域）恢复登录")
		} else {
			credSource = "wbcreds"
			switchLog(logDir, "cred source=wbcreds target=%s domain=%s expiresAt=%d", uid, wbCred.Domain, wbCred.ExpiresAtUnix)
			switchStep("refresh", "使用该账号的官方客户端授权凭证（workbuddy.cn 域）")
		}
	} else {
		switchStep("refresh", "刷新账号凭证（写入前先续期，拿到未被客户端侧轮换作废的最新令牌）")
		cred, err = LoadUpstreamCred(s.AuthDir(), acc.Credential)
		if err != nil {
			return fmt.Errorf("读取账号凭证失败: %w", err)
		}
		if cred.Domain != "" && authDomain != "" && !strings.EqualFold(cred.Domain, authDomain) {
			switchLog(logDir, "reject realm mismatch target=%s credDomain=%s officialDomain=%s wbcreds=false snapshot=false", uid, cred.Domain, authDomain)
			return fmt.Errorf("账号 %s 还没有可用的官方客户端登录凭证：账号池凭证属于 %s 登录域，而官方客户端使用 %s 登录域（WorkBuddy 5.13+ 已改用新域）。"+
				"请在 Muxoo-Bot 账号页点【接入账号】→【官方客户端（WorkBuddy 5.13+）】，用该账号扫码授权一次后再切换"+
				"（账号池凭证如已失效，请在【接入账号】→【国内版】另行重新扫码授权）", acc.Nickname, cred.Domain, authDomain)
		}
		if fresh, rerr := s.gateway.up.refreshToken(cred); rerr == nil {
			if serr := SaveUpstreamCred(s.AuthDir(), acc.Credential, fresh); serr != nil {
				return fmt.Errorf("续期后的凭证写回失败: %w", serr)
			}
			cred = fresh
			switchLog(logDir, "cred source=pool-refresh target=%s domain=%s", uid, cred.Domain)
			s.Store().MutateAccountState(uid, func(st *AccountState) {
				st.LastActivity = Now()
				st.NeedsRelogin = false
				st.Note = ""
			})
		} else if isReloginRequired(rerr) {
			s.Store().MutateAccountState(uid, func(st *AccountState) {
				st.NeedsRelogin = true
				st.Note = "refresh token 被服务端拒绝，需重新授权登录"
			})
			EmitEvent(EventAccountStatus, map[string]any{"uid": uid, "status": "relogin"})
			switchLog(logDir, "reject pool refresh target=%s err=%v", uid, rerr)
			return fmt.Errorf("账号 %s 的凭证已失效（refresh token 被服务端拒绝），已标记为「需重新登录」："+
				"请先在 Muxoo-Bot 重新扫码授权该账号后再切换", acc.Nickname)
		} else {
			// 网络等临时故障不阻断，按现有凭证继续（与旧行为一致）；若凭证确实已死，
			// verify 阶段会暴露并自动回滚登录位。
			switchLog(logDir, "pool refresh transient err target=%s err=%v", uid, rerr)
			switchStep("refresh", "凭证自动续期未成功（"+rerr.Error()+"），按现有凭证继续")
		}
	}

	// 1. 备份官方当前登录文件
	switchStep("backup", "备份官方当前登录文件")
	backup := ""
	if pre.OfficialExists {
		raw, err := os.ReadFile(pre.OfficialAuthFile)
		if err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("读取官方登录文件失败: %w", err)
			}
			// 上次失败的 clean() 或客户端自行登出都可能已删掉登录文件，没有可备份的就跳过
			switchStep("backup", "官方登录文件已不存在，跳过备份")
			raw = nil
		}
		if raw != nil {
			dir := s.clientSwitchBackupDir()
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("创建备份目录失败: %w", err)
			}
			backup = filepath.Join(dir, fmt.Sprintf("backup-%s.info", time.Now().Format("20060102-150405")))
			if err := os.WriteFile(backup, raw, 0o600); err != nil {
				return fmt.Errorf("写入备份失败: %w", err)
			}
		}
	}

	// 2. 退出官方客户端
	// 即使预检显示「未运行」也再停一次：进程枚举在 Electron 启动/退出瞬间可能瞬时漏报，
	// 只要客户端还活着，它监听到登录位被改写就会自行刷新/登出（删登录位 + 写登出标记），
	// 把正在进行的克隆和登录位写入全部打乱。stopOfficialClient 对「没有进程」是幂等的。
	wasRunning := pre.ClientRunning || clientProcessRunning(pre.ClientPath)
	switchStep("stop", "退出官方客户端（请先确认已保存工作内容）")
	if err := stopOfficialClient(pre.ClientPath, pre.ClientPath); err != nil {
		switchLog(logDir, "stop failed path=%s err=%v", pre.ClientPath, err)
		return fmt.Errorf("退出客户端失败: %w", err)
	}
	switchLog(logDir, "stop done path=%s preRunning=%v detectedRunning=%v", pre.ClientPath, pre.ClientRunning, wasRunning)
	time.Sleep(1500 * time.Millisecond)

	// 2.1 退出后再读一次登录位：客户端退出前可能刚刷新过令牌（落盘），此时文件里才是
	// 当前账号最新一代。做两件事：
	//   - 覆盖本次备份（verify 失败回滚时回到最新令牌，而不是停止前的旧一代）；
	//   - 给当前账号留一份官方登录快照（之后切回它时若池内凭证已失效，可直接写回快照）。
	if !sameAccount {
		if latestRaw, rerr := os.ReadFile(pre.OfficialAuthFile); rerr == nil && len(latestRaw) > 0 {
			if curUID := clientSessionUID(latestRaw); curUID != "" && curUID != uid {
				s.saveOfficialSessionSnapshot(curUID, latestRaw)
				switchLog(logDir, "snapshot saved uid=%s bytes=%d", curUID, len(latestRaw))
				if backup != "" {
					if werr := os.WriteFile(backup, latestRaw, 0o600); werr != nil {
						return fmt.Errorf("更新登录位备份失败: %w", werr)
					}
				}
			}
		}
	}

	// 2.2 停客户端后再确认一次当前账号：预检时登录位可能正处于客户端删除/重写窗口而读不到
	// uid，会把「切到当前已登录的账号」误判为换号，拿可能已过期的旧快照重写登录位
	// （旧快照刷新 401 → 客户端登出 → 界面显示需要重新登录）。
	// 若此刻登录位 uid 就是目标账号，按同账号处理：不克隆、不重写登录位，只清标记并启动。
	if !sameAccount {
		if raw, rerr := os.ReadFile(pre.OfficialAuthFile); rerr == nil && len(raw) > 0 && clientSessionUID(raw) == uid {
			sameAccount = true
			snapshotPayload = nil
			cred = nil
			credSource = "same-after-stop"
			switchLog(logDir, "same account confirmed after stop uid=%s -> skip rewrite/clone", uid)
			switchStep("refresh", "退出客户端后确认官方登录位已是目标账号，跳过凭证写入与会话克隆")
		}
	}

	// 3. 保留会话：先克隆会话、再改写登录位（顺序很重要）。
	//   - 克隆期间登录位仍保持为当前账号原文：即使还有残留客户端进程，它也不会因为
	//     「登录位变成别的账号」而立即自行刷新/登出（删登录位 + 写登出标记），把克隆/写入打乱；
	//   - 克隆失败时登录位尚未改动，重新打开客户端即可恢复原状。
	// 把当前账号名下的本地会话克隆一份给目标账号（新 id + 正文 + 云端映射），
	// 源账号会话原样保留——否则切换后侧边栏按 user_id 过滤，原账号的历史会话全部不可见；
	// 而「改归属」式迁移会让源账号永久失去这些会话。
	//
	// selected != nil 时只复制用户勾选的会话；空白名单 = 一个都不复制。
	if !sameAccount && pre.CurrentUID != "" && pre.CurrentUID != uid && pre.LocalSessions > 0 {
		want := pre.LocalSessions
		all := selected == nil
		if !all {
			want = len(selected)
		}
		if want == 0 {
			switchStep("sessions", "本次切换不复制会话（未勾选任何会话）")
		} else if all {
			switchStep("sessions", fmt.Sprintf("克隆当前账号的 %d 个会话到 %s（源账号会话保留）", want, acc.Nickname))
		} else {
			switchStep("sessions", fmt.Sprintf("克隆勾选的 %d 个会话到 %s（源账号会话保留）", want, acc.Nickname))
		}
		copied, synced, merr := s.cloneClientSessions(pre.CurrentUID, uid, selected)
		switchLog(logDir, "clone from=%s to=%s selected=%d -> copied=%d synced=%d err=%v", pre.CurrentUID, uid, len(selected), copied, synced, merr)
		if merr != nil {
			_ = startOfficialClient(pre.ClientPath, s.GetConfig().Inject.Port)
			return fmt.Errorf("克隆会话失败（登录位未改动，客户端已重新打开）: %w", merr)
		}
		switch {
		case copied > 0 && synced > 0:
			switchStep("sessions", fmt.Sprintf("已克隆 %d 个会话，并把 %d 个会话的最新内容同步回原会话", copied, synced))
		case synced > 0:
			switchStep("sessions", fmt.Sprintf("已把 %d 个会话的最新内容同步回原会话", synced))
		default:
			switchStep("sessions", fmt.Sprintf("已克隆 %d 个会话", copied))
		}
	}

	// 4. 写入目标账号凭证到官方登录位（原子写）
	// v5.6+ 走嵌套 session（auth/account），凭证保护策略为 fields/files 时官方按 $wbEncrypted
	// 加密信封读取，明文值官方 codec 也兼容（decodeString 对字符串原样透传）。
	// 不能直接把池扁平文件塞过去，否则 session.auth?.accessToken 为空、被判定为未登录。
	// 注意用第 0 步续期后的 cred，而非重新读池文件。
	// sameAccount 时官方登录位本身已是目标账号最新凭证，不重写（也避免把官方加密文件降级）。
	if !sameAccount {
		switchStep("write", fmt.Sprintf("写入账号 %s 的登录凭证（嵌套 session）", acc.Nickname))
		payload := snapshotPayload
		if len(payload) == 0 {
			payload, err = buildOfficialAuthFile(cred, acc.Nickname)
			if err != nil {
				return fmt.Errorf("构造官方登录文件失败: %w", err)
			}
		}
		if err := writeOfficialAuthFile(pre.OfficialAuthFile, payload); err != nil {
			return err
		}
	}

	// 4.1 清理登出标记：客户端退出登录会写 <登录位>.logged-out，启动恢复时
	// 只要它存在就直接判未登录（log: Auth logout marker found, ignoring stored session），
	// 不清理的话本节写入的凭证永远不会生效。
	if err := clearLogoutMarker(pre.OfficialAuthFile); err != nil {
		return fmt.Errorf("清理登录登出标记失败: %w", err)
	}

	// 5. 重新启动客户端（带 CDP 端口，避免切换后再次注入时强杀）
	switchStep("start", "重新启动官方客户端")
	if err := startOfficialClient(pre.ClientPath, s.GetConfig().Inject.Port); err != nil {
		return fmt.Errorf("启动客户端失败: %w（登录文件已写入，可手动打开客户端）", err)
	}
	// 6. 确认登录真的生效：客户端启动后会自己 store()/refresh()，
	// 若凭证不被接受（刷新 401），它会立刻 clean() 并重新写登出标记——
	// 只看「进程起来了」就报成功，正是「写了文件但界面仍未登录」的来源。
	//
	// 窗口不能再固定成 20s：Electron 冷启动 + 读登录位 + store/refresh 落盘
	// 在真实机上经常要 >20s（实测登录态写入后客户端在 ~90s 才落登标记/清理凭证），
	// 窗口内未看到标记就判定成功会把「切换成功」误报为成功——客户端随后拒绝凭证、
	// clean() 写登标记并删登录文件，表现为「设置客户端登录 → 失效」。
	switchStep("verify", "确认客户端登录态")
	if err := verifyClientSession(pre.OfficialAuthFile, uid, clientVerifyWaitAfterStart); err != nil {
		// 快照写回失败（快照里的令牌在官方客户端后续刷新中被轮换，或用户在官方客户端手动
		// 登录过其他账号，旧会话已被服务端撤销）：若该账号有「官方客户端域凭证」，
		// 自动改用它重试一次，避免用户再手动操作一遍。
		if credSource == "snapshot" {
			if wb, _, werr := s.LoadWorkBuddyClientCred(uid); werr == nil && wb != nil {
				switchStep("verify", "登录快照已失效，改用该账号的官方客户端授权凭证重试")
				switchLog(logDir, "snapshot rejected, retry wbcreds target=%s", uid)
				if retryErr := s.retrySwitchWithWorkBuddyCred(pre, acc, uid); retryErr == nil {
					return nil
				} else {
					switchLog(logDir, "wbcreds retry failed target=%s err=%v", uid, retryErr)
					err = fmt.Errorf("%w；改用官方客户端授权凭证重试也失败：%v", err, retryErr)
				}
			}
		}
		// 回滚：客户端拒绝了写入的凭证并 clean()（删登录文件 + 写登出标记），若把客户端
		// 留在登出态，用户下次打开就是未登录，且此时登录位已无可再备份的内容。恢复切换前
		// 的备份（客户端自己刷新过的最新一代令牌）并清掉登出标记，重启后即回到切换前登录。
		switchStep("verify", "客户端拒绝了写入的凭证，正在回滚到切换前的登录（"+err.Error()+"）")
		_ = stopOfficialClient(pre.ClientPath, pre.ClientPath)
		if rberr := rollbackOfficialAuth(pre.OfficialAuthFile, backup); rberr != nil {
			return fmt.Errorf("登录文件已写入，但客户端启动后仍未登录：%w；自动回滚失败（备份在 %s，可手工恢复）: %w",
				err, s.clientSwitchBackupDir(), rberr)
		}
		_ = startOfficialClient(pre.ClientPath, s.GetConfig().Inject.Port)
		hint := ""
		if credSource == "snapshot" || credSource == "wbcreds" {
			hint = "；该账号的登录凭证已失效，请在 Muxoo-Bot 账号页点【接入账号】→【官方客户端（WorkBuddy 5.13+）】重新扫码授权该账号"
		}
		return fmt.Errorf("登录文件已写入，但客户端启动后仍未登录：%w；已回滚到切换前状态并重启客户端（备份在 %s）%s",
			err, s.clientSwitchBackupDir(), hint)
	}
	s.clearAccountReloginAfterLogin(uid)
	// 切换成功：客户端此时可能已把登录位改写为它自己刷新后的最新一代（加密信封），
	// 立即抓一份作为该账号的登录快照，供下次切回使用。
	if raw, rerr := os.ReadFile(pre.OfficialAuthFile); rerr == nil && len(raw) > 0 {
		s.saveOfficialSessionSnapshot(uid, raw)
		switchLog(logDir, "snapshot post-success uid=%s bytes=%d source=%s", uid, len(raw), credSource)
	}
	switchStep("done", "切换完成，客户端已以 "+acc.Nickname+" 的身份登录")
	s.Store().Audit("client.switch", uid, "official="+pre.OfficialAuthFile+" source="+credSource)
	// 后台看护：等客户端完成首次刷新后补存快照；若目标账号随即被客户端登出，自动回滚到切换前登录
	go s.watchSwitchedSession(uid, pre.OfficialAuthFile, backup, credSource, logDir)
	return nil
}

// watchSwitchedSession 切换成功后的后台看护（不阻塞切换返回）：
//  1. 登录位稳定后（客户端完成明文→密文迁移与首次 token 刷新）补存该账号的官方登录快照——
//     verify 的提前成功只等到第一次改写（常是迁移），此时刷新可能还没写回，立即存的快照可能是旧一代；
//  2. 看护窗口内若目标账号被客户端自行登出（出现登出标记/登录位被删/被改写成别的账号），
//     自动回滚到切换前的登录备份并重启客户端，避免用户停留在「登录已失效」界面。
func (s *Service) watchSwitchedSession(uid, authFile, backup, credSource, logDir string) {
	s.watchSwitchedSessionFor(uid, authFile, backup, credSource, logDir, clientSwitchWatchWindow)
}

func (s *Service) watchSwitchedSessionFor(uid, authFile, backup, credSource, logDir string, window time.Duration) {
	deadline := time.Now().Add(window)
	var lastSize, lastMod int64 = -1, -1
	var stableSince time.Time
	settled := false
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		// 用户又发起了新的切换：让位给新切换，不再看护
		if s.switchBusy.Load() {
			return
		}
		reason := ""
		if fileExists(officialAuthLogoutMarker(authFile)) {
			reason = "客户端写入登出标记"
		} else if raw, rerr := os.ReadFile(authFile); rerr != nil || len(raw) == 0 {
			reason = "登录位被删除"
		} else if got := clientSessionUID(raw); got != "" && got != uid {
			reason = "登录位被改写成账号 " + got
		} else if st, serr := os.Stat(authFile); serr == nil {
			if st.Size() == lastSize && st.ModTime().UnixNano() == lastMod {
				if !stableSince.IsZero() && time.Since(stableSince) >= 3*time.Second && !settled {
					settled = true
					s.saveOfficialSessionSnapshot(uid, raw)
					switchLog(logDir, "post-switch snapshot settled uid=%s bytes=%d", uid, len(raw))
				}
			} else {
				lastSize, lastMod = st.Size(), st.ModTime().UnixNano()
				stableSince = time.Now()
				settled = false
			}
		}
		if reason != "" {
			s.recoverAfterPostSwitchLogout(uid, authFile, backup, credSource, logDir, reason)
			return
		}
	}
	// 窗口结束：补存最终稳定的登录位（若仍属于目标账号）
	if raw, rerr := os.ReadFile(authFile); rerr == nil && len(raw) > 0 && clientSessionUID(raw) == uid &&
		!fileExists(officialAuthLogoutMarker(authFile)) {
		s.saveOfficialSessionSnapshot(uid, raw)
	}
}

// recoverAfterPostSwitchLogout 切换成功后目标账号又被客户端自行登出时的自动回滚：
// 停客户端 → 写回切换前的登录备份（backup 为空则清理）→ 清登出标记 → 重启客户端 →
// 把目标账号标记为「需重新登录」并通知界面。
func (s *Service) recoverAfterPostSwitchLogout(uid, authFile, backup, credSource, logDir, reason string) {
	// 与手动切换互斥；拿不到锁说明用户正在切换，交给新切换处理
	if !s.switchBusy.CompareAndSwap(false, true) {
		return
	}
	defer s.switchBusy.Store(false)
	// 二次确认：可能刚好已被恢复/改写
	if raw, rerr := os.ReadFile(authFile); rerr == nil && len(raw) > 0 &&
		clientSessionUID(raw) == uid && !fileExists(officialAuthLogoutMarker(authFile)) {
		return
	}
	switchLog(logDir, "post-switch logout uid=%s source=%s reason=%s backup=%s", uid, credSource, reason, backup)
	bin, _, ferr := findOfficialClient(s.GetConfig().Inject.ClientPath)
	if ferr == nil {
		_ = stopOfficialClient(bin, bin)
		time.Sleep(1200 * time.Millisecond)
	}
	if rberr := rollbackOfficialAuth(authFile, backup); rberr != nil {
		switchLog(logDir, "post-switch rollback failed uid=%s err=%v", uid, rberr)
		return
	}
	// 目标账号的客户端登录凭证已被客户端注销：标记「需重新登录」，提示用户重新扫码授权
	s.Store().MutateAccountState(uid, func(st *AccountState) {
		st.NeedsRelogin = true
		st.Note = "切换到该账号后客户端登录态失效（" + reason + "），请重新扫码授权该账号"
	})
	EmitEvent(EventAccountStatus, map[string]any{"uid": uid, "status": "relogin"})
	if ferr == nil {
		_ = startOfficialClient(bin, s.GetConfig().Inject.Port)
	}
	msg := "目标账号登录态在客户端刷新后失效（" + reason + "），已自动切回切换前的账号；请重新扫码授权该账号后再切换"
	if backup == "" {
		msg = "目标账号登录态在客户端刷新后失效（" + reason + "），已清理失效登录；请重新扫码授权该账号后再切换"
	}
	switchLog(logDir, "post-switch rollback done uid=%s backup=%s", uid, backup)
	EmitEvent(EventClientSwitch, map[string]any{"step": "error", "uid": uid, "message": msg})
}

// retrySwitchWithWorkBuddyCred 快照失效时的自动重试：用账号的官方客户端域凭证
// （wbcreds，workbuddy.cn 域）重写登录位并重启客户端、确认登录成功。
// clearAccountReloginAfterLogin 客户端登录验证成功后清除该账号此前残留的「需重新登录」标记。
// 典型场景：旧凭证刷新被拒（12153）时标了 needsRelogin，后来通过快照/wbcreds 切换或重新授权
// 已成功登录，但旧实现只在池凭证续期分支清标记，导致账号一直显示「需重新登录」。
func (s *Service) clearAccountReloginAfterLogin(uid string) {
	s.Store().MutateAccountState(uid, func(st *AccountState) {
		st.NeedsRelogin = false
		st.Note = ""
	})
	EmitEvent(EventAccountStatus, map[string]any{"uid": uid, "status": "online"})
}

func (s *Service) retrySwitchWithWorkBuddyCred(pre *ClientSwitchPrecheck, acc Account, uid string) error {
	wb, _, err := s.LoadWorkBuddyClientCred(uid)
	if err != nil || wb == nil {
		return fmt.Errorf("读取官方客户端授权凭证失败: %v", err)
	}
	if wb.UID != "" && wb.UID != uid {
		return fmt.Errorf("官方客户端授权凭证属于账号 %s，与目标账号不一致", wb.UID)
	}
	// 客户端此时可能仍在运行（登录失败后写登出标记），先彻底停掉再重写登录位
	_ = stopOfficialClient(pre.ClientPath, pre.ClientPath)
	time.Sleep(1200 * time.Millisecond)
	payload, err := buildOfficialAuthFile(wb, acc.Nickname)
	if err != nil {
		return fmt.Errorf("构造官方登录文件失败: %w", err)
	}
	if err := writeOfficialAuthFile(pre.OfficialAuthFile, payload); err != nil {
		return err
	}
	if err := clearLogoutMarker(pre.OfficialAuthFile); err != nil {
		return fmt.Errorf("清理登录登出标记失败: %w", err)
	}
	if err := startOfficialClient(pre.ClientPath, s.GetConfig().Inject.Port); err != nil {
		return fmt.Errorf("启动客户端失败: %w", err)
	}
	if err := verifyClientSession(pre.OfficialAuthFile, uid, clientVerifyWaitAfterStart); err != nil {
		return err
	}
	s.clearAccountReloginAfterLogin(uid)
	if raw, rerr := os.ReadFile(pre.OfficialAuthFile); rerr == nil && len(raw) > 0 {
		s.saveOfficialSessionSnapshot(uid, raw)
	}
	EmitEvent(EventClientSwitch, map[string]any{
		"step": "done", "uid": uid,
		"message": "切换完成（使用官方客户端授权凭证），客户端已以 " + acc.Nickname + " 的身份登录",
	})
	s.Store().Audit("client.switch", uid, "official="+pre.OfficialAuthFile+" source=wbcreds-retry")
	return nil
}

// writeOfficialAuthFile 原子写入官方登录位（临时文件 + rename）。
func writeOfficialAuthFile(path string, payload []byte) error {
	tmp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("创建登录目录失败: %w", err)
	}
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return fmt.Errorf("写入登录文件失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("替换登录文件失败: %w", err)
	}
	return nil
}

// rollbackOfficialAuth 把官方登录位恢复到切换前状态并清掉登出标记，供 verify 失败后
// 自动回滚（此时客户端已退出、登录位里是刚被拒绝的凭证）：
//   - backup 非空：写回备份原文（那是客户端自己刷新过的最新一代令牌）；
//   - backup 为空：切换前本来就没有登录文件，删掉本次写入的即可回到原状。
//
// 两种情况都要清登出标记：切换流程 3.2 已把它清掉，回滚后残留会掩盖恢复出的登录。
func rollbackOfficialAuth(authFile, backup string) error {
	if backup == "" {
		if err := os.Remove(authFile); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else {
		raw, err := os.ReadFile(backup)
		if err != nil {
			return err
		}
		tmp := authFile + ".tmp"
		if err := os.WriteFile(tmp, raw, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, authFile); err != nil {
			return err
		}
	}
	return clearLogoutMarker(authFile)
}

// verifyClientSession 在客户端重启后核对登录态。
// 两个可靠信号：
//   - 失败：客户端拒绝该凭证时会在启动阶段 clean() 并写回 <登录位>.logged-out；
//   - 成功：客户端接受凭证并完成首次刷新/落盘后会把登录位重写（带新令牌、mtime/大小变化），
//     文件仍属于目标账号。观察到重写后再等 1.5 秒确认没有登出标记即可提前判定成功
//     （把固定等满 90 秒缩短到通常 10~15 秒，避免用户等待期间重复点击造成并发冲突）。
//
// 到 wait 结束仍无任何信号时沿用原判据视为成功（客户端可能一直不重写文件）。
func verifyClientSession(authFile, uid string, wait time.Duration) error {
	type fileSnap struct {
		exists bool
		size   int64
		modNs  int64
	}
	snap := func() fileSnap {
		st, err := os.Stat(authFile)
		if err != nil {
			return fileSnap{}
		}
		return fileSnap{exists: true, size: st.Size(), modNs: st.ModTime().UnixNano()}
	}
	base := snap()
	changedAt := time.Time{}
	deadline := time.Now().Add(wait)
	for {
		if fileExists(officialAuthLogoutMarker(authFile)) {
			return fmt.Errorf("客户端启动后重新出现登出标记（accessToken/refreshToken 被拒绝或已过期）")
		}
		if raw, err := os.ReadFile(authFile); err == nil {
			// 客户端把文件改写成了别的账号，说明有另一个会话覆盖了本次写入
			if got := clientSessionUID(raw); got != "" && got != uid {
				return fmt.Errorf("登录位被改写成账号 %s", got)
			}
			cur := snap()
			if cur.exists && (cur.modNs != base.modNs || cur.size != base.size) {
				if changedAt.IsZero() {
					changedAt = time.Now()
				}
				if time.Since(changedAt) >= 1500*time.Millisecond {
					return nil
				}
			}
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// buildOfficialAuthFile 从池里的 UpstreamCred 构造 WorkBuddy v5.6+ 客户端期望的
// 嵌套 session 认证文件内容。Pool 凭证本身是扁平（OAuthCredentialJSON 形态）或嵌套，
// 经 LoadUpstreamCred 抽出统一字段后再按官方 schema 重组。
//
// 字段集对齐 WorkBuddy 真机 backup（Data/Public/auth 下历史 .info），关键差异是：
//   - auth.expiresAt / auth.refreshExpiresAt / auth.lastRefreshTime 单位是毫秒，
//     池里是秒（Unix），写入要 × 1000；
//   - refreshExpiresIn / expiresIn 单位是秒；
//   - 加密信封（$wbEncrypted）由官方在凭证保护策略为 fields/files 时自行生成，
//     Muxoo-Bot 拿不到 safeStorage key，因此不写加密字段，让官方按 off 策略直接吃 plaintext。
//
// nickname 单独传入：LoadUpstreamCred 不解 token payload，取自账号视图，避免重复解析。
// 派生字段（sessionState / scope / notBeforePolicy）按官方历史 backup 的口径填——
// 官方客户端首次读 session 不会校验这些，但留齐可避免后续版本差异打回。
func buildOfficialAuthFile(cred *UpstreamCred, nickname string) ([]byte, error) {
	if cred == nil {
		return nil, fmt.Errorf("凭证为空")
	}
	if strings.TrimSpace(cred.AccessToken) == "" {
		return nil, fmt.Errorf("凭证缺少 accessToken")
	}
	now := time.Now()
	nowSec := now.Unix()
	nowMs := now.UnixMilli()

	// refreshToken / accessToken 有效期都靠 accessToken.expiresAt 兜底；
	// refreshExpiresAt 不知道，按官方常见策略给一年（实际 refresh 多久以官方续期
	// 行为为准；写短一点比写过长安全——写过长也不会更久）。
	const refreshLifetimeSec = 365 * 24 * 3600
	refreshExpMs := nowMs + int64(refreshLifetimeSec)*1000

	expiresMs := cred.ExpiresAtUnix * 1000
	expiresIn := cred.ExpiresAtUnix - nowSec
	if expiresIn < 0 {
		expiresIn = 0
	}

	auth := map[string]any{
		"accessToken":      cred.AccessToken,
		"refreshToken":     cred.RefreshToken,
		"tokenType":        "Bearer",
		"domain":           cred.Domain,
		"expiresAt":        expiresMs, // ms
		"expiresIn":        expiresIn, // sec，剩余秒（≤0 视为已过期）
		"refreshExpiresIn": refreshLifetimeSec,
		"refreshExpiresAt": refreshExpMs, // ms
		"lastRefreshTime":  nowMs,        // ms，官方按当前时间更新
		"scope":            "openid profile offline_access email",
		"sessionState":     uuid.NewString(),
		"notBeforePolicy":  nowSec,
	}

	account := map[string]any{
		"uid":           cred.UID,
		"nickname":      nickname,
		"type":          "personal",
		"lastLogin":     true,
		"isCreator":     false,
		"pluginEnabled": true,
	}

	// 历史登录账号列表：仅含当前一个（其他账号 Muxoo-Bot 无从得知，避免假数据）
	accounts := []map[string]any{account}

	sess := map[string]any{
		"auth":     auth,
		"account":  account,
		"accounts": accounts,
	}

	return json.MarshalIndent(sess, "", "  ")
}

// ============================================================
// 官方客户端进程识别 / 退出 / 启动
//
// Windows 新版客户端（5.13+）是「启动器 + 版本目录」布局：
//   C:\Program Files\WorkBuddy\WorkBuddy.exe                     启动器（拉起真实进程后自己退出）
//   C:\Program Files\WorkBuddy\versions\5.13.2\WorkBuddy-app.exe  真实 Electron 主进程（带 GPU/renderer 等子进程）
// 只按配置路径的映像名查 tasklist、或按 $_.Path -eq 启动器 杀进程，只能看见启动器：
// 真实进程检测不到 → 切号直接跳过「退出客户端」；即使执行也杀不掉 → 旧实例占着单实例锁，
// 新启动被顶回，写入的凭证不生效（界面仍是原账号）。
// 这里统一按「安装根目录 + 产品名前缀」识别整个进程族，并在退出后轮询确认真正退干净。
// ============================================================

type clientProcInfo struct {
	PID  int    `json:"ProcessId"`
	Path string `json:"ExecutablePath"`
}

// officialClientInstallRoot 从配置的可执行文件推导安装根目录。
// <root>\WorkBuddy.exe 与 <root>\versions\<ver>\WorkBuddy-app.exe 都归到 <root>。
func officialClientInstallRoot(bin string) string {
	dir := filepath.Dir(filepath.Clean(bin))
	if strings.EqualFold(filepath.Base(dir), "versions") {
		return filepath.Dir(dir)
	}
	// <root>\versions\<ver>\WorkBuddy-app.exe：父目录是版本号，祖父目录才是 versions
	if strings.EqualFold(filepath.Base(filepath.Dir(dir)), "versions") {
		return filepath.Dir(filepath.Dir(dir))
	}
	return dir
}

// officialClientProductPrefix 产品前缀：WorkBuddy.exe / WorkBuddy-app.exe → workbuddy。
func officialClientProductPrefix(bin string) string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(bin), filepath.Ext(bin)))
	if i := strings.IndexByte(base, '-'); i > 0 {
		base = base[:i]
	}
	return base
}

// windowsClientExeExcluded 同安装目录下不属于「界面客户端」的可执行文件（更新服务/卸载器等）。
func windowsClientExeExcluded(lowerName string) bool {
	for _, bad := range []string{"updateservice", "uninstall", "repair", "setup", "installer"} {
		if strings.Contains(lowerName, bad) {
			return true
		}
	}
	return false
}

// isOfficialClientProcess 判断进程可执行路径是否属于官方客户端进程族：
//   - 与配置路径完全一致；或
//   - 在同一个安装根目录下、文件名以产品前缀开头、且不是更新服务/卸载器/修复工具。
func isOfficialClientProcess(procPath, bin string) bool {
	if strings.TrimSpace(procPath) == "" || strings.TrimSpace(bin) == "" {
		return false
	}
	lp := strings.ToLower(filepath.Clean(procPath))
	lb := strings.ToLower(filepath.Clean(bin))
	if lp == lb {
		return true
	}
	root := strings.ToLower(filepath.Clean(officialClientInstallRoot(bin)))
	if !strings.HasPrefix(lp, root+string(filepath.Separator)) {
		return false
	}
	name := strings.ToLower(filepath.Base(lp))
	if !strings.HasSuffix(name, ".exe") || windowsClientExeExcluded(name) {
		return false
	}
	prefix := officialClientProductPrefix(bin)
	return prefix != "" && strings.HasPrefix(name, prefix)
}

// decodeWindowsProcessList 解析 PowerShell ConvertTo-Json 输出（数组 / 单对象 / 空）。
func decodeWindowsProcessList(raw []byte) ([]clientProcInfo, error) {
	s := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if s == "" {
		return nil, nil
	}
	if strings.HasPrefix(s, "[") {
		var arr []clientProcInfo
		if err := json.Unmarshal([]byte(s), &arr); err != nil {
			return nil, err
		}
		return arr, nil
	}
	var one clientProcInfo
	if err := json.Unmarshal([]byte(s), &one); err != nil {
		return nil, err
	}
	if one.PID == 0 && one.Path == "" {
		return nil, nil
	}
	return []clientProcInfo{one}, nil
}

// windowsClientProcesses 枚举所有有可执行路径的进程（PowerShell CIM；强制 UTF-8 输出避免中文路径乱码）。
func windowsClientProcesses() ([]clientProcInfo, error) {
	script := `[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; $ErrorActionPreference='SilentlyContinue'; Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath } | Select-Object ProcessId,ExecutablePath | ConvertTo-Json -Compress`
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return nil, err
	}
	return decodeWindowsProcessList(out)
}

// windowsOfficialClientPIDs 当前正在运行的官方客户端进程 PID（整族，含版本目录下的真实进程）。
func windowsOfficialClientPIDs(bin string) ([]int, error) {
	procs, err := windowsClientProcesses()
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, p := range procs {
		if isOfficialClientProcess(p.Path, bin) {
			pids = append(pids, p.PID)
		}
	}
	return pids, nil
}

// compareClientVersion 比较 versions 目录名（a.b.c 形式）：逐段按数值比较，缺段补 0，非数字段按 0。
func compareClientVersion(a, b string) int {
	pa, pb := strings.Split(strings.TrimSpace(a), "."), strings.Split(strings.TrimSpace(b), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x > y {
			return 1
		}
		if x < y {
			return -1
		}
	}
	return 0
}

// resolveOfficialClientLaunchBin 返回实际应启动的可执行文件：
// Windows 版本化布局下优先 <root>\versions\<最高版本>\WorkBuddy-app.exe（直接启动真实 Electron
// 进程并带上 --remote-debugging-port；启动器只管转发参数，多一层且不方便确认是否真的拉起）。
// 找不到版本目录时回退配置路径；其它平台原样返回。
func resolveOfficialClientLaunchBin(bin string) string {
	if runtime.GOOS != "windows" {
		return bin
	}
	root := officialClientInstallRoot(bin)
	prefix := officialClientProductPrefix(bin)
	versDir := filepath.Join(root, "versions")
	entries, err := os.ReadDir(versDir)
	if err == nil {
		type cand struct{ ver, path string }
		var cands []cand
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			verDir := filepath.Join(versDir, e.Name())
			files, ferr := os.ReadDir(verDir)
			if ferr != nil {
				continue
			}
			for _, f := range files {
				if f.IsDir() {
					continue
				}
				name := strings.ToLower(f.Name())
				if !strings.HasSuffix(name, ".exe") || windowsClientExeExcluded(name) {
					continue
				}
				if prefix == "" || !strings.HasPrefix(name, prefix) {
					continue
				}
				cands = append(cands, cand{ver: e.Name(), path: filepath.Join(verDir, f.Name())})
			}
		}
		if len(cands) > 0 {
			sort.Slice(cands, func(i, j int) bool {
				if c := compareClientVersion(cands[i].ver, cands[j].ver); c != 0 {
					return c < 0
				}
				// 同版本优先 *-app.exe
				ai := strings.Contains(strings.ToLower(cands[i].path), "-app.exe")
				aj := strings.Contains(strings.ToLower(cands[j].path), "-app.exe")
				return !ai && aj
			})
			return cands[len(cands)-1].path
		}
	}
	// 兼容 <root>\WorkBuddy-app.exe 扁平布局
	alt := filepath.Join(root, prefix+"-app.exe")
	if st, serr := os.Stat(alt); serr == nil && !st.IsDir() {
		return alt
	}
	return bin
}

// clientProcessRunning 探测官方客户端是否在运行（Windows 按整族进程路径匹配，其它平台 pgrep）。
func clientProcessRunning(bin string) bool {
	switch runtime.GOOS {
	case "darwin", "linux":
		out, err := exec.Command("pgrep", "-f", bin).Output()
		return err == nil && len(strings.TrimSpace(string(out))) > 0
	case "windows":
		if pids, err := windowsOfficialClientPIDs(bin); err == nil {
			return len(pids) > 0
		}
		// PowerShell/CIM 不可用时的兜底：按映像名查 tasklist（启动器名 + 版本目录真实进程名）
		names := []string{filepath.Base(bin)}
		if app := filepath.Base(resolveOfficialClientLaunchBin(bin)); !strings.EqualFold(app, names[0]) {
			names = append(names, app)
		}
		for _, n := range names {
			out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq "+n, "/FO", "CSV", "/NH").Output()
			if err == nil && strings.Contains(strings.ToLower(string(out)), strings.ToLower(`"`+n+`"`)) {
				return true
			}
		}
		return false
	}
	return false
}

// stopOfficialClient 退出客户端：macOS 优雅退出（osascript quit）+ 路径精确 pkill 兜底；
// Windows 按进程族精确结束（启动器 + versions 目录下的真实进程），并轮询确认全部退出，
// 避免旧实例还活着占着单实例锁、把新启动顶回（表现为切号后仍是原账号）。
func stopOfficialClient(bin, _ string) error {
	switch runtime.GOOS {
	case "darwin":
		// 应用名从二进制路径推导（兼容 WorkBuddy AI 等企业定制版；进程名是
		// Electron，不能按 "WorkBuddy" killall）。先 AppleScript 正常退出让
		// Electron 保存会话，pkill 仅兜底。
		appName := strings.TrimSuffix(filepath.Base(filepath.Dir(filepath.Dir(bin))), ".app")
		if appName != "" && appName != "MacOS" {
			_ = exec.Command("osascript", "-e", "quit app \""+appName+"\"").Run()
		}
		time.Sleep(2 * time.Second)
		if clientProcessRunning(bin) {
			_ = exec.Command("pkill", "-f", "--", bin).Run()
			time.Sleep(1 * time.Second)
		}
		return nil
	case "windows":
		pids, err := windowsOfficialClientPIDs(bin)
		if err != nil {
			return fmt.Errorf("枚举客户端进程失败: %w", err)
		}
		if len(pids) == 0 {
			return nil
		}
		for _, pid := range pids {
			// /T 连同该进程的子进程树一起结束；进程已退出时的报错忽略，后面统一轮询确认
			_ = exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid)).Run()
		}
		deadline := time.Now().Add(10 * time.Second)
		var remain []int
		for {
			remain, err = windowsOfficialClientPIDs(bin)
			if err != nil {
				return fmt.Errorf("确认客户端退出状态失败: %w", err)
			}
			if len(remain) == 0 {
				return nil
			}
			if !time.Now().Before(deadline) {
				return fmt.Errorf("客户端进程未能退出（残留 PID %v）", remain)
			}
			time.Sleep(400 * time.Millisecond)
		}
	default:
		_ = exec.Command("pkill", "-f", "--", bin).Run()
		return nil
	}
}

// startOfficialClient 重新启动客户端。
// cdpPort > 0 时带 --remote-debugging-port 启动（保证参数真正生效，切换后客户端直接处于可注入态）。
// Windows 版本化布局下直接启动 versions\<ver>\WorkBuddy-app.exe，不再经 cmd start 包一层启动器
// （避免启动失败被吞、启动器参数转发行为差异）。
func startOfficialClient(bin string, cdpPort int) error {
	arg := ""
	if cdpPort > 0 {
		arg = fmt.Sprintf("--remote-debugging-port=%d", cdpPort)
	}
	switch runtime.GOOS {
	case "darwin":
		if arg != "" {
			cmd := exec.Command(bin, arg)
			if err := cmd.Start(); err != nil {
				return err
			}
			go func() { _ = cmd.Process.Release() }() // 长驻进程交给用户管理，避免僵尸
			return nil
		}
		app := filepath.Dir(filepath.Dir(bin)) // .app 目录
		return exec.Command("open", app).Start()
	case "windows":
		launch := resolveOfficialClientLaunchBin(bin)
		var cmd *exec.Cmd
		if arg != "" {
			cmd = exec.Command(launch, arg)
		} else {
			cmd = exec.Command(launch)
		}
		cmd.Dir = filepath.Dir(launch)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Process.Release() }()
		return nil
	default:
		if arg != "" {
			return exec.Command(bin, arg).Start()
		}
		return exec.Command(bin).Start()
	}
}

// ClientRestoreAuthBackup 用登录态备份（官方登录文件原文）恢复官方登录位并重启客户端。
// 防御校验与 ClientSwitchAccount 同一口径：
//   - 备份内容必须可解析（坏数据拒绝，防止毁掉登录位）；
//   - 官方现有登录文件存在但无法解析时拒绝覆盖；
//   - 备份与官方当前登录跨通道（国内/国际）时拒绝。
//
// 每步发 EventClientSwitch 进度事件（step: check/stop/write/start/done/error）。
func (s *Service) ClientRestoreAuthBackup(raw []byte) error {
	if len(raw) == 0 {
		return fmt.Errorf("备份内容为空")
	}
	authFile, err := OfficialClientAuthFile()
	if err != nil {
		return err
	}
	cred, perr := ParseCredential(authFile, raw)
	if perr != nil {
		return fmt.Errorf("备份内容无法解析，为保护登录位已拒绝恢复: %w", perr)
	}

	switchStep := func(step, message string) {
		EmitEvent(EventClientSwitch, map[string]any{"step": step, "uid": cred.UID, "message": message})
	}
	// 官方新版登录文件 nickname 是加密信封，解析后为空，展示兜底 uid
	dispName := cred.Nickname
	if dispName == "" {
		dispName = cred.UID
	}
	switchStep("check", fmt.Sprintf("校验备份账号 %s（%s 版）", dispName, strings.ToUpper(cred.Realm)))

	// 官方当前登录校验：坏数据拒绝、跨通道拒绝
	if cur, err := os.ReadFile(authFile); err == nil {
		curCred, curErr := ParseCredential(authFile, cur)
		if curErr != nil {
			return fmt.Errorf("官方登录文件存在但无法解析，为保护现有登录已拒绝恢复")
		}
		if curCred.Realm != "" && cred.Realm != "" && switchChannel(curCred.Realm) != switchChannel(cred.Realm) {
			return fmt.Errorf("跨通道恢复：官方当前为%s版登录，备份为%s版，已拒绝",
				switchChannelLabel(curCred.Realm), switchChannelLabel(cred.Realm))
		}
	}

	// 退出客户端（登录文件在客户端启动时读取，热替换无效）
	bin, _, ferr := findOfficialClient(s.GetConfig().Inject.ClientPath)
	if ferr != nil {
		return fmt.Errorf("未找到官方客户端，无法恢复: %w", ferr)
	}
	if clientProcessRunning(bin) {
		switchStep("stop", "退出官方客户端")
		if err := stopOfficialClient(bin, bin); err != nil {
			return fmt.Errorf("退出客户端失败: %w", err)
		}
		time.Sleep(2 * time.Second)
	}

	// 原子写入官方登录位
	switchStep("write", fmt.Sprintf("写入账号 %s 的登录凭证", dispName))
	tmp := authFile + ".tmp"
	if err := os.MkdirAll(filepath.Dir(authFile), 0o700); err != nil {
		return fmt.Errorf("创建登录目录失败: %w", err)
	}
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("写入登录文件失败: %w", err)
	}
	if err := os.Rename(tmp, authFile); err != nil {
		return fmt.Errorf("替换登录文件失败: %w", err)
	}
	// 同样要清登出标记，否则恢复后的登录仍会被客户端忽略
	if err := clearLogoutMarker(authFile); err != nil {
		return fmt.Errorf("清理登录登出标记失败: %w", err)
	}

	// 重启客户端
	switchStep("start", "重新启动官方客户端")
	if err := startOfficialClient(bin, s.GetConfig().Inject.Port); err != nil {
		return fmt.Errorf("启动客户端失败: %w（登录文件已写入，可手动打开客户端）", err)
	}
	switchStep("done", "恢复完成，客户端将以 "+dispName+" 的身份启动")
	s.Store().Audit("client.restore", cred.UID, "official="+authFile)
	return nil
}

// ClientRestoreAuthBackupByName 从切换备份目录按文件名恢复（前端「恢复备份」用）。
// 只接受 ClientSwitchBackups 返回的 backup-*.info 命名，防路径穿越。
func (s *Service) ClientRestoreAuthBackupByName(name string) error {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "" || !strings.HasSuffix(name, ".info") {
		return fmt.Errorf("备份文件名不合法")
	}
	raw, err := os.ReadFile(filepath.Join(s.clientSwitchBackupDir(), name))
	if err != nil {
		return fmt.Errorf("读取备份失败: %w", err)
	}
	return s.ClientRestoreAuthBackup(raw)
}

// ClientSwitchBackups 列出切换时的官方登录文件备份
func (s *Service) ClientSwitchBackups() []map[string]any {
	dir := s.clientSwitchBackupDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []map[string]any{}
	}
	out := []map[string]any{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".info") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, map[string]any{
			"name": e.Name(),
			"path": filepath.Join(dir, e.Name()),
			"size": info.Size(),
			"time": info.ModTime().Format("2006-01-02 15:04"),
		})
	}
	// 新备份在前
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// ClientDeleteSwitchBackup 删除指定的官方登录位备份文件。
//
// 只允许删备份目录下的 backup-*.info：文件名先取 Base，再校验绝对路径仍在备份目录内，
// 防止 ../ 之类的越界删除。删掉的只是历史备份，不影响当前登录位。
func (s *Service) ClientDeleteSwitchBackup(name string) error {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "" || !strings.HasPrefix(name, "backup-") || !strings.HasSuffix(name, ".info") {
		return fmt.Errorf("备份文件名不合法")
	}
	absDir, err := filepath.Abs(s.clientSwitchBackupDir())
	if err != nil {
		return fmt.Errorf("定位备份目录失败: %w", err)
	}
	absPath, err := filepath.Abs(filepath.Join(absDir, name))
	if err != nil {
		return fmt.Errorf("定位备份文件失败: %w", err)
	}
	if filepath.Dir(absPath) != absDir {
		return fmt.Errorf("备份文件不在允许的目录内")
	}
	if err := os.Remove(absPath); err != nil {
		return fmt.Errorf("删除备份失败: %w", err)
	}
	return nil
}
