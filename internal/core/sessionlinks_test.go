package core

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionOriginChain(t *testing.T) {
	links := map[string]string{"c": "b", "b": "a"}
	if got := sessionOriginOf(links, "c"); got != "a" {
		t.Fatalf("三代会话应解析到原始 id a，实际 %q", got)
	}
	if got := sessionOriginOf(links, "x"); got != "x" {
		t.Fatalf("无记录会话 origin 应为自身，实际 %q", got)
	}
	// 成环不能死循环
	links["p"] = "q"
	links["q"] = "p"
	if got := sessionOriginOf(links, "p"); got == "" {
		t.Fatal("成环时也应返回 id")
	}
	linkSession(links, "a", "a") // 原始会话自身不登记
	if _, ok := links["a"]; ok {
		t.Fatal("原始会话自身不应写入 links")
	}
	linkSession(links, "z", "a")
	if links["z"] != "a" {
		t.Fatalf("linkSession 应写入 origin，实际 %q", links["z"])
	}
}

// 切回时目标账号已有同一会话族的原会话：应把最新内容同步回原会话，而不是再新建第二个副本。
func TestCloneClientSessionsSyncsBackToOriginal(t *testing.T) {
	root := newSessionTestRoot(t)
	dbPath := filepath.Join(root, "workbuddy.db")
	backupDir := filepath.Join(root, "clientswitch")
	ws := filepath.Join(root, "projects", "Users-me-work")

	// 1) 第一次切走：uid-a 的 s-a1 克隆到 uid-b（新 id）
	copied, synced, err := cloneClientSessionsAt(root, backupDir, "uid-a", "uid-b", map[string]bool{"s-a1": true})
	if err != nil || copied != 1 || synced != 0 {
		t.Fatalf("首次克隆应 copied=1 synced=0，实际 copied=%d synced=%d err=%v", copied, synced, err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var newID string
	if err := db.QueryRow(`SELECT id FROM sessions WHERE user_id='uid-b' AND id != 's-b1'`).Scan(&newID); err != nil {
		t.Fatalf("找不到克隆会话: %v", err)
	}
	// 克隆后 links 应记录 newID -> s-a1
	links := loadSessionLinksAt(backupDir)
	if links[newID] != "s-a1" {
		t.Fatalf("新克隆应登记族关系 newID→s-a1，实际 %q", links[newID])
	}

	// 2) 模拟在 uid-b 的克隆会话里继续对话：正文追加新内容，标题/更新时间变化
	dstFile := filepath.Join(ws, newID+".jsonl")
	raw, rerr := os.ReadFile(dstFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	raw = append(raw, []byte("\n{\"sessionId\":\""+newID+"\",\"text\":\"updated on b\"}")...)
	if err := os.WriteFile(dstFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET title='updated-on-b', updated_at=9999 WHERE id=?`, newID); err != nil {
		t.Fatal(err)
	}

	// 3) 切回：uid-b → uid-a，勾选 newID，应同步回原会话 s-a1（不新增副本）
	copied, synced, err = cloneClientSessionsAt(root, backupDir, "uid-b", "uid-a", map[string]bool{newID: true})
	if err != nil || copied != 0 || synced != 1 {
		t.Fatalf("切回应 copied=0 synced=1，实际 copied=%d synced=%d err=%v", copied, synced, err)
	}
	if got := countSessions(t, dbPath, "uid-a", "local"); got != 3 {
		t.Fatalf("原账号不应新增副本，本地会话应仍为 3，实际 %d", got)
	}
	origFile := filepath.Join(ws, "s-a1.jsonl")
	origRaw, rerr := os.ReadFile(origFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	body := string(origRaw)
	if !strings.Contains(body, "updated on b") {
		t.Fatalf("原会话正文应包含目标账号的最新内容: %s", body)
	}
	if strings.Contains(body, newID) || !strings.Contains(body, "s-a1") {
		t.Fatalf("同步回原会话后正文内的会话 id 应全部为 s-a1: %s", body)
	}
	var title string
	var created, updated int64
	if err := db.QueryRow(`SELECT title, created_at, updated_at FROM sessions WHERE id='s-a1' AND user_id='uid-a'`).Scan(&title, &created, &updated); err != nil {
		t.Fatal(err)
	}
	if title != "updated-on-b" || created != 1000 || updated != 9999 {
		t.Fatalf("原会话元数据应同步标题/更新时间并保留原创建时间，实际 title=%q created=%d updated=%d", title, created, updated)
	}
	// 源账号（uid-b）的会话保留
	if got := countSessions(t, dbPath, "uid-b", "local"); got != 2 {
		t.Fatalf("源账号会话应保留（1 原有 + 1 副本），实际 %d", got)
	}

	// 4) 再次切到 uid-b：勾选 s-a1，应同步回 uid-b 的已有副本 newID，而不是再克隆
	copied, synced, err = cloneClientSessionsAt(root, backupDir, "uid-a", "uid-b", map[string]bool{"s-a1": true})
	if err != nil || copied != 0 || synced != 1 {
		t.Fatalf("再次切走应同步回已有副本 copied=0 synced=1，实际 copied=%d synced=%d err=%v", copied, synced, err)
	}
	if got := countSessions(t, dbPath, "uid-b", "local"); got != 2 {
		t.Fatalf("uid-b 不应再新增副本，实际本地会话 %d", got)
	}
	var targetTitle string
	if err := db.QueryRow(`SELECT title FROM sessions WHERE id=? AND user_id='uid-b'`, newID).Scan(&targetTitle); err != nil {
		t.Fatal(err)
	}
	if targetTitle != "updated-on-b" {
		t.Fatalf("uid-b 副本标题应保持同步后的值，实际 %q", targetTitle)
	}
}
