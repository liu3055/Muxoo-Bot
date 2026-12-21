package core

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 勾选模式：只复制白名单内的会话，其余原样不动。
//
// 这是本次改动的核心语义：上游默认把源账号的全部本地会话克隆一份给目标账号，
// 来回切号会把同名会话堆成上百份；改成「只复制勾选的」后，
// 目标账号只拿到用户明确选中的那几条。
func TestCloneClientSessionsAtSelectedOnly(t *testing.T) {
	root := newSessionTestRoot(t)
	dbPath := filepath.Join(root, "workbuddy.db")
	backupDir := filepath.Join(root, "clientswitch")

	// 只勾 s-a1（s-a2 / s-claw 未勾；s-a3 是云端会话，本就不克隆）
	n, _, err := cloneClientSessionsAt(root, backupDir, "uid-a", "uid-b", map[string]bool{"s-a1": true})
	if err != nil {
		t.Fatalf("按勾选克隆失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("应只克隆 1 条，实际 %d", n)
	}
	// 目标账号：原有 1 条 + 克隆 1 条
	if got := countSessions(t, dbPath, "uid-b", "local"); got != 2 {
		t.Fatalf("目标账号应有 2 条本地会话（1 原有 + 1 克隆），实际 %d", got)
	}
	// 源账号一条不少（克隆不动源行）
	if left := countSessions(t, dbPath, "uid-a", "local"); left != 3 {
		t.Fatalf("源账号本地会话应保持 3 条（含 Claw），实际 %d", left)
	}
	// 源会话正文仍在（克隆是新 id 的副本，不动原件）
	if _, err := os.Stat(filepath.Join(root, "projects", "Users-me-work", "s-a1.jsonl")); err != nil {
		t.Fatalf("源正文不应被删除: %v", err)
	}
	// 未勾选的 s-a2 不应出现在目标账号：目标账号的会话总数已断言（2 = 1 原有 + 1 克隆）
}

// 空白名单：一个会话都不复制，也不产生整库快照（不碰数据库就不必备份）。
func TestCloneClientSessionsAtEmptySelection(t *testing.T) {
	root := newSessionTestRoot(t)
	dbPath := filepath.Join(root, "workbuddy.db")
	backupDir := filepath.Join(root, "clientswitch")

	n, _, err := cloneClientSessionsAt(root, backupDir, "uid-a", "uid-b", map[string]bool{})
	if err != nil {
		t.Fatalf("空白名单克隆失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("空白名单不应克隆任何会话，实际 %d", n)
	}
	if got := countSessions(t, dbPath, "uid-b", "local"); got != 1 {
		t.Fatalf("目标账号应只有原有 1 条本地会话，实际 %d", got)
	}
	entries, err := os.ReadDir(backupDir)
	if err == nil && len(entries) != 0 {
		t.Fatalf("没有克隆动作就不该备份整库快照，实际生成 %d 个文件", len(entries))
	}
}

// 会话清单：只列本地且未删除的会话，云端会话不列。
func TestClientLocalSessionsAt(t *testing.T) {
	root := newSessionTestRoot(t)
	list := clientLocalSessionsAt(root, "uid-a")
	if len(list) != 3 { // s-a1 / s-a2 / s-claw；s-a3 是云端
		t.Fatalf("应列出 3 条可克隆会话，实际 %d", len(list))
	}
	for _, s := range list {
		if !s.HasBody {
			t.Fatalf("会话 %s 应有正文文件", s.ID)
		}
		if s.Bytes <= 0 {
			t.Fatalf("会话 %s 的正文大小应大于 0", s.ID)
		}
	}
	if got := clientLocalSessionsAt(root, "uid-b"); len(got) != 1 {
		t.Fatalf("uid-b 应只有 1 条，实际 %d", len(got))
	}
}

// 清单口径：只列「有正文、未归档、未删除」的会话。
//
// 实测过的坑：本地库里堆着大量只有元数据、没有正文的空壳行
// （automation 归档残留 + 每次切号克隆出来的副本），
// 单个账号曾有 470 行未删除会话，实际能打开的只有 15 条。
// 这些空壳行如果照单全收，勾选列表会显示 400+ 条与 WorkBuddy 侧边栏
// 完全对不上的会话，复制过去还只是空行。
func TestClientLocalSessionsAtSkipsArchivedAndBodyless(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "projects", "Users-me-work")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatalf("建 projects 目录失败: %v", err)
	}
	dbPath := filepath.Join(root, "workbuddy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("建库失败: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE sessions (
		id TEXT PRIMARY KEY, cwd TEXT NOT NULL, user_id TEXT NOT NULL, title TEXT,
		status TEXT NOT NULL DEFAULT 'Pending', transport TEXT NOT NULL DEFAULT 'local',
		created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted_at INTEGER)`); err != nil {
		t.Fatalf("建 sessions 表失败: %v", err)
	}
	rows := []struct{ id, title, status string }{
		{"s-real", "真实会话", "completed"},
		{"s-arch", "已归档会话", "archived"},
		{"s-shell", "空壳会话", "completed"}, // 只有元数据，没有正文
		{"s-gone", "已删除会话", "completed"},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO sessions(id, cwd, user_id, title, status, transport, created_at, updated_at)
			VALUES(?, '/Users/me/work', 'uid-a', ?, ?, 'local', 1000, 2000)`, r.id, r.title, r.status); err != nil {
			t.Fatalf("插数据失败: %v", err)
		}
	}
	// 只有 s-real 有正文
	if err := os.WriteFile(filepath.Join(ws, "s-real.jsonl"), []byte(`{"sessionId":"s-real"}`), 0o600); err != nil {
		t.Fatalf("写正文失败: %v", err)
	}
	// s-gone 标记为已删除
	if _, err := db.Exec(`UPDATE sessions SET deleted_at = 123 WHERE id = 's-gone'`); err != nil {
		t.Fatalf("标记删除失败: %v", err)
	}
	db.Close()

	list := clientLocalSessionsAt(root, "uid-a")
	if len(list) != 1 {
		t.Fatalf("只应列出有正文的 1 条，实际 %d 条", len(list))
	}
	if list[0].ID != "s-real" {
		t.Fatalf("应列出 s-real，实际 %s", list[0].ID)
	}
	if !list[0].HasBody || list[0].Bytes <= 0 {
		t.Fatalf("列出的会话应有正文，实际 hasBody=%v bytes=%d", list[0].HasBody, list[0].Bytes)
	}
}

