//go:build windows

package api

import (
	"strings"
	"testing"
)

func TestWindowsUpdateHelperScript(t *testing.T) {
	script := windowsUpdateHelperScript(4321, `C:\Users\O'Brien\Desktop\Muxoo-Bot-windows-amd64.exe.old.exe`,
		`C:\Users\O'Brien\Desktop\BuddyBot.new.exe`, `C:\Users\O'Brien\Desktop\Muxoo-Bot-windows-amd64.exe`)
	for _, want := range []string{
		"$oldPid = 4321",
		`C:\Users\O''Brien\Desktop\Muxoo-Bot-windows-amd64.exe.old.exe`,
		`C:\Users\O''Brien\Desktop\BuddyBot.new.exe`,
		`C:\Users\O''Brien\Desktop\Muxoo-Bot-windows-amd64.exe`,
		"Stop-Process -Id $oldPid -Force",
		"Start-Process -FilePath",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("helper script missing %q:\n%s", want, script)
		}
	}
	// 顺序：等待旧进程 → 删旧文件 → 启动新版本
	iWait := strings.Index(script, "while ((Get-Date)")
	iDel := strings.Index(script, "Remove-Item -LiteralPath")
	iStart := strings.Index(script, "Start-Process -FilePath")
	if iWait < 0 || iDel < 0 || iStart < 0 || !(iWait < iDel && iDel < iStart) {
		t.Fatalf("helper script order invalid: wait=%d del=%d start=%d", iWait, iDel, iStart)
	}
}
