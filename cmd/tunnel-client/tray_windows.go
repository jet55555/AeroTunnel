//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	wmApp           = 0x8000
	wmTrayIcon      = wmApp + 1
	wmTrayQuit      = wmApp + 2
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmEndSession    = 0x0016
	wmContextMenu   = 0x007B
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmLeftAlign   = 0x0000
	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	smCxSmIcon = 49
	smCySmIcon = 50

	idiApplication = 32512
	lrDefaultColor = 0x0000

	swShowNormal = 1

	attachParentProcess = ^uintptr(0) // (DWORD)-1
	stdOutputHandle     = ^uintptr(0) - 10
	errorAlreadyExists  = syscall.Errno(183)

	menuCmdOpenConsole = 1001
	menuCmdOpenLog     = 1002
	menuCmdOpenDataDir = 1003
	menuCmdQuit        = 1009
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")

	procGetModuleHandleW    = modKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW        = modKernel32.NewProc("CreateMutexW")
	procCloseHandle         = modKernel32.NewProc("CloseHandle")
	procAttachConsole       = modKernel32.NewProc("AttachConsole")
	procGetStdHandle        = modKernel32.NewProc("GetStdHandle")
	procGetFileType         = modKernel32.NewProc("GetFileType")
	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procGetMessageW         = modUser32.NewProc("GetMessageW")
	procTranslateMessage    = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage     = modUser32.NewProc("PostQuitMessage")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procAppendMenuW         = modUser32.NewProc("AppendMenuW")
	procSetMenuDefaultItem  = modUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu      = modUser32.NewProc("TrackPopupMenu")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procGetSystemMetrics    = modUser32.NewProc("GetSystemMetrics")
	procLoadIconW           = modUser32.NewProc("LoadIconW")
	procDestroyIcon         = modUser32.NewProc("DestroyIcon")
	procCreateIconFromResEx = modUser32.NewProc("CreateIconFromResourceEx")
	procRegisterWindowMsgW  = modUser32.NewProc("RegisterWindowMessageW")
	procShellNotifyIconW    = modShell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW       = modShell32.NewProc("ShellExecuteW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winPoint struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type winGUID struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         winGUID
	hBalloonIcon     uintptr
}

type trayOptions struct {
	Version    string
	WebPort    uint16
	ConsoleURL string
	LogPath    string
	DataDir    string
	IconICO    []byte
	OnQuit     func()
}

type trayController struct {
	mu               sync.Mutex
	hwnd             uintptr
	hIcon            uintptr
	ownIcon          bool
	taskbarCreatedID uint32
	nid              notifyIconDataW
	opts             trayOptions
	lastOpen         time.Time
	closed           bool
	done             chan struct{}
}

var (
	activeTrayMu sync.RWMutex
	activeTray   *trayController
	wndProcOnce  sync.Once
	wndProcCB    uintptr
)

func hasValidStdout() bool {
	h, _, _ := procGetStdHandle.Call(stdOutputHandle)
	if h == 0 || h == ^uintptr(0) {
		return false
	}
	ft, _, _ := procGetFileType.Call(h)
	return ft != 0
}

func stdoutForLogger() io.Writer {
	if hasValidStdout() {
		return os.Stdout
	}
	return nil
}

// attachConsoleForCLI attaches to the parent console when running a windowsgui
// binary interactively with CLI flags (-version / -update / -rollback / -h).
// When stdout is already redirected (e.g. PowerShell $(& exe -version)), leave it untouched.
func attachConsoleForCLI() {
	if hasValidStdout() {
		return
	}
	ok, _, _ := procAttachConsole.Call(attachParentProcess)
	if ok == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
	}
}

// resolveDefaultWindowsPaths anchors default relative paths to the executable
// directory on Windows so double-clicking aerotunnel-client.exe or a desktop
// shortcut always reads/writes data\ beside the binary and logs to data\client.log.
func resolveDefaultWindowsPaths(cfgPath, logFile string, cfgExplicit, logExplicit bool) (string, string) {
	exe, err := os.Executable()
	if err != nil {
		return cfgPath, logFile
	}
	exeDir := filepath.Dir(exe)
	if !cfgExplicit && !filepath.IsAbs(cfgPath) {
		cfgPath = filepath.Join(exeDir, cfgPath)
	}
	if !logExplicit && logFile == "" && !hasValidStdout() {
		logFile = filepath.Join(filepath.Dir(cfgPath), "client.log")
	}
	return cfgPath, logFile
}

