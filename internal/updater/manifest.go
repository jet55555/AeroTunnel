package updater

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// DefaultManifestURL points to latest.json on GitHub Releases (or a custom static host).
// It can be overridden at build time with:
//
//	-ldflags "-X aerotunnel/internal/updater.DefaultManifestURL=https://..."
var DefaultManifestURL = "https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json"

const (
	RoleServer = "server"
	RoleClient = "client"

	maxManifestBody = 64 * 1024
)

// Asset describes a single downloadable release bundle or binary.
type Asset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// Manifest is the release metadata schema stored in latest.json.
type Manifest struct {
	Version     string           `json:"version"`
	PublishedAt string           `json:"published_at"`
	NotesURL    string           `json:"notes_url"`
	Highlights  []string         `json:"highlights,omitempty"`
	Assets      map[string]Asset `json:"assets"`
}

// CheckResult is returned by /api/update/check on both server and client.
type CheckResult struct {
	OK              bool             `json:"ok"`
	CurrentVersion  string           `json:"current_version"`
	LatestVersion   string           `json:"latest_version,omitempty"`
	UpdateAvailable bool             `json:"update_available"`
	NotesURL        string           `json:"notes_url,omitempty"`
	PublishedAt     string           `json:"published_at,omitempty"`
	Highlights      []string         `json:"highlights,omitempty"`
	Assets          map[string]Asset `json:"assets,omitempty"`
	UpdateCommand   string           `json:"update_command,omitempty"`
	RemoteCommand   string           `json:"remote_command,omitempty"`
	CheckedAt       int64            `json:"checked_at"`
	Cached          bool             `json:"cached,omitempty"`
	Disabled        bool             `json:"disabled,omitempty"`
	Source          string           `json:"source,omitempty"`
	Error           string           `json:"error,omitempty"`
}

// FetchManifest fetches and parses a release latest.json manifest.
func FetchManifest(ctx context.Context, manifestURL, currentVersion, userAgent string) CheckResult {
	return FetchManifestWithClient(ctx, nil, manifestURL, currentVersion, userAgent)
}

// FetchManifestWithClient fetches and parses latest.json using the provided HTTP client (or default).
func FetchManifestWithClient(ctx context.Context, hc *http.Client, manifestURL, currentVersion, userAgent string) CheckResult {
	res := CheckResult{CurrentVersion: currentVersion}
	u, err := url.Parse(strings.TrimSpace(manifestURL))
	if err != nil || !IsHTTPURL(u) {
		res.Error = "更新地址无效"
		return res
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		res.Error = "更新请求创建失败"
		return res
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache")
	if strings.TrimSpace(userAgent) != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	if hc == nil {
		hc = newDefaultHTTPClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		res.Error = "无法连接更新服务器"
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		res.Error = fmt.Sprintf("更新服务器返回 HTTP %d", resp.StatusCode)
		return res
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBody+1))
	if err != nil {
		res.Error = "读取更新信息失败"
		return res
	}
	if len(body) > maxManifestBody {
		res.Error = "更新信息过大"
		return res
	}

	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		res.Error = "更新信息格式错误"
		return res
	}
	latest := NormalizeVersion(m.Version)
	if latest == "" {
		res.Error = "更新信息缺少版本号"
		return res
	}
	res.OK = true
	res.LatestVersion = latest
	res.PublishedAt = strings.TrimSpace(m.PublishedAt)
	res.UpdateAvailable = CompareVersions(latest, NormalizeVersion(currentVersion)) > 0
	if nu, err := url.Parse(strings.TrimSpace(m.NotesURL)); err == nil && IsHTTPURL(nu) {
		res.NotesURL = nu.String()
	}
	for _, item := range m.Highlights {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		res.Highlights = append(res.Highlights, item)
		if len(res.Highlights) >= 20 {
			break
		}
	}
	if len(m.Assets) > 0 {
		clean := make(map[string]Asset, len(m.Assets))
		for k, a := range m.Assets {
			rawURL := strings.TrimSpace(a.URL)
			if rawURL == "" {
				continue
			}
			au, err := url.Parse(rawURL)
			if err != nil {
				continue
			}
			if !au.IsAbs() {
				au = u.ResolveReference(au)
			}
			if !IsHTTPURL(au) {
				continue
			}
			clean[k] = Asset{
				URL:    au.String(),
				SHA256: strings.ToLower(strings.TrimSpace(a.SHA256)),
			}
		}
		if len(clean) > 0 {
			res.Assets = clean
		}
	}
	return res
}

// IsHTTPURL reports whether u is a valid http or https URL with a non-empty host.
func IsHTTPURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// ApplyProxy prepends an optional HTTP(S) mirror/proxy prefix to rawURL.
func ApplyProxy(rawURL, proxyPrefix string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || !IsHTTPURL(u) {
		return "", fmt.Errorf("无效下载地址: %q", rawURL)
	}
	proxyPrefix = strings.TrimSpace(proxyPrefix)
	if proxyPrefix == "" {
		return u.String(), nil
	}
	pu, err := url.Parse(proxyPrefix)
	if err != nil || !IsHTTPURL(pu) {
		return "", fmt.Errorf("无效镜像代理前缀: %q", proxyPrefix)
	}
	if !strings.HasSuffix(proxyPrefix, "/") {
		proxyPrefix += "/"
	}
	return proxyPrefix + u.String(), nil
}

