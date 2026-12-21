package core

import (
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ============================================================
// 切号时的「勾选复制哪些会话」
//
// 上游默认行为：切号时把源账号名下**全部**本地会话克隆一份给目标账号
// （cloneClientSessions）。来回切号会把同名会话指数级堆叠，侧边栏被副本刷屏。
//
// 这里补两件事：
//   1. 列出源账号当前可克隆的本地会话（标题 / 工作区 / 时间 / 正文大小），
//      供前端勾选；
//   2. 克隆按白名单执行——只有被勾选的会话才会复制；一个都不勾 = 一个不复制。
//
// 另外：每次切号都会 VACUUM INTO 出一份全库快照（sessions-*.db），
// 不清理会一路涨到 GB 级，这里顺带只保留最近几份。
// ============================================================

// ClientSessionBrief 客户端本地会话摘要（勾选用）
type ClientSessionBrief struct {
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"` // Unix 毫秒
	Bytes     int64  `json:"bytes,omitempty"`      // 正文 jsonl 大小（字节）
	HasBody   bool   `json:"hasBody"`              // 是否存在正文文件
}

// clientSessionBodySizes 扫一遍 projects/，拿到「会话 id → 正文大小」。
// 每个会话单独 Glob 一次在会话量大时会拖慢切换，这里一次性建索引。
func clientSessionBodySizes(root string) map[string]int64 {
	out := map[string]int64{}
	projects := filepath.Join(root, "projects")
	entries, err := os.ReadDir(projects)
	if err != nil {
		return out
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() {
			// 兼容直接放 projects/{cid}.jsonl 的布局
			if strings.HasSuffix(name, ".jsonl") {
				if fi, ierr := e.Info(); ierr == nil {
					out[strings.TrimSuffix(name, ".jsonl")] = fi.Size()
				}
			}
			continue
		}
		files, ferr := os.ReadDir(filepath.Join(projects, name))
		if ferr != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			info, ierr := f.Info()
			if ierr != nil {
				continue
			}
			out[strings.TrimSuffix(f.Name(), ".jsonl")] = info.Size()
		}
	}
	return out
}

// ClientLocalSessions 列出某账号名下「当前可见」的本地会话（可被克隆的那些）。
func (s *Service) ClientLocalSessions(uid string) []ClientSessionBrief {
	return clientLocalSessionsAt(workbuddyRoot(), uid)
}

// clientLocalSessionsAt 列出实现（数据根参数化，便于用临时目录做单测）。
//
// 口径与 WorkBuddy 侧边栏对齐：只列「有正文、未归档、未删除」的本地会话。
// 库里那些只有元数据的空壳行（automation 归档残留 + 历史切号克隆出来的副本）
// 不列——它们在 WorkBuddy 里打不开，复制过去也只是空行。
func clientLocalSessionsAt(root, uid string) []ClientSessionBrief {
	out := []ClientSessionBrief{}
	if uid == "" {
		return out
	}
	dbPath := filepath.Join(root, "workbuddy.db")
	if _, err := os.Stat(dbPath); err != nil {
		return out
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(3000)")
	if err != nil {
		return out
	}
	defer db.Close()

	cols := "id"
	if columnExistsDB(db, "sessions", "title") {
		cols += ", title"
	} else {
		cols += ", '' AS title"
	}
	if columnExistsDB(db, "sessions", "cwd") {
		cols += ", cwd"
	} else {
		cols += ", '' AS cwd"
	}
	if columnExistsDB(db, "sessions", "updated_at") {
		cols += ", updated_at"
	} else {
		cols += ", 0 AS updated_at"
	}
	q := "SELECT " + cols + " FROM sessions WHERE user_id = ? AND transport = 'local'"
	if columnExistsDB(db, "sessions", "deleted_at") {
		q += " AND deleted_at IS NULL"
	}
	// 已归档的会话在 WorkBuddy 侧边栏不显示，勾选它们也复制不出内容
	if columnExistsDB(db, "sessions", "status") {
		q += " AND status != 'archived'"
	}
	q += " ORDER BY updated_at DESC"

	rows, err := db.Query(q, uid)
	if err != nil {
		return out
	}
	defer rows.Close()

	sizes := clientSessionBodySizes(root)
	for rows.Next() {
		var id string
		var title, cwd sql.NullString
		var updated sql.NullInt64
		if err := rows.Scan(&id, &title, &cwd, &updated); err != nil {
			continue
		}
		if id == "" {
			continue
		}
		sz, has := sizes[id]
		// 只列真正有正文的会话。
		//
		// 本地库里堆积着大量「只有元数据、没有正文」的会话行：automation
		// 跑完归档留下空壳，之前每次切号又把这些空壳克隆一份给目标账号，
		// 于是越切越多（曾见过单账号 470 行、实际能打开的只有 15 条）。
		// 这些会话 WorkBuddy 侧边栏不显示，复制过去也只是空行，
		// 勾选它们既没用又会把目标账号的会话库继续撑大。
		if !has {
			continue
		}
		out = append(out, ClientSessionBrief{
			ID:        id,
			Title:     title.String, // title / cwd 在真实库里可能是 NULL
			Cwd:       cwd.String,
			UpdatedAt: updated.Int64,
			Bytes:     sz,
			HasBody:   has,
		})
	}
	return out
}

// pruneClientSessionSnapshots 只保留最近 keep 份会话库快照。
// 每次切号都会 VACUUM INTO 一份全库快照，不清理会一路涨到 GB 级。
// 只处理 sessions-*.db；同目录的 backup-*.info（登录态备份）不动。
func pruneClientSessionSnapshots(dir string, keep int) {
	if keep < 1 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type snap struct {
		path string
		mod  int64
	}
	var snaps []snap
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "sessions-") || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		snaps = append(snaps, snap{path: filepath.Join(dir, e.Name()), mod: info.ModTime().UnixNano()})
	}
	if len(snaps) <= keep {
		return
	}
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].mod > snaps[j].mod })
	for _, s := range snaps[keep:] {
		_ = os.Remove(s.path)
	}
}
