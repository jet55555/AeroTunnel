//go:build !windows

package main

import (
	"io"
	"os"
)

type trayOptions struct {
	Version    string
	WebPort    uint16
	ConsoleURL string
	LogPath    string
	DataDir    string
	IconICO    []byte
	OnQuit     func()
}

type trayController struct{}

func (t *trayController) Close() {}

func attachConsoleForCLI() {}

func resolveDefaultWindowsPaths(cfgPath, logFile string, cfgExplicit, logExplicit bool) (string, string) {
	return cfgPath, logFile
}

func acquireSingleInstance(port uint16, consoleURL string, autoOpen bool) (func(), bool) {
	return func() {}, false
}

func startSystemTray(opts trayOptions) (*trayController, error) {
	return &trayController{}, nil
}

func openInBrowser(url string) {}

func stdoutForLogger() io.Writer {
	return os.Stdout
}
