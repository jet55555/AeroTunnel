package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"aerotunnel/internal/client"
	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/token"
	"aerotunnel/internal/updater"
)

// AppVersion can be overridden at build time with -ldflags "-X main.AppVersion=x.y.z".
var AppVersion = "1.0.13"

func main() {
	cfgPath := flag.String("config", "data/client-config.json", "客户端配置文件路径")
	logFile := flag.String("log-file", "", "可选: 自动按大小轮转的日志文件路径 (20MB x 3)")
	importTok := flag.String("token", "", "可选: 启动时直接导入 AT1.xxx 节点接入码")
	webPort := flag.Int("web-port", 0, "可选: 覆盖本地 Web 控制台端口")
	showVer := flag.Bool("version", false, "显示版本号")
	doUpdate := flag.Bool("update", false, "一行自更新至最新版本（校验 SHA-256、备份旧版、替换并重启，不动 data/）")
	doRollback := flag.Bool("rollback", false, "回滚至最近一次更新前的备份版本并重启")
	updateURL := flag.String("update-url", "", "可选: 自定义 latest.json 更新清单地址")
	updateProxy := flag.String("update-proxy", "", "可选: 下载镜像代理前缀（如 https://ghfast.top/）")
	updateForce := flag.Bool("update-force", false, "强制重新下载并覆盖当前版本")
	updateNoRestart := flag.Bool("update-no-restart", false, "更新或回滚后仅替换文件，不自动重启服务")
	flag.Parse()

	if *showVer {
		fmt.Printf("AeroTunnel Client v%s\n", AppVersion)
		return
	}

	if *doRollback {
		if _, err := updater.Rollback(updater.RollbackOptions{
			Role:      updater.RoleClient,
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
		if manifestURL == "" && strings.TrimSpace(client.DefaultUpdateManifestURL) != "" {
			manifestURL = strings.TrimSpace(client.DefaultUpdateManifestURL)
		}
		if _, err := updater.Run(context.Background(), updater.Options{
			Role:           updater.RoleClient,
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

	if *logFile != "" {
		rot, err := proxy.NewRotatingFileWriter(*logFile, 20, 3)
		if err != nil {
			log.Fatalf("初始化日志文件失败: %v", err)
		}
		defer rot.Close()
		log.SetOutput(io.MultiWriter(os.Stdout, rot))
	}

	cfg, err := config.LoadOrCreateClientConfig(*cfgPath)
	if err != nil {
		log.Fatalf("加载客户端配置失败: %v", err)
	}
	if *webPort > 0 && *webPort <= 65535 {
		cfg.Lock()
		cfg.WebPort = uint16(*webPort)
		cfg.Unlock()
		_ = cfg.Save()
	}

	if *importTok != "" {
		nt, err := token.Decode(*importTok)
		if err != nil {
			log.Fatalf("解析接入码失败: %v", err)
		}
		cfg.Lock()
		cfg.Title = nt.Title
		cfg.ServerAddr = nt.ServerAddr
		cfg.BackupServerAddr = nt.BackupServer
		cfg.PSK = nt.PSK
		cfg.Cipher = nt.Cipher
		cfg.Transport = nt.Transport
		cfg.SNI = nt.SNI
		cfg.ObfsPadding = nt.ObfsPadding
		cfg.Compress = nt.Compress
		if nt.CompressLevel >= 1 && nt.CompressLevel <= 9 {
			cfg.CompressLevel = nt.CompressLevel
		}
		next := make([]config.ClientMapping, 0, len(nt.Ports))
		for _, p := range nt.Ports {
			lp := p.LocalPort
			if lp == 0 {
				lp = p.RemotePort
			}
			next = append(next, config.ClientMapping{
				ID:         "m-" + atcrypto.GenerateRandomHex(4),
				Name:       p.Name,
				Enabled:    true,
				LocalBind:  "0.0.0.0",
				LocalPort:  lp,
				RemotePort: p.RemotePort,
				Protocol:   p.Protocol,
			})
		}
		cfg.Mappings = next
		cfg.Unlock()
		_ = cfg.Save()
	}

	logger := proxy.NewLogBuffer(500)
	engine := client.NewEngine(cfg, logger)
	engine.SyncMappings()

	console := client.NewWebConsole(cfg, engine, logger, AppVersion)
	httpSrv := console.BuildHTTPServer()

	logger.Info("main", "AeroTunnel Client v%s 启动成功", AppVersion)
	logger.Info("main", "本地 Web 控制台: http://127.0.0.1:%d/", cfg.WebPort)

	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("web", "本地 Web 控制台监听失败: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	logger.Info("main", "收到退出信号，正在优雅关闭...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(ctx)
	cancel()
	engine.Shutdown()
}

func peekManifestURL(cfgPath string) string {
	candidates := []string{cfgPath}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "data", "client-config.json"))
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
