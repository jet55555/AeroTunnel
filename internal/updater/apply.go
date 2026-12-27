package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	maxAssetBytes = 128 << 20 // 128 MiB safety cap
	downloadTTL   = 5 * time.Minute
)

// Options configures a self-update execution.
type Options struct {
	Role           string
	CurrentVersion string
	ManifestURL    string
	ProxyPrefix    string
	TargetPath     string // Defaults to current executable path
	GOOS           string // Optional override for testing
	GOARCH         string // Optional override for testing
	Force          bool
	NoRestart      bool
	DryRun         bool
	Out            io.Writer
	HTTPClient     *http.Client
}

// RollbackOptions configures restoring the latest backup binary.
type RollbackOptions struct {
	Role       string
	TargetPath string
	NoRestart  bool
	Out        io.Writer
}

// Result summarizes what Run or Rollback performed.
type Result struct {
	Updated        bool
	CurrentVersion string
	TargetVersion  string
	TargetPath     string
	BackupPath     string
	Restarted      bool
	RestartDetail  string
}

// Run checks latest.json, downloads and SHA-256 verifies the matching asset,
// backs up the current binary, atomically replaces it (never touching data/),
// and restarts the managed service unless NoRestart is set.
func Run(ctx context.Context, opts Options) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	if opts.Role != RoleServer && opts.Role != RoleClient {
		return nil, fmt.Errorf("无效的程序角色: %q", opts.Role)
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}

	targetPath, err := resolveTargetPath(opts.TargetPath)
	if err != nil {
		return nil, fmt.Errorf("定位当前程序路径失败: %w", err)
	}

	manifestURL := strings.TrimSpace(opts.ManifestURL)
	if manifestURL == "" {
		manifestURL = strings.TrimSpace(DefaultManifestURL)
	}
	if manifestURL == "" {
		return nil, errors.New("未配置更新清单地址，请使用 -update-url 指定 latest.json 地址")
	}
	sources := UpdateSources(manifestURL, opts.ProxyPrefix)
	if len(sources) == 0 {
		return nil, errors.New("未配置可用的更新源")
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = newDefaultHTTPClient()
	}
	ua := fmt.Sprintf("AeroTunnel-%s/%s (%s/%s)", opts.Role, opts.CurrentVersion, goos, goarch)
	fmt.Fprintf(out, "==> 检查更新: %s\n", manifestURL)
	chk, chosen := FetchManifestFromSources(ctx, hc, sources, opts.CurrentVersion, ua)
	if !chk.OK {
		return nil, fmt.Errorf("检查更新失败: %s", chk.Error)
	}
	fmt.Fprintf(out, "[OK] 更新源: %s\n", chosen.Name)

	res := &Result{
		CurrentVersion: NormalizeVersion(opts.CurrentVersion),
		TargetVersion:  chk.LatestVersion,
		TargetPath:     targetPath,
	}
	if !chk.UpdateAvailable && !opts.Force {
		fmt.Fprintf(out, "[OK] 当前已是最新版本 v%s（远程 v%s），无需更新。如需强制重装请加 -update-force。\n", res.CurrentVersion, chk.LatestVersion)
		return res, nil
	}
	if len(chk.Highlights) > 0 {
		fmt.Fprintln(out, "==> 本次更新:")
		for _, item := range chk.Highlights {
			fmt.Fprintf(out, "    - %s\n", item)
		}
	}

	// Put the source that answered the manifest first, then try the remaining
	// sources if the asset download or SHA-256 verification fails.
	ordered := make([]Source, 0, len(sources))
	ordered = append(ordered, chosen)
	for _, src := range sources {
		if src.ManifestURL != chosen.ManifestURL {
			ordered = append(ordered, src)
		}
	}

	tmpDir, err := os.MkdirTemp("", "aerotunnel-update-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	dlPath := filepath.Join(tmpDir, "package.bin")

	var pickedVersion string
	var pickedKey string
	var lastErr error
	picked := false
	for _, src := range ordered {
		srcChk := chk
		if src.ManifestURL != chosen.ManifestURL {
			srcChk = fetchSourceManifest(ctx, hc, src, opts.CurrentVersion, ua)
			if !srcChk.OK {
				lastErr = fmt.Errorf("更新源 %s 不可用: %s", src.Name, srcChk.Error)
				continue
			}
			if !srcChk.UpdateAvailable && !opts.Force {
				lastErr = fmt.Errorf("更新源 %s 未提供新版本", src.Name)
				continue
			}
		}
		assetKey, asset, ok := selectAsset(srcChk.Assets, opts.Role, goos, goarch)
		if !ok {
			lastErr = fmt.Errorf("更新清单中未找到适用于 %s/%s (%s) 的发布包", goos, goarch, opts.Role)
			continue
		}
		if !isValidSHA256(asset.SHA256) {
			lastErr = fmt.Errorf("发布包 %s 缺少有效的 SHA-256 校验值，出于安全原因拒绝更新", assetKey)
			continue
		}
		downloadURL := asset.URL
		if src.ProxyPrefix != "" && (strings.HasPrefix(src.Name, "proxy:") || shouldProxyAssetURL(asset.URL)) {
			proxied, proxyErr := ApplyProxy(asset.URL, src.ProxyPrefix)
			if proxyErr != nil {
				lastErr = proxyErr
				continue
			}
			downloadURL = proxied
		}
		fmt.Fprintf(out, "==> 发现版本 v%s（当前 v%s），正在通过 %s 下载 %s ...\n", srcChk.LatestVersion, res.CurrentVersion, src.Name, downloadURL)
		_ = os.Remove(dlPath)
		actualHash, dlErr := downloadAndHash(ctx, hc, downloadURL, ua, dlPath)
		if dlErr != nil {
			lastErr = dlErr
			fmt.Fprintf(out, "[WARN] 更新源 %s 下载失败: %v\n", src.Name, dlErr)
			continue
		}
		if !strings.EqualFold(actualHash, asset.SHA256) {
			lastErr = fmt.Errorf("SHA-256 校验失败: 期望 %s，实际 %s（已中止更新）", asset.SHA256, actualHash)
			fmt.Fprintf(out, "[WARN] 更新源 %s SHA-256 不匹配，已拒绝该包\n", src.Name)
			continue
		}
		fmt.Fprintf(out, "[OK] SHA-256 校验通过: %s\n", actualHash)
		pickedVersion = srcChk.LatestVersion
		pickedKey = assetKey
		picked = true
		lastErr = nil
		break
	}
	if !picked {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("更新清单中未找到适用于 %s/%s (%s) 的发布包", goos, goarch, opts.Role)
	}
	_ = pickedKey
	res.TargetVersion = pickedVersion

	extractedPath := filepath.Join(tmpDir, "extracted.bin")
	if err := extractBinary(dlPath, extractedPath, opts.Role, goos, goarch); err != nil {
		return nil, err
	}
	if err := verifyBinaryHeader(extractedPath, goos); err != nil {
		return nil, err
	}

	if opts.DryRun {
		fmt.Fprintf(out, "[OK] 预检完成（DryRun）：可将 %s 更新至 v%s\n", targetPath, res.TargetVersion)
		res.Updated = true
		return res, nil
	}

	backupPath, err := replaceBinary(targetPath, extractedPath, goos)
	if err != nil {
		return nil, err
	}
	res.Updated = true
	res.BackupPath = backupPath
	fmt.Fprintf(out, "[OK] 程序已替换至 v%s（data 目录未改动）\n", res.TargetVersion)
	if backupPath != "" {
		fmt.Fprintf(out, "[OK] 旧版本已备份: %s\n", backupPath)
	}

	if !opts.NoRestart {
		restarted, detail := restartManagedService(opts.Role, targetPath)
		res.Restarted = restarted
		res.RestartDetail = detail
		if restarted {
			fmt.Fprintf(out, "[OK] %s\n", detail)
		} else if detail != "" {
			fmt.Fprintf(out, "[提示] %s\n", detail)
		}
	}
	return res, nil
}

