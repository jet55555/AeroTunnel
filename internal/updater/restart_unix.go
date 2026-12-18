//go:build !windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// restartManagedService detects the systemd unit (or OpenWrt init.d script) managing targetPath and restarts it.
func restartManagedService(role, targetPath string) (bool, string) {
	if _, err := os.Stat("/etc/openwrt_version"); err == nil && role == RoleClient {
		initScript := "/etc/init.d/aerotunnel-client"
		if _, err := os.Stat(initScript); err == nil {
			if out, err := exec.Command(initScript, "restart").CombinedOutput(); err == nil {
				return true, "已重启 OpenWrt 服务 aerotunnel-client"
			} else {
				return false, fmt.Sprintf("自动重启 OpenWrt 服务失败，请手动执行 %s restart（%s）", initScript, strings.TrimSpace(string(out)))
			}
		}
	}

	if _, err := exec.LookPath("systemctl"); err == nil {
		if unit := detectSystemdUnit(role, targetPath); unit != "" {
			if out, err := exec.Command("systemctl", "restart", unit).CombinedOutput(); err == nil {
				return true, fmt.Sprintf("已自动重启 systemd 服务: %s", unit)
			} else {
				return false, fmt.Sprintf("自动重启 systemd 服务 %s 失败，请手动执行 sudo systemctl restart %s（%s）", unit, unit, strings.TrimSpace(string(out)))
			}
		}
	}

	return false, "程序文件已替换完成；未检测到托管服务，请手动重启正在运行的进程以生效。"
}

// detectSystemdUnit searches systemd unit files whose ExecStart references targetPath,
// falling back to default unit names only if they exist.
func detectSystemdUnit(role, targetPath string) string {
	unitDirs := []string{"/etc/systemd/system", "/lib/systemd/system", "/usr/lib/systemd/system"}
	cleanTarget := filepath.Clean(targetPath)
	for _, dir := range unitDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".service") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			if unitReferencesPath(string(data), cleanTarget) {
				return e.Name()
			}
		}
	}

	defaultName := "aerotunnel-client.service"
	if role == RoleServer {
		defaultName = "aerotunnel-server.service"
	}
	if _, err := os.Stat(filepath.Join("/etc/systemd/system", defaultName)); err == nil {
		return defaultName
	}
	return ""
}

func unitReferencesPath(unitContent, targetPath string) bool {
	for _, line := range strings.Split(unitContent, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "ExecStart="))
		val = strings.TrimLeft(val, "-@+!")
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		var exe string
		if strings.HasPrefix(val, `"`) {
			if idx := strings.Index(val[1:], `"`); idx >= 0 {
				exe = val[1 : idx+1]
			}
		} else {
			fields := strings.Fields(val)
			if len(fields) > 0 {
				exe = fields[0]
			}
		}
		if exe != "" && filepath.Clean(exe) == targetPath {
			return true
		}
	}
	return false
}
