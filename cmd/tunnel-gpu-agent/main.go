// Command tunnel-gpu-agent is a lightweight standalone agent installed on each
// Windows GPU mining rig. It exposes a LAN-only HMAC-authenticated HTTP API for
// the site AeroTunnel client (GPU gateway) and never talks to the public server
// directly. It manages only explicitly configured miner instances and never
// requires or stores server PSKs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"aerotunnel/internal/gpuagent"
)

var AppVersion = "2.1.11"

func defaultConfigPath() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "gpu-agent.json")
	}
	return "gpu-agent.json"
}

func setupLogging(path string) (*log.Logger, func(), error) {
	if path == "" {
		return log.New(os.Stderr, "", log.LstdFlags), func() {}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return log.New(f, "", log.LstdFlags), func() { _ = f.Close() }, nil
}

func main() {
	configPath := flag.String("config", "", "GPU Agent 配置文件路径（默认 exe 同目录 gpu-agent.json）")
	logFile := flag.String("log-file", "", "日志文件路径（默认配置目录 gpu-agent.log）")
	showVersion := flag.Bool("version", false, "输出版本号后退出")
	flag.Parse()
	if *showVersion {
		fmt.Println("aerotunnel-gpu-agent " + AppVersion)
		return
	}
	cfgPath := *configPath
	if cfgPath == "" {
		cfgPath = defaultConfigPath()
	}
	cfg, err := gpuagent.LoadConfig(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	stateDir := filepath.Dir(cfgPath)
	agent, err := gpuagent.NewAgent(cfg, stateDir, AppVersion, gpuagent.Options{})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	logPath := *logFile
	if logPath == "" {
		logPath = filepath.Join(stateDir, "gpu-agent.log")
	}
	logger, closeLog, err := setupLogging(logPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "初始化日志失败")
		os.Exit(1)
	}
	defer closeLog()

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           agent.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Printf("[gpu-agent] 启动 version=%s host_id=%s listen=%s", AppVersion, agent.HostID(), cfg.Listen)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	stopCh := make(chan os.Signal, 1)
	signal.Notify(stopCh, os.Interrupt, syscall.SIGTERM)
	select {
	case <-stopCh:
		logger.Printf("[gpu-agent] 收到退出信号，正在关闭")
	case err := <-errCh:
		logger.Printf("[gpu-agent] HTTP 服务异常退出: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
