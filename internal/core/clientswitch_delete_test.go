package core

import (
	"os"
	"path/filepath"
	"testing"
)

// 删除官方登录位备份：只允许删 clientswitch 目录下的 backup-*.info，
// 其余文件名与越界路径必须被拒绝（防止 ../ 之类的误删）。
func TestClientDeleteSwitchBackup(t *testing.T) {
	svc := newTestService(t)
	dir := svc.clientSwitchBackupDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("建备份目录失败: %v", err)
	}

	okName := "backup-20260101-120000.info"
	okPath := filepath.Join(dir, okName)
	if err := os.WriteFile(okPath, []byte("x"), 0o600); err != nil {
		t.Fatalf("写备份失败: %v", err)
	}
	keepPath := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(keepPath, []byte("x"), 0o600); err != nil {
		t.Fatalf("写参照文件失败: %v", err)
	}

	if err := svc.ClientDeleteSwitchBackup(okName); err != nil {
		t.Fatalf("删除合法备份失败: %v", err)
	}
	if _, err := os.Stat(okPath); !os.IsNotExist(err) {
		t.Fatal("备份文件应被删除")
	}
	if _, err := os.Stat(keepPath); err != nil {
		t.Fatal("同目录的其他文件不应被动")
	}

	// 非 backup- 前缀 / 非 .info 后缀：拒绝
	if err := svc.ClientDeleteSwitchBackup("keep.txt"); err == nil {
		t.Fatal("非 backup-*.info 文件名应被拒绝")
	}
	if err := svc.ClientDeleteSwitchBackup("backup-x.txt"); err == nil {
		t.Fatal("后缀不符的文件名应被拒绝")
	}
	// 越界路径：拒绝
	if err := svc.ClientDeleteSwitchBackup("../keep.txt"); err == nil {
		t.Fatal("越界路径应被拒绝")
	}
	if err := svc.ClientDeleteSwitchBackup(""); err == nil {
		t.Fatal("空文件名应被拒绝")
	}
}
