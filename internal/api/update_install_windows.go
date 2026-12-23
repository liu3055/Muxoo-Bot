//go:build windows

package api

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const createNoWindow = 0x08000000

// 残留清理：上一次自动更新被中断时，运行目录里会留下备份与新包，
// 此时旧进程已退出、文件不再被占用，启动时直接清掉。
func init() {
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Dir(exePath)
	_ = os.Remove(exePath + ".old.exe")
	_ = os.Remove(filepath.Join(dir, "BuddyBot.new.exe"))
}

// installWindows 安装更新。便携 exe：rename 自替换后重启；
// NSIS 安装器：静默模式重装（安装器自带 UAC 提权），装完退出。
func installUpdate(updateExe string, isNSIS bool) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	if isNSIS {
		// 静默安装：安装器进程独立运行并自行提权；当前应用退出让出文件
		cmd := exec.Command(updateExe, "/S")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("启动安装器失败: %w", err)
		}
		quitApp()
		return nil
	}

	// 便携 exe 自替换：Windows 允许重命名运行中的 exe，但不允许覆盖/删除
	dir := filepath.Dir(exePath)
	newExe := filepath.Join(dir, "BuddyBot.new.exe")
	oldExe := exePath + ".old.exe"
	if err := copyFile(updateExe, newExe); err != nil {
		return fmt.Errorf("准备新版本失败: %w", err)
	}
	if err := os.Rename(exePath, oldExe); err != nil {
		_ = os.Remove(newExe)
		return fmt.Errorf("备份当前版本失败: %w", err)
	}
	if err := os.Rename(newExe, exePath); err != nil {
		_ = os.Rename(oldExe, exePath) // 回滚
		return fmt.Errorf("替换主程序失败: %w", err)
	}

	// 用独立的系统脚本助手等待旧进程完全退出后再清理 .old.exe 并拉起新版本。
	// 注意不能简单「延迟 2 秒再 start」：app.Quit() 退出、释放单实例互斥体可能超过 2 秒，
	// 新进程会被单实例保护拦下直接退出；旧 .old.exe 也会残留在桌面被误点（仍显示旧版本号）。
	oldPid := os.Getpid()
	script := windowsUpdateHelperScript(oldPid, oldExe, newExe, exePath)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("计划重启失败（新版已就位，重启应用即生效）: %w", err)
	}
	quitApp()
	return nil
}

// windowsUpdateHelperScript 生成更新助手脚本：等待旧进程退出（超时则结束它）→ 清理
// .old.exe / 临时新文件 → 若新版本尚未被手动启动则拉起它。路径按 PowerShell 单引号规则转义。
func windowsUpdateHelperScript(oldPid int, oldExe, newExe, exePath string) string {
	ps := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return fmt.Sprintf(`$ErrorActionPreference = 'SilentlyContinue'
$oldPid = %d
$deadline = (Get-Date).AddSeconds(15)
while ((Get-Date) -lt $deadline -and (Get-Process -Id $oldPid -ErrorAction SilentlyContinue)) { Start-Sleep -Milliseconds 150 }
$p = Get-Process -Id $oldPid -ErrorAction SilentlyContinue
if ($p -and $p.ProcessName -like 'Muxoo*') { Stop-Process -Id $oldPid -Force -ErrorAction SilentlyContinue }
Start-Sleep -Milliseconds 400
for ($i = 0; $i -lt 20; $i++) { Remove-Item -LiteralPath %s -Force -ErrorAction SilentlyContinue; if (-not (Test-Path -LiteralPath %s)) { break }; Start-Sleep -Milliseconds 200 }
Remove-Item -LiteralPath %s -Force -ErrorAction SilentlyContinue
$exeName = [System.IO.Path]::GetFileNameWithoutExtension(%s)
if (-not (Get-Process -Name $exeName -ErrorAction SilentlyContinue)) { Start-Process -FilePath %s }
`, oldPid, ps(oldExe), ps(oldExe), ps(newExe), ps(exePath), ps(exePath))
}
