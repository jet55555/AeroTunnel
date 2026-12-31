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
	"sync"
	"syscall"
	"time"

	"aerotunnel/internal/client"
	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/token"
	"aerotunnel/internal/updater"
	"aerotunnel/internal/web"
)

// AppVersion can be overridden at build time with -ldflags "-X main.AppVersion=x.y.z".
var AppVersion = "2.1.11"

func main() {
	if isCLIOnlyArgs(os.Args[1:]) {
		attachConsoleForCLI()
	}

	cfgPath := flag.String("config", "data/client-config.json", "客户端配置文件路径")
	logFile := flag.String("log-file", "", "可选: 自动按大小轮转的日志文件路径 (20MB x 3)")
	importTok := flag.String("token", "", "可选: 启动时直接导入 AT1.xxx 节点接入码")
	webPort := flag.Int("web-port", 0, "可选: 覆盖本地 Web 控制台端口")
	noTray := flag.Bool("no-tray", false, "禁用 Windows 系统托盘图标")
	noOpen := flag.Bool("no-open", false, "启动时不自动打开浏览器控制台")
	gpuNodeOnly := flag.Bool("gpu-node", false, "仅作为 GPU 主机节点运行（启用内嵌 GPU Agent，不建立隧道映射）")
	showVer := flag.Bool("version", false, "显示版本号")
	doUpdate := flag.Bool("update", false, "一行自更新至最新版本（校验 SHA-256、备份旧版、替换并重启，不动 data/）")
	doRollback := flag.Bool("rollback", false, "回滚至最近一次更新前的备份版本并重启")
	updateURL := flag.String("update-url", "", "可选: 自定义 latest.json 更新清单地址")
	updateProxy := flag.String("update-proxy", "", "可选: 下载镜像代理前缀（如 https://ghfast.top/）")
	updateForce := flag.Bool("update-force", false, "强制重新下载并覆盖当前版本")
	updateNoRestart := flag.Bool("update-no-restart", false, "更新或回滚后仅替换文件，不自动重启服务")
	configureWeb := flag.Bool("configure-web", false, "仅配置本地控制台监听地址/管理密码并退出（安装脚本使用）")
	webBind := flag.String("web-bind", "", "配合 -configure-web：控制台监听地址，127.0.0.1 或本机局域网 IP")
	webPasswordStdin := flag.Bool("web-password-stdin", false, "配合 -configure-web：从标准输入读取新的客户端管理密码")
	flag.Parse()

	var cfgExplicit, logExplicit bool
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "config":
			cfgExplicit = true
		case "log-file":
			logExplicit = true
		}
	})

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

	*cfgPath, *logFile = resolveDefaultWindowsPaths(*cfgPath, *logFile, cfgExplicit, logExplicit)

	if *configureWeb {
		if strings.TrimSpace(*webBind) == "" && !*webPasswordStdin {
			fmt.Fprintln(os.Stderr, "配置客户端控制台失败: 至少需要 -web-bind 或 -web-password-stdin")
			os.Exit(2)
		}
		var newPassword string
		if *webPasswordStdin {
			data, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取客户端管理密码失败: %v\n", err)
				os.Exit(1)
			}
			newPassword = strings.TrimRight(string(data), "\r\n")
		}
		cfg, err := config.LoadOrCreateClientConfig(*cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "加载客户端配置失败: %v\n", err)
			os.Exit(1)
		}
		if err := applyClientWebConfig(cfg, *webBind, newPassword, *webPasswordStdin); err != nil {
			fmt.Fprintf(os.Stderr, "配置客户端控制台失败: %v\n", err)
			os.Exit(1)
		}
		if err := cfg.Save(); err != nil {
			fmt.Fprintf(os.Stderr, "保存客户端配置失败: %v\n", err)
			os.Exit(1)
		}
		cfg.RLock()
		savedBind := cfg.WebBind
		cfg.RUnlock()
		fmt.Printf("客户端控制台配置已保存: 监听地址 %s\n", savedBind)
		return
	}

	if *logFile != "" {
		rot, err := proxy.NewRotatingFileWriter(*logFile, 20, 3)
		if err != nil {
			log.Fatalf("初始化日志文件失败: %v", err)
		}
		defer rot.Close()
		log.SetOutput(newSafeLogWriter(rot, stdoutForLogger()))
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

	if *gpuNodeOnly {
		cfg.Lock()
		cfg.GPUNodeEnabled = true
		cfg.GPUGatewayEnabled = false
		cfg.Unlock()
		if err := cfg.Save(); err != nil {
			log.Printf("保存 GPU 主机节点模式配置失败: %v", err)
		}
	}

	cfg.RLock()
	activeWebPort := cfg.WebPort
	activeBasePath := cfg.WebBasePath
	cfg.RUnlock()
	consoleURL := formatConsoleURL(activeWebPort, activeBasePath)
	dataDir := filepath.Dir(*cfgPath)

	releaseInstance, alreadyRunning := acquireSingleInstance(activeWebPort, consoleURL, !*noOpen)
	if alreadyRunning {
		return
	}
	defer releaseInstance()

	logger := proxy.NewLogBuffer(500)
	engine := client.NewEngine(cfg, logger)
	if !*gpuNodeOnly {
		engine.SyncMappings()
	}

	cfg.RLock()
	fleetCfg := client.ToMinerFleetConfig(cfg.Fleet)
	cfg.RUnlock()
	fleetStatePath := filepath.Join(dataDir, "fleet-state.json")
	fleetMgr := miner.NewManager(fleetStatePath, fleetCfg, logger)

	console := client.NewWebConsole(cfg, engine, logger, AppVersion)
	console.SetFleetManager(fleetMgr)
	controlAgent := client.NewControlAgent(engine, fleetMgr, logger, AppVersion, dataDir)
	console.SetControlAgent(controlAgent)
	gpuGateway := client.NewGPUGateway(engine, logger, cfg, AppVersion, dataDir)
	console.SetGPUGateway(gpuGateway)
	gpuNode := client.NewGPUNode(cfg, logger, AppVersion, dataDir)
	console.SetGPUNode(gpuNode)
	gpuGateway.SetLocalNode(gpuNode)
	defer gpuNode.Close()
	httpSrv := console.BuildHTTPServer()

	logger.Info("main", "AeroTunnel Client v%s 启动成功", AppVersion)
	logger.Info("main", "本地 Web 控制台: %s", consoleURL)

	ln, listenErr := net.Listen("tcp", httpSrv.Addr)
	if listenErr != nil {
		logger.Error("web", "本地 Web 控制台监听失败: %v", listenErr)
	} else {
		go func() {
			if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
				logger.Error("web", "本地 Web 控制台监听失败: %v", err)
			}
		}()
		if !*noOpen {
			openInBrowser(consoleURL)
		}
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	requestStop := func() {
		stopOnce.Do(func() {
			close(stopCh)
		})
	}

	// Fault summaries are derived data: they stay in memory locally and are
	// sent only as metadata through the already configured encrypted Mux
	// tunnel. This never touches miner control surfaces.
	if !*gpuNodeOnly {
		faultReporter := client.NewFaultReporter(engine, fleetMgr, logger, AppVersion)
		if err := faultReporter.SetHistoryStore(filepath.Join(dataDir, "fault-history.ndjson")); err != nil {
			logger.Warn("fault", "加载本地故障历史缓冲失败，将仅使用内存: %v", err)
		}
		console.SetFaultReporter(faultReporter)
		go faultReporter.Run(stopCh)
		go controlAgent.Run(stopCh)
		go gpuGateway.Run(stopCh)
	}

	if !*noTray {
		trayCtrl, err := startSystemTray(trayOptions{
			Version:    AppVersion,
			WebPort:    activeWebPort,
			ConsoleURL: consoleURL,
			LogPath:    *logFile,
			DataDir:    dataDir,
			IconICO:    web.ClientFaviconICO,
			OnQuit:     requestStop,
		})
		if err != nil {
			logger.Warn("tray", "系统托盘初始化失败，继续后台运行: %v", err)
		} else {
			defer trayCtrl.Close()
		}
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sigCh:
	case <-stopCh:
	}

	logger.Info("main", "收到退出信号，正在优雅关闭...")
	requestStop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(ctx)
	cancel()
	gpuNode.Close()
	fleetMgr.Close()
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