// Rollback restores the newest <target>.bak-* binary and optionally restarts the service.
func Rollback(opts RollbackOptions) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	targetPath, err := resolveTargetPath(opts.TargetPath)
	if err != nil {
		return nil, fmt.Errorf("定位当前程序路径失败: %w", err)
	}
	backupPath, err := findLatestBackup(targetPath)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(out, "==> 正在从备份回滚: %s\n", backupPath)

	stamp := time.Now().Format("20060102-150405")
	beforePath := fmt.Sprintf("%s.before-rollback-%s", targetPath, stamp)
	if err := swapWithBackup(targetPath, backupPath, beforePath, runtime.GOOS); err != nil {
		return nil, fmt.Errorf("回滚替换失败: %w", err)
	}

	res := &Result{
		Updated:    true,
		TargetPath: targetPath,
		BackupPath: beforePath,
	}
	fmt.Fprintf(out, "[OK] 已回滚至 %s（data 目录未改动，原文件另存为 %s）\n", filepath.Base(backupPath), filepath.Base(beforePath))

	if !opts.NoRestart {
		restarted, detail := restartManagedService(opts.Role, targetPath)
		res.Restarted = restarted
		res.RestartDetail = detail
		if restarted {
			fmt.Fprintf(out, "[OK] %s\n", detail)
		} else if detail != "" {
			fmt.Fprintf(out, "[提示] %s\n", detail)
		}
	}
	return res, nil
}

