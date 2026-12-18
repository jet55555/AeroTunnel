//go:build windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const windowsClientTaskName = "AeroTunnelClient"

// restartManagedService stops other running client processes and restarts the Windows
// Scheduled Task (or run-hidden.vbs / exe) so the updated binary takes effect immediately.
func restartManagedService(role, targetPath string) (bool, string) {
	if role != RoleClient {
		return false, "程序文件已替换完成；请手动重启服务端进程以生效。"
	}

	stopOtherClientProcesses(os.Getpid())

	if exec.Command("schtasks", "/Query", "/TN", windowsClientTaskName).Run() == nil {
		_ = exec.Command("schtasks", "/End", "/TN", windowsClientTaskName).Run()
		time.Sleep(500 * time.Millisecond)
		if out, err := exec.Command("schtasks", "/Run", "/TN", windowsClientTaskName).CombinedOutput(); err == nil {
			return true, fmt.Sprintf("已重启 Windows 计划任务: %s", windowsClientTaskName)
		} else {
			return false, fmt.Sprintf("计划任务 %s 启动失败，请手动启动客户端（%s）", windowsClientTaskName, strings.TrimSpace(string(out)))
		}
	}

	installDir := filepath.Dir(targetPath)
	vbsPath := filepath.Join(installDir, "run-hidden.vbs")
	if _, err := os.Stat(vbsPath); err == nil {
		if err := exec.Command("wscript.exe", vbsPath).Start(); err == nil {
			return true, "已通过 run-hidden.vbs 后台重新启动客户端"
		}
	}

	cfgPath := filepath.Join(installDir, "data", "client-config.json")
	logPath := filepath.Join(installDir, "data", "client.log")
	if _, err := os.Stat(cfgPath); err == nil {
		cmd := exec.Command(targetPath, "-config", cfgPath, "-log-file", logPath)
		cmd.Dir = installDir
		if err := cmd.Start(); err == nil {
			return true, fmt.Sprintf("已在后台启动新版客户端 (PID: %d)", cmd.Process.Pid)
		}
	}

	return false, "程序文件已替换完成；请重新启动客户端以生效。"
}

func stopOtherClientProcesses(selfPID int) {
	// Terminate other running aerotunnel-client.exe instances (never kill our own updater PID).
	script := fmt.Sprintf(
		`Get-Process -Name 'aerotunnel-client' -ErrorAction SilentlyContinue | Where-Object { $_.Id -ne %s } | Stop-Process -Force -ErrorAction SilentlyContinue`,
		strconv.Itoa(selfPID),
	)
	_ = exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script).Run()
	time.Sleep(400 * time.Millisecond)
}
