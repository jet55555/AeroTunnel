package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/license"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/server"
	"aerotunnel/internal/updater"
)

// AppVersion can be overridden at build time with -ldflags "-X main.AppVersion=x.y.z".
var AppVersion = "2.1.11"

func main() {
	cfgPath := flag.String("config", "data/server-config.json", "服务端配置文件路径")
	logFile := flag.String("log-file", "", "可选: 自动按大小轮转的日志文件路径 (20MB x 3)")
	resetPwd := flag.Bool("reset-password", false, "重置管理员密码为随机新密码并退出")
	reset2FA := flag.Bool("reset-2fa", false, "紧急关闭管理后台二次验证（2FA / TOTP）并退出")
	showVer := flag.Bool("version", false, "显示版本号")
	doUpdate := flag.Bool("update", false, "一行自更新至最新版本（校验 SHA-256、备份旧版、替换并重启服务，不动 data/）")
	doRollback := flag.Bool("rollback", false, "回滚至最近一次更新前的备份版本并重启服务")
	updateURL := flag.String("update-url", "", "可选: 自定义 latest.json 更新清单地址")
	updateProxy := flag.String("update-proxy", "", "可选: 下载镜像代理前缀（如 https://ghfast.top/）")
	updateForce := flag.Bool("update-force", false, "强制重新下载并覆盖当前版本")
	updateNoRestart := flag.Bool("update-no-restart", false, "更新或回滚后仅替换文件，不自动重启服务")
	flag.Parse()

	if *showVer {
		fmt.Printf("AeroTunnel Server v%s\n", AppVersion)
		return
	}

	if *doRollback {
		if _, err := updater.Rollback(updater.RollbackOptions{
			Role:      updater.RoleServer,
			NoRestart: *updateNoRestart,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *doUpdate {
		manifestURL := strings.TrimSpace(*updateURL)
		if manifestURL == "" {
			manifestURL = peekManifestURL(*cfgPath)
		}
		if _, err := updater.Run(context.Background(), updater.Options{
			Role:           updater.RoleServer,
			CurrentVersion: AppVersion,
			ManifestURL:    manifestURL,
			ProxyPrefix:    *updateProxy,
			Force:          *updateForce,
			NoRestart:      *updateNoRestart,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "[ERROR] %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := config.VerifyBuiltinDevFeeIntegrity(); err != nil {
		log.Fatalf("程序完整性校验失败，已拒绝启动: %v", err)
	}

	if *logFile != "" {
		rot, err := proxy.NewRotatingFileWriter(*logFile, 20, 3)
		if err != nil {
			log.Fatalf("初始化日志文件失败: %v", err)
		}
		defer rot.Close()
		log.SetOutput(io.MultiWriter(os.Stdout, rot))
	}

	cfg, initPass, err := config.LoadOrCreateServerConfig(*cfgPath)
	if err != nil {
		log.Fatalf("加载服务端配置失败: %v", err)
	}

	if *resetPwd {
		newPass := "aero-" + atcrypto.GenerateRandomHex(4)
		cfg.Lock()
		cfg.Web.Username = "admin"
		cfg.Web.PasswordHash = atcrypto.HashPassword(newPass)
		cfg.Unlock()
		if err := cfg.Save(); err != nil {
			log.Fatalf("保存重置密码失败: %v", err)
		}
		fmt.Printf("管理员账号已重置:\n  用户名: admin\n  新密码: %s\n", newPass)
		return
	}

	if *reset2FA {
		cfg.Lock()
		wasEnabled := cfg.Web.TOTPEnabled
		cfg.Web.TOTPEnabled = false
		cfg.Web.TOTPSecret = ""
		cfg.Web.TOTPRecoveryHashes = nil
		cfg.Web.TOTPLastStep = 0
		cfg.Unlock()
		if err := cfg.Save(); err != nil {
			log.Fatalf("保存重置 2FA 配置失败: %v", err)
		}
		if wasEnabled {
			fmt.Println("管理后台二次验证（2FA / TOTP）已紧急关闭并清空密钥与恢复码。若服务正在运行，请重启 aerotunnel-server 使配置生效。")
		} else {
			fmt.Println("当前配置未启用二次验证（2FA），已确保 2FA 字段清空。")
		}
		return
	}

	logger := proxy.NewLogBuffer(500)

	certDir := filepath.Dir(*cfgPath)
	certPath := cfg.Web.CertFile
	keyPath := cfg.Web.KeyFile
	if certPath == "" {
		certPath = filepath.Join(certDir, "server.crt")
	}
	if keyPath == "" {
		keyPath = filepath.Join(certDir, "server.key")
	}
	tlsCert, err := atcrypto.EnsureSelfSignedCert(certPath, keyPath, cfg.Tunnel.PublicHost)
	if err != nil {
		log.Fatalf("初始化 TLS 证书失败: %v", err)
	}
	certHolder := atcrypto.NewCertHolder(tlsCert)

	mgr := proxy.NewManager(cfg, logger, tlsCert)
	mgr.SetCertHolder(certHolder)
	mgr.SyncRules()

	ts := server.NewTunnelServer(cfg, mgr, logger, tlsCert)
	ts.SetCertHolder(certHolder)
	licenseMgr, licErr := license.NewManager(certDir, license.DefaultPublicKey())
	if licErr != nil {
		log.Fatalf("初始化授权模块失败: %v", licErr)
	}
	if hub := ts.FleetControlHub(); hub != nil {
		hub.SetLicenseManager(licenseMgr)
		if err := hub.SetStoreDir(filepath.Join(certDir, "fleet-control")); err != nil {
			log.Fatalf("初始化服务端矿场群控控制面失败: %v", err)
		}
		cfg.RLock()
		networkEnabled := cfg.FleetNetworkEnabled
		maintEnabled := cfg.FleetMaintenanceWindowEnabled
		maintStart := cfg.FleetMaintenanceWindowStart
		maintEnd := cfg.FleetMaintenanceWindowEnd
		cfg.RUnlock()
		hub.SetNetworkControlEnabled(networkEnabled)
		if err := hub.SetMaintenanceWindow(maintEnabled, maintStart, maintEnd); err != nil {
			log.Printf("服务端维护窗口配置无效，已按关闭处理: %v", err)
			_ = hub.SetMaintenanceWindow(false, "", "")
		}
	}
	if gpuHub := ts.GPUControlHub(); gpuHub != nil {
		gpuHub.SetLicenseManager(licenseMgr)
		if err := gpuHub.SetStoreDir(filepath.Join(certDir, "gpu-control")); err != nil {
			log.Fatalf("初始化服务端 GPU 控制面失败: %v", err)
		}
		cfg.RLock()
		gpuEnabled := cfg.GPUControlEnabled
		gpuTuning := cfg.GPUTuningEnabled
		gpuReboot := cfg.GPUHostRebootEnabled
		cfg.RUnlock()
		gpuHub.SetSwitches(gpuEnabled, gpuTuning, gpuReboot)
		if fleetHub := ts.FleetControlHub(); fleetHub != nil {
			gpuHub.SetMaintenanceCheck(func(nowSec int64) bool {
				return fleetHub.MaintenanceWindowActive(nowSec * 1000)
			})
		}
	}
	if err := ts.Restart(); err != nil {
		logger.Error("main", "隧道监听初始化失败: %v", err)
	}

	renewStopCh := make(chan struct{})
	defer close(renewStopCh)

	// Periodic fault-history maintenance: rotate/compact retention and close
	// open episodes left behind by stale or removed agents even when no new
	// snapshot arrives.
	go func() {
		ticker := time.NewTicker(server.FaultMaintenanceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-renewStopCh:
				return
			case <-ticker.C:
				if hub := ts.FaultHub(); hub != nil {
					if err := hub.Maintain(time.Now().UnixMilli()); err != nil {
						logger.Warn("fault", "故障历史定期维护失败: %v", err)
					}
				}
			}
		}
	}()

	var httpSrv *http.Server
	if cfg.Web.Enabled {
		panel := server.NewPanelServer(cfg, mgr, ts, logger, tlsCert, AppVersion)
		panel.SetLicenseManager(licenseMgr)
		panel.SetCertHolder(certHolder, certDir)
		if err := panel.SetFaultStore(filepath.Join(certDir, "fault-hub.json")); err != nil {
			logger.Warn("fault", "加载/启用服务端故障汇聚持久化失败，将仅使用内存: %v", err)
		}
		panel.StartACMERenewLoop(renewStopCh)
		panel.StartAlertMonitorLoop(renewStopCh)
		httpSrv = panel.BuildHTTPServer()

		scheme := "http"
		if cfg.Web.EnableTLS {
			scheme = "https"
		}
		basePath := config.NormalizeBasePath(cfg.Web.BasePath)
		if basePath == "/" {
			basePath = ""
		}

		ln, err := net.Listen("tcp", httpSrv.Addr)
		if err != nil {
			log.Fatalf("管理后台监听 %s 失败: %v", httpSrv.Addr, err)
		}
		logger.Info("main", "AeroTunnel Server v%s 启动成功", AppVersion)
		logger.Info("main", "管理后台地址: %s://<服务器IP>:%d%s/", scheme, cfg.Web.Port, basePath)
		if initPass != "" {
			fmt.Println("================================================================")
			fmt.Printf("  AeroTunnel Server v%s 首次初始化完成\n", AppVersion)
			fmt.Printf("  管理后台地址: %s://<服务器IP>:%d%s/\n", scheme, cfg.Web.Port, basePath)
			fmt.Printf("  初始用户名:   %s\n", cfg.Web.Username)
			fmt.Printf("  初始密码:     %s\n", initPass)
			fmt.Printf("  隧道监听端口: %d (协议: ATTP v1 %s/%s)\n", cfg.Tunnel.Port, cfg.Tunnel.Transport, cfg.Tunnel.Cipher)
			fmt.Println("  提示: 登录后请及时在「系统设置」中修改密码与路径")
			fmt.Println("================================================================")
		}

		go func() {
			var serveErr error
			if cfg.Web.EnableTLS {
				serveErr = httpSrv.ServeTLS(ln, "", "")
			} else {
				serveErr = httpSrv.Serve(ln)
			}
			if serveErr != nil && serveErr != http.ErrServerClosed {
				logger.Error("web", "管理后台异常退出: %v", serveErr)
			}
		}()
	} else {
		logger.Info("main", "AeroTunnel Server v%s 已启动（无头模式，Web UI 已禁用）", AppVersion)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	logger.Info("main", "收到退出信号，正在优雅关闭...")
	if httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = httpSrv.Shutdown(ctx)
		cancel()
	}
	ts.Shutdown()
	mgr.Shutdown()
}

func peekManifestURL(cfgPath string) string {
	candidates := []string{cfgPath}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "data", "server-config.json"))
	}
	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var partial struct {
			UpdateManifestURL string `json:"update_manifest_url"`
		}
		if json.Unmarshal(data, &partial) == nil && strings.TrimSpace(partial.UpdateManifestURL) != "" {
			return strings.TrimSpace(partial.UpdateManifestURL)
		}
	}
	return ""
}
