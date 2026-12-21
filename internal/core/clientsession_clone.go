package core

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ============================================================
// 会话克隆（切换账号时把当前账号的会话复制一份给目标账号）
//
// 思路对齐 workbuddy-switch 的 copy_session_to_user（路径 B：生成新 id）：
//   1) 正文：~/.workbuddy/projects/{workspace}/{cid}.jsonl → {newCID}.jsonl
//      （正文里引用旧 id 的地方一并替换，官方按 jsonl 内的 sessionId 校验）
//   2) 元数据：workbuddy.db 的 sessions 表复制一行（新 id + 目标 user_id + 新时间戳）
//   3) 云端映射：edge-sync-mapping 库登记新会话归属目标账号
//      （msg_channel = convmsg:{uid}，缺这条云端同步会把会话算回源账号）
//
// 为什么克隆而不是改归属：改 user_id 会把源账号的会话整批搬走，切回去就没了；
// 克隆保持源账号原样，只给目标账号一份新 id 的副本，来回切换都不丢。
//
// Claw 工作区排除：那是绑定当前账号 IM 渠道的工作区，复制行给目标账号也用不了。
// 写前必须备份：先 VACUUM INTO 出会话库快照，出错可人工还原。
// ============================================================

// workbuddyRoot 客户端数据根（projects/ 与 workbuddy.db 同在）
func workbuddyRoot() string {
	return filepath.Join(agentHome(), ".workbuddy")
}