// 克隆时跳过没有正文的会话：只复制元数据会在目标账号留下打不开的空行。
func TestCloneClientSessionsAtSkipsBodyless(t *testing.T) {
	root := newSessionTestRoot(t)
	dbPath := filepath.Join(root, "workbuddy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	// 插一条只有元数据、没有正文文件的会话
	if _, err := db.Exec(`INSERT INTO sessions(id, cwd, user_id, transport, created_at, updated_at)
		VALUES('s-shell', '/Users/me/work', 'uid-a', 'local', 1000, 3000)`); err != nil {
		t.Fatalf("插数据失败: %v", err)
	}
	db.Close()

	backupDir := filepath.Join(root, "clientswitch")
	n, _, err := cloneClientSessionsAt(root, backupDir, "uid-a", "uid-b", map[string]bool{"s-shell": true})
	if err != nil {
		t.Fatalf("克隆失败: %v", err)
	}
	if n != 0 {
		t.Fatalf("没有正文的会话不应被克隆，实际 %d", n)
	}
	if got := countSessions(t, dbPath, "uid-b", "local"); got != 1 {
		t.Fatalf("目标账号应只有原有 1 条本地会话，实际 %d", got)
	}
}

// 快照清理：只保留最近 keep 份，避免每次切号都堆一份全库副本。
func TestPruneClientSessionSnapshots(t *testing.T) {
	dir := t.TempDir()
	base := time.Now()
	for i := 0; i < 6; i++ {
		p := filepath.Join(dir, fmt.Sprintf("sessions-2026010%d-120000.db", i))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatalf("写快照失败: %v", err)
		}
		// 序号越大越新
		mt := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatalf("设置时间失败: %v", err)
		}
	}
	// 登录态备份（backup-*.info）不在清理范围内
	info := filepath.Join(dir, "backup-20260101-120000.info")
	if err := os.WriteFile(info, []byte("x"), 0o600); err != nil {
		t.Fatalf("写登录态备份失败: %v", err)
	}

	pruneClientSessionSnapshots(dir, 3)

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录失败: %v", err)
	}
	snaps := 0
	for _, e := range entries {
		if e.Name() == "backup-20260101-120000.info" {
			continue
		}
		snaps++
	}
	if snaps != 3 {
		t.Fatalf("应保留 3 份快照，实际 %d", snaps)
	}
	if _, err := os.Stat(info); err != nil {
		t.Fatalf("登录态备份不应被清理: %v", err)
	}
}