func resolveTargetPath(override string) (string, error) {
	p := strings.TrimSpace(override)
	if p == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		p = exe
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	return abs, nil
}

func selectAsset(assets map[string]Asset, role, goos, goarch string) (string, Asset, bool) {
	for _, key := range AssetKeysFor(role, goos, goarch) {
		if a, ok := assets[key]; ok && strings.TrimSpace(a.URL) != "" {
			return key, a, true
		}
	}
	return "", Asset{}, false
}

func isValidSHA256(h string) bool {
	if len(h) != 64 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil
}

func downloadAndHash(ctx context.Context, hc *http.Client, downloadURL, userAgent, destPath string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, downloadTTL)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("创建下载请求失败: %w", err)
	}
	if strings.TrimSpace(userAgent) != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	if hc == nil {
		hc = newDefaultHTTPClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载更新包失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载更新包失败: HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("创建临时文件失败: %w", err)
	}
	defer f.Close()

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, maxAssetBytes+1))
	if err != nil {
		return "", fmt.Errorf("写入更新包失败: %w", err)
	}
	if n == 0 {
		return "", errors.New("下载的更新包为空")
	}
	if n > maxAssetBytes {
		return "", fmt.Errorf("更新包大小超过限制 (%d MB)", maxAssetBytes>>20)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("关闭临时文件失败: %w", err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractBinary(pkgPath, outPath, role, goos, goarch string) error {
	f, err := os.Open(pkgPath)
	if err != nil {
		return fmt.Errorf("读取更新包失败: %w", err)
	}
	var magic [4]byte
	n, _ := io.ReadFull(f, magic[:])
	_ = f.Close()

	// Not a zip file -> treat as raw executable binary directly.
	if n < 4 || !bytes.Equal(magic[:], []byte{'P', 'K', 0x03, 0x04}) {
		return copyFile(pkgPath, outPath, 0o755)
	}

	zr, err := zip.OpenReader(pkgPath)
	if err != nil {
		return fmt.Errorf("解压更新包失败: %w", err)
	}
	defer zr.Close()

	candidates := ZipBinaryCandidates(role, goos, goarch)
	for _, want := range candidates {
		for _, entry := range zr.File {
			if entry.FileInfo().IsDir() {
				continue
			}
			base := filepath.Base(strings.ReplaceAll(entry.Name, "\\", "/"))
			if strings.EqualFold(base, want) {
				rc, err := entry.Open()
				if err != nil {
					return fmt.Errorf("打开压缩包内文件 %s 失败: %w", entry.Name, err)
				}
				err = writeStream(outPath, rc, 0o755, maxAssetBytes)
				_ = rc.Close()
				if err != nil {
					return fmt.Errorf("提取程序文件 %s 失败: %w", entry.Name, err)
				}
				return nil
			}
		}
	}
	return fmt.Errorf("更新包内未找到适用于 %s/%s 的可执行文件（期望 %s）", goos, goarch, strings.Join(candidates, " 或 "))
}

func verifyBinaryHeader(path, goos string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("校验新程序失败: %w", err)
	}
	defer f.Close()
	var hdr [4]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil || n < 2 {
		return errors.New("提取的新程序文件过小或已损坏")
	}
	switch goos {
	case "linux":
		if !bytes.Equal(hdr[:4], []byte{0x7f, 'E', 'L', 'F'}) {
			return errors.New("新程序不是有效的 Linux ELF 可执行文件")
		}
	case "windows":
		if hdr[0] != 'M' || hdr[1] != 'Z' {
			return errors.New("新程序不是有效的 Windows PE (.exe) 可执行文件")
		}
	}
	return nil
}

func replaceBinary(targetPath, newBinaryPath, goos string) (string, error) {
	stamp := time.Now().Format("20060102-150405")
	backupPath := fmt.Sprintf("%s.bak-%s", targetPath, stamp)
	if err := swapWithBackup(targetPath, newBinaryPath, backupPath, goos); err != nil {
		return "", err
	}
	return backupPath, nil
}

// swapWithBackup places srcBinary at targetPath while saving the old targetPath to backupPath.
// On Unix, it copies targetPath -> backupPath then atomically renames a same-dir staged file over targetPath.
// On Windows, running executables cannot be overwritten directly, so it renames targetPath -> backupPath
// first (permitted by NTFS for running images) and renames the staged file into targetPath, rolling back on error.
func swapWithBackup(targetPath, srcBinary, backupPath, goos string) error {
	dir := filepath.Dir(targetPath)
	stagePath := filepath.Join(dir, fmt.Sprintf(".%s.new-%d", filepath.Base(targetPath), os.Getpid()))
	if err := copyFile(srcBinary, stagePath, 0o755); err != nil {
		return fmt.Errorf("写入待替换文件失败: %w", err)
	}
	defer os.Remove(stagePath)

	_, statErr := os.Stat(targetPath)
	targetExists := statErr == nil

	if goos == "windows" {
		if targetExists {
			if err := os.Rename(targetPath, backupPath); err != nil {
				return fmt.Errorf("重命名旧程序失败（如被杀毒软件或进程锁定请先停止客户端）: %w", err)
			}
		}
		if err := os.Rename(stagePath, targetPath); err != nil {
			if targetExists {
				_ = os.Rename(backupPath, targetPath)
			}
			return fmt.Errorf("替换新程序失败（已自动恢复旧版本）: %w", err)
		}
		return nil
	}

	if targetExists {
		if err := copyFile(targetPath, backupPath, 0o755); err != nil {
			return fmt.Errorf("备份旧程序失败: %w", err)
		}
	}
	if err := os.Rename(stagePath, targetPath); err != nil {
		return fmt.Errorf("原子替换程序失败: %w", err)
	}
	return nil
}

func findLatestBackup(targetPath string) (string, error) {
	dir := filepath.Dir(targetPath)
	prefix := filepath.Base(targetPath) + ".bak-"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("读取目录 %s 失败: %w", dir, err)
	}
	type cand struct {
		path    string
		modTime time.Time
		name    string
	}
	var list []cand
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, cand{
			path:    filepath.Join(dir, e.Name()),
			modTime: info.ModTime(),
			name:    e.Name(),
		})
	}
	if len(list) == 0 {
		return "", fmt.Errorf("未在 %s 中找到可回滚的备份文件 (%s*)", dir, prefix)
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].modTime.Equal(list[j].modTime) {
			return list[i].modTime.After(list[j].modTime)
		}
		return list[i].name > list[j].name
	})
	return list[0].path, nil
}

func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeStream(dst, in, perm, maxAssetBytes)
}

func writeStream(dst string, r io.Reader, perm os.FileMode, limit int64) error {
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(r, limit+1))
	closeErr := out.Close()
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return closeErr
	}
	if n > limit {
		_ = os.Remove(dst)
		return fmt.Errorf("文件大小超出限制 (%d MB)", limit>>20)
	}
	return os.Chmod(dst, perm)
}
