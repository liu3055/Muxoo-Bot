package core

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// 会话族映射（session_links.json）：记录「同一会话在各账号下的副本」关系。
//
// key = 某个副本的会话 id，value = 该会话族的原始会话 id（首次克隆时的源会话）。
// 切号勾选会话时：
//   - 目标账号已有同族会话（原会话）→ 把源会话的最新正文/元数据同步回原会话，
//     不再新建第二个副本；
//   - 目标账号没有同族会话 → 才新建克隆（新 id），并把新 id 登记到同一个 origin。
//
// 没有记录的会话以自身为 origin（自身就是原始会话）。

const sessionLinksFile = "session_links.json"

type sessionLinksDoc struct {
	Links map[string]string `json:"links"`
}

func sessionLinksPath(backupDir string) string {
	return filepath.Join(backupDir, sessionLinksFile)
}

func loadSessionLinksAt(backupDir string) map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(sessionLinksPath(backupDir))
	if err != nil || len(raw) == 0 {
		return out
	}
	var doc sessionLinksDoc
	if json.Unmarshal(raw, &doc) == nil {
		for k, v := range doc.Links {
			if k != "" && v != "" {
				out[k] = v
			}
		}
	}
	return out
}

func saveSessionLinksAt(backupDir string, links map[string]string) error {
	if backupDir == "" {
		return nil
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(sessionLinksDoc{Links: links}, "", "  ")
	if err != nil {
		return err
	}
	p := sessionLinksPath(backupDir)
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

// sessionOriginOf 解析会话所属族的原始会话 id（最多跟随 8 跳，防脏数据成环）。
func sessionOriginOf(links map[string]string, id string) string {
	cur := id
	for i := 0; i < 8; i++ {
		p := links[cur]
		if p == "" || p == cur {
			break
		}
		cur = p
	}
	return cur
}

// linkSession 把会话 id 归入 family（origin 必须是该族的原始会话 id）。
// 原始会话自身不登记（无映射即自身 origin）。
func linkSession(links map[string]string, id, origin string) {
	if id == "" || origin == "" {
		return
	}
	if id == origin {
		delete(links, id)
		return
	}
	links[id] = origin
}
