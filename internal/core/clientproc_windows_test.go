package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 回归背景：Windows 新版客户端（5.13+）安装布局是「启动器 + versions\<ver>\WorkBuddy-app.exe」，
// 运行时启动器已退出，只剩版本目录里的真实 Electron 进程（含 GPU/renderer 等子进程）。
// 旧实现只看配置路径的 tasklist 映像名 / $_.Path -eq 启动器，导致检测不到、也杀不掉真实进程。

func TestOfficialClientInstallRootAndPrefix(t *testing.T) {
	root := filepath.Join("Program Files", "WorkBuddy")
	launcher := filepath.Join(root, "WorkBuddy.exe")
	versioned := filepath.Join(root, "versions", "5.13.2", "WorkBuddy-app.exe")

	if got := officialClientInstallRoot(launcher); got != root {
		t.Fatalf("启动器路径应推导出安装根目录 %q，得到 %q", root, got)
	}
	if got := officialClientInstallRoot(versioned); got != root {
		t.Fatalf("versions 下真实进程应推导出安装根目录 %q，得到 %q", root, got)
	}
	if got := officialClientProductPrefix(launcher); got != "workbuddy" {
		t.Fatalf("启动器产品前缀应为 workbuddy，得到 %q", got)
	}
	if got := officialClientProductPrefix(versioned); got != "workbuddy" {
		t.Fatalf("WorkBuddy-app.exe 产品前缀应为 workbuddy，得到 %q", got)
	}
}

func TestIsOfficialClientProcess(t *testing.T) {
	root := filepath.Join("Program Files", "WorkBuddy")
	launcher := filepath.Join(root, "WorkBuddy.exe")
	versioned := filepath.Join(root, "versions", "5.13.2", "WorkBuddy-app.exe")

	cases := []struct {
		name string
		proc string
		bin  string
		want bool
	}{
		{"与配置路径完全相同", launcher, launcher, true},
		{"版本目录下的真实主进程", versioned, launcher, true},
		{"大小写不同也识别", strings.ToUpper(versioned), launcher, true},
		{"配置为真实进程时启动器也算同族", launcher, versioned, true},
		{"同族辅助进程", filepath.Join(root, "WorkBuddyHelper.exe"), launcher, true},
		{"更新服务不算界面客户端", filepath.Join(root, "WorkBuddyUpdateService.exe"), launcher, false},
		{"卸载器不算", filepath.Join(root, "Uninstall WorkBuddy.exe"), launcher, false},
		{"其它目录的同名进程不误伤", filepath.Join("OtherApp", "WorkBuddy-app.exe"), launcher, false},
		{"同目录其它产品不误伤", filepath.Join(root, "CrashReporter.exe"), launcher, false},
		{"空路径", "", launcher, false},
	}
	for _, c := range cases {
		if got := isOfficialClientProcess(c.proc, c.bin); got != c.want {
			t.Errorf("%s: isOfficialClientProcess(%q, %q) = %v，期望 %v", c.name, c.proc, c.bin, got, c.want)
		}
	}
}

func TestDecodeWindowsProcessList(t *testing.T) {
	arr := []byte(`[{"ProcessId":12472,"ExecutablePath":"C:\\Program Files\\WorkBuddy\\versions\\5.13.2\\WorkBuddy-app.exe"},{"ProcessId":20188,"ExecutablePath":"C:\\Program Files\\WorkBuddy\\versions\\5.13.2\\WorkBuddy-app.exe"}]`)
	got, err := decodeWindowsProcessList(arr)
	if err != nil || len(got) != 2 || got[0].PID != 12472 || !strings.HasSuffix(got[0].Path, "WorkBuddy-app.exe") {
		t.Fatalf("解析数组失败: %v %+v", err, got)
	}
	one, err := decodeWindowsProcessList([]byte(`{"ProcessId":7,"ExecutablePath":"C:\\x\\WorkBuddy.exe"}`))
	if err != nil || len(one) != 1 || one[0].PID != 7 {
		t.Fatalf("解析单对象失败: %v %+v", err, one)
	}
	empty, err := decodeWindowsProcessList([]byte("\ufeff  \r\n"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("空输出应返回空列表: %v %+v", err, empty)
	}
}

func TestResolveOfficialClientLaunchBin(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows 版本化布局解析仅在 Windows 生效")
	}
	tmp := t.TempDir()
	root := filepath.Join(tmp, "WorkBuddy")
	verOld := filepath.Join(root, "versions", "5.9.4")
	verNew := filepath.Join(root, "versions", "5.13.2")
	for _, d := range []string{verOld, verNew} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	launcher := filepath.Join(root, "WorkBuddy.exe")
	oldApp := filepath.Join(verOld, "WorkBuddy-app.exe")
	newApp := filepath.Join(verNew, "WorkBuddy-app.exe")
	for _, f := range []string{launcher, oldApp, newApp} {
		if err := os.WriteFile(f, []byte("stub"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := resolveOfficialClientLaunchBin(launcher); got != newApp {
		t.Fatalf("应选择最高版本的真实进程 %q，得到 %q", newApp, got)
	}
	// 没有 versions 目录时回退配置路径
	flat := filepath.Join(tmp, "Legacy")
	if err := os.MkdirAll(flat, 0o755); err != nil {
		t.Fatal(err)
	}
	flatBin := filepath.Join(flat, "WorkBuddy.exe")
	if err := os.WriteFile(flatBin, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolveOfficialClientLaunchBin(flatBin); got != flatBin {
		t.Fatalf("无 versions 目录应回退配置路径 %q，得到 %q", flatBin, got)
	}
}

// TestWindowsOfficialClientProcessDetectionAndStop 用系统自带的 ping.exe 改名为
// WorkBuddy-app.exe，伪造出「<root>\versions\<ver>\WorkBuddy-app.exe」布局，验证真实 OS 层面：
//  1. clientProcessRunning 能识别版本目录下的真实进程（旧实现按启动器映像名查 tasklist 会漏报）；
//  2. stopOfficialClient 能结束该进程族并确认退出。
func TestWindowsOfficialClientProcessDetectionAndStop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅 Windows 进程族逻辑")
	}
	src := filepath.Join(os.Getenv("SystemRoot"), "System32", "ping.exe")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("找不到 ping.exe，跳过: %v", err)
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Skipf("读取 ping.exe 失败: %v", err)
	}
	root := filepath.Join(t.TempDir(), "WorkBuddy")
	verDir := filepath.Join(root, "versions", "9.9.9")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(root, "WorkBuddy.exe")
	if err := os.WriteFile(launcher, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(verDir, "WorkBuddy-app.exe")
	if err := os.WriteFile(fake, raw, 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(fake, "-n", "60", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动伪造客户端进程失败: %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	deadline := time.Now().Add(8 * time.Second)
	for !clientProcessRunning(launcher) {
		if time.Now().After(deadline) {
			t.Fatalf("clientProcessRunning 未识别到 versions 目录下的真实进程 %s", fake)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if pids, perr := windowsOfficialClientPIDs(launcher); perr != nil || len(pids) == 0 {
		t.Fatalf("windowsOfficialClientPIDs 应返回至少一个 PID: %v %v", pids, perr)
	}
	if err := stopOfficialClient(launcher, launcher); err != nil {
		t.Fatalf("stopOfficialClient 失败: %v", err)
	}
	if clientProcessRunning(launcher) {
		t.Fatalf("stopOfficialClient 返回后仍检测到客户端进程")
	}
}