// acquireSingleInstance creates a per-port named mutex. If another AeroTunnel
// client is already running on the same WebPort, it opens the browser console
// (when autoOpen is true) and reports alreadyRunning=true.
func acquireSingleInstance(port uint16, consoleURL string, autoOpen bool) (func(), bool) {
	name, err := syscall.UTF16PtrFromString(fmt.Sprintf("Local\\AeroTunnelClient_Port_%d", port))
	if err != nil {
		return func() {}, false
	}
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return func() {}, false
	}
	if errors.Is(callErr, errorAlreadyExists) {
		_, _, _ = procCloseHandle.Call(h)
		if autoOpen && consoleURL != "" {
			openInBrowser(consoleURL)
		}
		return func() {}, true
	}
	return func() {
		_, _, _ = procCloseHandle.Call(h)
	}, false
}

func openInBrowser(target string) {
	if target == "" {
		return
	}
	shellOpen(target)
}

func shellOpen(target string) {
	verb, err1 := syscall.UTF16PtrFromString("open")
	file, err2 := syscall.UTF16PtrFromString(target)
	if err1 != nil || err2 != nil {
		return
	}
	_, _, _ = procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		swShowNormal,
	)
}

func loadTrayIcon(ico []byte) (uintptr, bool) {
	cx, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cy, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if cx == 0 {
		cx = 16
	}
	if cy == 0 {
		cy = 16
	}
	if len(ico) > 0 {
		if frame, err := selectBestICOFrame(ico, int(cx)); err == nil && len(frame) > 0 {
			h, _, _ := procCreateIconFromResEx.Call(
				uintptr(unsafe.Pointer(&frame[0])),
				uintptr(len(frame)),
				1,          // fIcon = TRUE
				0x00030000, // dwVer
				cx,
				cy,
				lrDefaultColor,
			)
			if h != 0 {
				return h, true
			}
		}
	}
	h, _, _ := procLoadIconW.Call(0, idiApplication)
	return h, false
}

func startSystemTray(opts trayOptions) (*trayController, error) {
	tc := &trayController{
		opts: opts,
		done: make(chan struct{}),
	}
	ready := make(chan error, 1)

	go tc.runLoop(ready)

	if err := <-ready; err != nil {
		return nil, err
	}
	return tc, nil
}

func (tc *trayController) Close() {
	tc.mu.Lock()
	if tc.closed {
		tc.mu.Unlock()
		return
	}
	tc.closed = true
	hwnd := tc.hwnd
	tc.mu.Unlock()

	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmTrayQuit, 0, 0)
	}
	select {
	case <-tc.done:
	case <-time.After(2 * time.Second):
	}
}

func (tc *trayController) runLoop(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(tc.done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, err := syscall.UTF16PtrFromString("AeroTunnelClientTrayWnd")
	if err != nil {
		ready <- err
		return
	}
	title, err := syscall.UTF16PtrFromString("AeroTunnel Client")
	if err != nil {
		ready <- err
		return
	}

	wndProcOnce.Do(func() {
		wndProcCB = syscall.NewCallback(trayWndProc)
	})

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProcCB,
		hInstance:     hInst,
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		ready <- fmt.Errorf("CreateWindowExW failed: %w", createErr)
		return
	}

	if msgName, err := syscall.UTF16PtrFromString("TaskbarCreated"); err == nil {
		id, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(msgName)))
		tc.taskbarCreatedID = uint32(id)
	}

	hIcon, ownIcon := loadTrayIcon(tc.opts.IconICO)

	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayIcon,
		hIcon:            hIcon,
	}
	tipUTF16, _ := syscall.UTF16FromString(formatTrayTooltip(tc.opts.Version, tc.opts.WebPort))
	copy(nid.szTip[:len(nid.szTip)-1], tipUTF16)

	tc.mu.Lock()
	tc.hwnd = hwnd
	tc.hIcon = hIcon
	tc.ownIcon = ownIcon
	tc.nid = nid
	tc.mu.Unlock()

	activeTrayMu.Lock()
	activeTray = tc
	activeTrayMu.Unlock()

	ok, _, notifyErr := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&tc.nid)))
	if ok == 0 {
		tc.cleanupLockedResources()
		_, _, _ = procDestroyWindow.Call(hwnd)
		ready <- fmt.Errorf("Shell_NotifyIconW(NIM_ADD) failed: %w", notifyErr)
		return
	}

	ready <- nil

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	tc.cleanupLockedResources()
}