// DeriveScriptURL replaces the last path segment of manifestURL with scriptName
// (e.g. .../latest.json -> .../update.sh). Returns empty string if manifestURL is invalid.
func DeriveScriptURL(manifestURL, scriptName string) string {
	u, err := url.Parse(strings.TrimSpace(manifestURL))
	if err != nil || !IsHTTPURL(u) {
		return ""
	}
	dir := path.Dir(u.Path)
	if dir == "." || dir == "/" {
		u.Path = "/" + strings.TrimPrefix(scriptName, "/")
	} else {
		u.Path = strings.TrimSuffix(dir, "/") + "/" + strings.TrimPrefix(scriptName, "/")
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// BuildCommands builds user-friendly one-line CLI and remote script update commands.
func BuildCommands(role, manifestURL, goos string) (cliCmd, remoteCmd string) {
	if goos == "" {
		goos = runtime.GOOS
	}
	customFlag := ""
	trimmedManifest := strings.TrimSpace(manifestURL)
	defaultManifest := strings.TrimSpace(DefaultManifestURL)
	if trimmedManifest != "" && trimmedManifest != defaultManifest {
		if goos == "windows" {
			customFlag = fmt.Sprintf(` -update-url "%s"`, trimmedManifest)
		} else {
			customFlag = fmt.Sprintf(` -update-url '%s'`, strings.ReplaceAll(trimmedManifest, "'", `'\''`))
		}
	}

	if role == RoleServer {
		cliCmd = "./aerotunnel-server -update" + customFlag
		if scriptURL := DeriveScriptURL(trimmedManifest, "update.sh"); scriptURL != "" {
			if customFlag != "" {
				remoteCmd = fmt.Sprintf("curl -fsSL '%s' | sudo bash -s -- server --manifest '%s'", scriptURL, trimmedManifest)
			} else {
				remoteCmd = fmt.Sprintf("curl -fsSL '%s' | sudo bash -s -- server", scriptURL)
			}
		}
		return cliCmd, remoteCmd
	}

	if goos == "windows" {
		cliCmd = `.\aerotunnel-client.exe -update` + customFlag
		if scriptURL := DeriveScriptURL(trimmedManifest, "update.ps1"); scriptURL != "" {
			if customFlag != "" {
				remoteCmd = fmt.Sprintf(`$env:AEROTUNNEL_MANIFEST='%s'; irm '%s' | iex`, trimmedManifest, scriptURL)
			} else {
				remoteCmd = fmt.Sprintf(`irm '%s' | iex`, scriptURL)
			}
		}
		return cliCmd, remoteCmd
	}

	cliCmd = "./aerotunnel-client -update" + customFlag
	if scriptURL := DeriveScriptURL(trimmedManifest, "update.sh"); scriptURL != "" {
		if customFlag != "" {
			remoteCmd = fmt.Sprintf("curl -fsSL '%s' | sudo bash -s -- client --manifest '%s'", scriptURL, trimmedManifest)
		} else {
			remoteCmd = fmt.Sprintf("curl -fsSL '%s' | sudo bash -s -- client", scriptURL)
		}
	}
	return cliCmd, remoteCmd
}

// AssetKeysFor returns candidate keys in latest.json assets ordered from most specific to generic.
func AssetKeysFor(role, goos, goarch string) []string {
	archSuffix := goarch
	if goarch == "arm" {
		archSuffix = "armv7"
	}
	if role == RoleServer {
		return []string{
			fmt.Sprintf("server-%s-%s", goos, archSuffix),
			fmt.Sprintf("server-%s", goos),
		}
	}
	if goos == "windows" {
		return []string{
			fmt.Sprintf("windows-client-%s", archSuffix),
			fmt.Sprintf("client-%s-%s", goos, archSuffix),
			"windows-client",
		}
	}
	return []string{
		fmt.Sprintf("%s-client-%s", goos, archSuffix),
		fmt.Sprintf("client-%s-%s", goos, archSuffix),
		fmt.Sprintf("%s-client", goos),
	}
}

// ZipBinaryCandidates returns candidate executable basenames inside a release zip.
func ZipBinaryCandidates(role, goos, goarch string) []string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	prefix := "aerotunnel-client"
	if role == RoleServer {
		prefix = "aerotunnel-server"
	}
	archNames := []string{goarch}
	if goarch == "arm" {
		archNames = []string{"armv7", "arm"}
	}
	var out []string
	for _, a := range archNames {
		out = append(out, fmt.Sprintf("%s-%s-%s%s", prefix, goos, a, ext))
	}
	out = append(out, prefix+ext)
	return out
}

// NormalizeVersion strips leading v/V and whitespace.
func NormalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	return v
}

// CompareVersions compares dotted numeric versions (ignoring pre-release/build suffixes).
// Returns 1 if a>b, -1 if a<b, and 0 if equal.
func CompareVersions(a, b string) int {
	pa, pb := parseVersionParts(a), parseVersionParts(b)
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x > y {
			return 1
		}
		if x < y {
			return -1
		}
	}
	return 0
}

func parseVersionParts(v string) []int {
	v = NormalizeVersion(v)
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}