// clientSessionCloneSupportedAt 会话克隆能力探测：projects/ 目录 + workbuddy.db 的
// sessions 表同时存在才算可用。缺 projects/ 时只能复制出行而没有正文（半成品会话），
// 宁可明确拒绝。
func clientSessionCloneSupportedAt(root string) bool {
	if st, err := os.Stat(filepath.Join(root, "projects")); err != nil || !st.IsDir() {
		return false
	}
	dbPath := filepath.Join(root, "workbuddy.db")
	if !fileExists(dbPath) {
		return false
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(3000)")
	if err != nil {
		return false
	}
	defer db.Close()
	return tableExistsDB(db, "sessions")
}

func tableExistsDB(db *sql.DB, name string) bool {
	var n int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

func columnExistsDB(db *sql.DB, table, column string) bool {
	rows, err := db.Query(`PRAGMA table_info(` + quoteIdent(table) + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notnull int
			dflt    any
			pk      int
		)
		if rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk) != nil {
			return false
		}
		if name == column {
			return true
		}
	}
	return false
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// isClawWorkspace Claw 是账号绑定的 IM 渠道工作区，复制会话行过去目标账号也用不了。
func isClawWorkspace(cwd string) bool {
	clean := strings.TrimRight(strings.TrimSpace(cwd), `/\`)
	if clean == "" {
		return false
	}
	base := clean
	if i := strings.LastIndexAny(clean, `/\`); i >= 0 {
		base = clean[i+1:]
	}
	return strings.EqualFold(base, "claw")
}

// findProjectJSONL 在 projects/ 下定位会话正文（官方布局是
// projects/{workspace}/{cid}.jsonl，也兼容直接放 projects/{cid}.jsonl）。
func findProjectJSONL(root, cid string) (string, bool) {
	projects := filepath.Join(root, "projects")
	if direct := filepath.Join(projects, cid+".jsonl"); fileExists(direct) {
		return direct, true
	}
	matches, _ := filepath.Glob(filepath.Join(projects, "*", cid+".jsonl"))
	if len(matches) > 0 {
		return matches[0], true
	}
	return "", false
}

// cloneClientSessions 把 fromUID 名下的本地会话同步给 toUID。
//   - 目标账号已有同一会话族（session_links 记录的原会话）→ 把最新内容同步回原会话，不再新建副本；
//   - 目标账号没有同族会话 → 新建克隆（新 id）。源账号的会话始终原样保留。
//
// selected 为 nil 表示处理全部（上游默认行为）；非 nil 时只处理白名单内的会话，
// 空白名单 = 一个都不处理。返回 (新建克隆数, 同步回已有会话数, error)。
func (s *Service) cloneClientSessions(fromUID, toUID string, selected map[string]bool) (int, int, error) {
	return cloneClientSessionsAt(workbuddyRoot(), s.clientSwitchBackupDir(), fromUID, toUID, selected)
}

// cloneClientSessionsAt 克隆/同步实现（数据根参数化，便于用临时目录做单测）。
func cloneClientSessionsAt(root, backupDir, fromUID, toUID string, selected map[string]bool) (int, int, error) {
	if fromUID == "" || toUID == "" || fromUID == toUID {
		return 0, 0, nil
	}
	// 白名单模式下一个都没选：不碰数据库，也就不需要备份整库快照
	if selected != nil && len(selected) == 0 {
		return 0, 0, nil
	}
	dbPath := filepath.Join(root, "workbuddy.db")
	if !fileExists(dbPath) {
		return 0, 0, nil // 本机没有客户端会话库：无事可做
	}
	if !clientSessionCloneSupportedAt(root) {
		return 0, 0, fmt.Errorf("客户端数据目录缺少 projects/ 或 sessions 表，无法克隆会话")
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return 0, 0, fmt.Errorf("创建备份目录失败: %w", err)
	}
	// 文件名带毫秒：同一秒内连续两次克隆时 VACUUM INTO 不会撞到同名目标文件
	snapshot := filepath.Join(backupDir, fmt.Sprintf("sessions-%s.db", time.Now().Format("20060102-150405.000")))

	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return 0, 0, fmt.Errorf("打开会话库失败: %w", err)
	}
	defer db.Close()

	selCount := 0
	if selected != nil {
		selCount = len(selected)
	}
	switchLog(backupDir, "clone-start from=%s to=%s selected=%d all=%v", fromUID, toUID, selCount, selected == nil)

	// VACUUM INTO 不接受绑定参数（表达式需字面量）：转义单引号后内联
	if _, err := db.Exec("VACUUM INTO '" + strings.ReplaceAll(snapshot, "'", "''") + "'"); err != nil {
		return 0, 0, fmt.Errorf("备份会话库失败: %w", err)
	}
	switchLog(backupDir, "clone-backup ok file=%s", filepath.Base(snapshot))
	// 快照只留最近几份：每次切号全库复制一次，不清理会一路涨到 GB 级
	pruneClientSessionSnapshots(backupDir, 3)

	// 只克隆本地会话（云端会话归服务端，复制过去会产生两份互相打架的记录）
	selectCols := "id"
	if columnExistsDB(db, "sessions", "cwd") {
		selectCols += ", cwd"
	} else {
		selectCols += ", '' AS cwd"
	}
	q := `SELECT ` + selectCols + ` FROM sessions WHERE user_id = ? AND transport = 'local'`
	if columnExistsDB(db, "sessions", "deleted_at") {
		q += ` AND deleted_at IS NULL`
	}
	// 已归档的会话在 WorkBuddy 侧边栏不显示，克隆过去只是打不开的空行
	if columnExistsDB(db, "sessions", "status") {
		q += ` AND status != 'archived'`
	}
	rows, err := db.Query(q, fromUID)
	if err != nil {
		return 0, 0, fmt.Errorf("查询待克隆会话失败: %w", err)
	}
	type sessionRow struct{ id, cwd string }
	var list []sessionRow
	for rows.Next() {
		var it sessionRow
		if err := rows.Scan(&it.id, &it.cwd); err != nil {
			rows.Close()
			return 0, 0, fmt.Errorf("读取会话行失败: %w", err)
		}
		list = append(list, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, fmt.Errorf("读取会话行失败: %w", err)
	}
	rows.Close()

	// 目标账号现有的本地会话（用于判断是否已有同一会话族的原会话）
	targets, terr := listLocalSessionsOf(db, toUID)
	if terr != nil {
		return 0, 0, fmt.Errorf("查询目标账号会话失败: %w", terr)
	}
	links := loadSessionLinksAt(backupDir)
	switchLog(backupDir, "clone-list from=%s to=%s rows=%d selected=%d all=%v targets=%d", fromUID, toUID, len(list), selCount, selected == nil, len(targets))

	copied := 0
	synced := 0
	matched := 0
	for _, it := range list {
		if it.id == "" || isClawWorkspace(it.cwd) {
			continue
		}
		// 白名单模式：只处理被勾选的会话
		if selected != nil && !selected[it.id] {
			continue
		}
		matched++
		origin := sessionOriginOf(links, it.id)

		// 目标账号已有同一会话族的会话（原会话）：同步最新内容回原会话，而不是再建一个副本。
		// 优先原始会话自身（t.id == origin），其次任一未归档同族会话。
		targetCID := ""
		for _, t := range targets {
			if t.id == "" || t.id == it.id {
				continue
			}
			if sessionOriginOf(links, t.id) != origin {
				continue
			}
			if targetCID == "" || t.id == origin {
				targetCID = t.id
			}
			if t.id == origin {
				break
			}
		}
		if targetCID != "" {
			if src, sok := findProjectJSONL(root, it.id); sok {
				if st, serr := os.Stat(src); serr == nil {
					switchLog(backupDir, "clone-sync id=%s -> target=%s size=%d origin=%s", it.id, targetCID, st.Size(), origin)
				}
			}
			if !syncProjectJSONL(root, it.id, targetCID) {
				switchLog(backupDir, "clone skip id=%s reason=sync-jsonl-failed target=%s cwd=%s", it.id, targetCID, it.cwd)
				continue
			}
			ok, uerr := upsertSessionFromSource(db, it.id, fromUID, targetCID, toUID)
			if uerr != nil {
				return copied, synced, fmt.Errorf("同步会话 %s 失败: %w", it.id, uerr)
			}
			if !ok {
				continue // 源行在查询后被删：跳过
			}
			registerEdgeSyncMapping(root, targetCID, toUID) // 云端归属失败不致命
			linkSession(links, it.id, origin)
			linkSession(links, targetCID, origin)
			synced++
			continue
		}

		newCID := uuid.NewString() // 必须带连字符的 UUID：官方只认这个格式
		if src, sok := findProjectJSONL(root, it.id); sok {
			if st, serr := os.Stat(src); serr == nil {
				switchLog(backupDir, "clone-copy id=%s size=%d", it.id, st.Size())
			}
		}
		// 正文复制失败 = 源会话没有正文（只有元数据的空壳行）。
		// 只复制元数据会在目标账号留下打不开的空行，越切越多 —— 直接跳过。
		if !copyProjectJSONL(root, it.id, newCID) {
			switchLog(backupDir, "clone skip id=%s reason=copy-jsonl-failed cwd=%s", it.id, it.cwd)
			continue
		}
		ok, ierr := insertSessionClone(db, newCID, it.id, fromUID, toUID)
		if ierr != nil {
			return copied, synced, fmt.Errorf("复制会话 %s 失败: %w", it.id, ierr)
		}
		if !ok {
			continue // 源行在查询后被删：跳过
		}
		registerEdgeSyncMapping(root, newCID, toUID) // 云端归属失败不致命
		linkSession(links, newCID, origin)
		linkSession(links, it.id, origin)
		copied++
	}
	if serr := saveSessionLinksAt(backupDir, links); serr != nil {
		switchLog(backupDir, "clone links save failed: %v", serr)
	}
	switchLog(backupDir, "clone-done from=%s to=%s copied=%d synced=%d matched=%d rows=%d selected=%d", fromUID, toUID, copied, synced, matched, len(list), selCount)
	return copied, synced, nil
}

type localSessionRef struct {
	id        string
	updatedAt int64
}

// listLocalSessionsOf 查询指定账号未删除、未归档的本地会话。
func listLocalSessionsOf(db *sql.DB, uid string) ([]localSessionRef, error) {
	q := `SELECT id`
	if columnExistsDB(db, "sessions", "updated_at") {
		q += `, updated_at`
	} else {
		q += `, 0`
	}
	q += ` FROM sessions WHERE user_id = ? AND transport = 'local'`
	if columnExistsDB(db, "sessions", "deleted_at") {
		q += ` AND deleted_at IS NULL`
	}
	if columnExistsDB(db, "sessions", "status") {
		q += ` AND status != 'archived'`
	}
	rows, err := db.Query(q, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []localSessionRef
	for rows.Next() {
		var r localSessionRef
		if err := rows.Scan(&r.id, &r.updatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// syncProjectJSONL 把源会话正文的最新内容写回目标（原）会话文件：正文里的源 id 全部替换为
// 目标 id，原子覆盖目标已有文件（没有则写在源同目录下）。
func syncProjectJSONL(root, srcCID, dstCID string) bool {
	if srcCID == "" || dstCID == "" || srcCID == dstCID {
		return false
	}
	src, ok := findProjectJSONL(root, srcCID)
	if !ok {
		return false
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return false
	}
	dst := ""
	if p, ok := findProjectJSONL(root, dstCID); ok {
		dst = p
	} else {
		dst = filepath.Join(filepath.Dir(src), dstCID+".jsonl")
	}
	mode := os.FileMode(0o600)
	if st, serr := os.Stat(dst); serr == nil {
		mode = st.Mode().Perm()
	} else if st, serr := os.Stat(src); serr == nil {
		mode = st.Mode().Perm()
	}
	out := bytes.ReplaceAll(raw, []byte(srcCID), []byte(dstCID))
	tmp := dst + ".sync.tmp"
	if err := os.WriteFile(tmp, out, mode); err != nil {
		return false
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// copyProjectJSONL 复制会话正文到新 id 同名文件，正文里的旧 id 引用一并替换。
// 正文缺失不算错误（与官方一致：允许「只有元数据」的会话存在）。
func copyProjectJSONL(root, cid, newCID string) bool {
	src, ok := findProjectJSONL(root, cid)
	if !ok {
		return false
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return false
	}
	mode := os.FileMode(0o600)
	if st, serr := os.Stat(src); serr == nil {
		mode = st.Mode().Perm()
	}
	dst := filepath.Join(filepath.Dir(src), newCID+".jsonl")
	// 用 bytes.ReplaceAll 直接在字节切片上替换，避免大文件（上百 MB）反复 string/[]byte 整份拷贝
	out := bytes.ReplaceAll(raw, []byte(cid), []byte(newCID))
	return os.WriteFile(dst, out, mode) == nil
}

// insertSessionClone 复制 sessions 行为新 id（新克隆：created_at/updated_at 取当前时间）。
// （动态列：列集随官方 schema 变化，只覆盖 id/user_id/时间戳/deleted_at，其余原样保留）
func insertSessionClone(db *sql.DB, newCID, cid, fromUID, toUID string) (bool, error) {
	return writeSessionCopy(db, cid, fromUID, newCID, toUID, false)
}

// upsertSessionFromSource 把源会话的最新元数据同步到目标（原）会话行：保留目标 id 与原 created_at，
// 其余字段（title/status/updated_at/cwd 等）取源行最新值。
func upsertSessionFromSource(db *sql.DB, srcCID, srcUID, dstCID, dstUID string) (bool, error) {
	return writeSessionCopy(db, srcCID, srcUID, dstCID, dstUID, true)
}

func writeSessionCopy(db *sql.DB, cid, fromUID, dstCID, toUID string, preserveTarget bool) (bool, error) {
	rows, err := db.Query(`SELECT * FROM sessions WHERE id = ? AND user_id = ?`, cid, fromUID)
	if err != nil {
		return false, err
	}
	cols, err := rows.Columns()
	if err != nil {
		rows.Close()
		return false, err
	}
	if !rows.Next() {
		rows.Close()
		return false, nil // 源行不存在：无操作
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()

	nowMs := time.Now().UnixMilli()
	// 同步到已有会话时保留目标原 created_at（会话创建时间不因同步而改变）
	keepCreated := any(nil)
	if preserveTarget {
		var ca int64
		if err := db.QueryRow(`SELECT created_at FROM sessions WHERE id = ? AND user_id = ?`, dstCID, toUID).Scan(&ca); err == nil {
			keepCreated = ca
		}
	}

	names := make([]string, len(cols))
	marks := make([]string, len(cols))
	for i, c := range cols {
		names[i] = quoteIdent(c)
		marks[i] = "?"
		switch c {
		case "id":
			vals[i] = dstCID
		case "user_id":
			vals[i] = toUID
		case "created_at":
			if preserveTarget {
				if keepCreated != nil {
					vals[i] = keepCreated
				}
				// 目标行不存在时保留源行 created_at
			} else {
				vals[i] = nowMs
			}
		case "updated_at":
			// 新克隆：nowMs（保持原行为）；同步：源行 updated_at（最近活跃时间）
			if !preserveTarget {
				vals[i] = nowMs
			}
		case "deleted_at":
			vals[i] = nil
		}
	}
	_, err = db.Exec(
		`INSERT OR REPLACE INTO sessions (`+strings.Join(names, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`,
		vals...)
	if err != nil {
		return false, err
	}
	return true, nil
}

// registerEdgeSyncMapping 把新会话登记进云端映射库（归属目标账号）。
// 映射库文件名随版本变化（国内历史 v2 / 本机实测 v4），按 glob 探测；失败不致命。
func registerEdgeSyncMapping(root, cid, uid string) bool {
	matches, _ := filepath.Glob(filepath.Join(root, "edge-sync-mapping-*.db"))
	written := false
	for _, p := range matches {
		if !fileExists(p) {
			continue
		}
		db, err := sql.Open("sqlite", "file:"+p+"?mode=rw&_pragma=busy_timeout(3000)")
		if err != nil {
			continue
		}
		if tableExistsDB(db, "edge_sync_mapping") {
			_, err := db.Exec(
				`INSERT OR REPLACE INTO edge_sync_mapping (session_id, conversation_id, msg_channel, created_at)
				 VALUES (?, ?, ?, ?)`,
				cid, cid, "convmsg:"+uid, time.Now().Unix())
			if err == nil {
				written = true
			}
		}
		db.Close()
	}
	return written
}