func (tc *trayController) cleanupLockedResources() {
	activeTrayMu.Lock()
	if activeTray == tc {
		activeTray = nil
	}
	activeTrayMu.Unlock()

	tc.mu.Lock()
	nid := tc.nid
	hIcon := tc.hIcon
	ownIcon := tc.ownIcon
	tc.hIcon = 0
	tc.ownIcon = false
	tc.mu.Unlock()

	if nid.hWnd != 0 {
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	}
	if ownIcon && hIcon != 0 {
		_, _, _ = procDestroyIcon.Call(hIcon)
	}
}

func (tc *trayController) openConsoleDebounced() {
	tc.mu.Lock()
	if time.Since(tc.lastOpen) < 1500*time.Millisecond {
		tc.mu.Unlock()
		return
	}
	tc.lastOpen = time.Now()
	url := tc.opts.ConsoleURL
	tc.mu.Unlock()
	openInBrowser(url)
}

func (tc *trayController) showContextMenu(hwnd uintptr) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	appendMenuItem(hMenu, mfString, menuCmdOpenConsole, fmt.Sprintf("打开控制台 (127.0.0.1:%d)", tc.opts.WebPort))
	appendMenuItem(hMenu, mfString, menuCmdOpenLog, "查看运行日志")
	appendMenuItem(hMenu, mfString, menuCmdOpenDataDir, "打开数据目录")
	appendMenuItem(hMenu, mfSeparator, 0, "")
	appendMenuItem(hMenu, mfString, menuCmdQuit, "退出 AeroTunnel 客户端")
	_, _, _ = procSetMenuDefaultItem.Call(hMenu, menuCmdOpenConsole, 0)

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(hwnd)

	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmLeftAlign|tpmBottomAlign|tpmRightButton|tpmReturnCmd,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(hwnd, wmNull, 0, 0)

	switch cmd {
	case menuCmdOpenConsole:
		openInBrowser(tc.opts.ConsoleURL)
	case menuCmdOpenLog:
		target := tc.opts.LogPath
		if target == "" {
			target = tc.opts.DataDir
		} else if _, err := os.Stat(target); err != nil {
			target = tc.opts.DataDir
		}
		if target != "" {
			shellOpen(target)
		}
	case menuCmdOpenDataDir:
		if tc.opts.DataDir != "" {
			shellOpen(tc.opts.DataDir)
		}
	case menuCmdQuit:
		if tc.opts.OnQuit != nil {
			go tc.opts.OnQuit()
		}
	}
}

func appendMenuItem(hMenu uintptr, flags uintptr, id uintptr, text string) {
	if flags == mfSeparator {
		_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
		return
	}
	ptr, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	_, _, _ = procAppendMenuW.Call(hMenu, flags, id, uintptr(unsafe.Pointer(ptr)))
}

func trayWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	activeTrayMu.RLock()
	tc := activeTray
	activeTrayMu.RUnlock()

	if tc != nil && tc.taskbarCreatedID != 0 && uint32(msg) == tc.taskbarCreatedID {
		tc.mu.Lock()
		nid := tc.nid
		tc.mu.Unlock()
		_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
		return 0
	}

	switch msg {
	case wmTrayIcon:
		if tc == nil {
			return 0
		}
		switch lParam {
		case wmLButtonUp, wmLButtonDblClk:
			tc.openConsoleDebounced()
		case wmRButtonUp, wmContextMenu:
			tc.showContextMenu(hwnd)
		}
		return 0
	case wmTrayQuit, wmClose:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmEndSession:
		if wParam != 0 && tc != nil && tc.opts.OnQuit != nil {
			tc.opts.OnQuit()
		}
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}
