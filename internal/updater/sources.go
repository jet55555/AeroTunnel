package updater

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultMirrorPrefixes lists public GitHub download proxy prefixes tried in
// parallel with direct GitHub. They can be overridden with AEROTUNNEL_MIRRORS
// (comma-separated prefixes, or "off" to disable public mirrors).
var DefaultMirrorPrefixes = []string{
	"https://gh-proxy.com/",
	"https://gh-proxy.org/",
	"https://ghproxy.net/",
	"https://ghfast.top/",
}

// DefaultFallbackManifestURLs are the operator-owned mirror endpoints used as
// the last resort (tried in order only after GitHub + public mirrors fail).
// They can be overridden with AEROTUNNEL_VPS_MANIFEST (comma-separated URLs, or
// "off" to disable the self-hosted fallback).
var DefaultFallbackManifestURLs = []string{
	"https://45.197.150.11/aerotunnel/latest.json",
	"http://45.197.150.11/aerotunnel/latest-http.json",
}

// DefaultPublicMirrors is an optional build-time override for the public
// GitHub mirror prefixes. Empty keeps the production DefaultMirrorPrefixes;
// "off"/"none" disables public mirrors (used by isolated test channels);
// otherwise it accepts comma-separated prefixes.
//
// It can be injected with:
//
//	-ldflags "-X aerotunnel/internal/updater.DefaultPublicMirrors=off"
var DefaultPublicMirrors = ""

// DefaultFallbackManifestURL is an optional build-time override for the
// self-hosted fallback manifest chain (comma-separated URLs). Empty keeps the
// production DefaultFallbackManifestURLs; "off"/"none" disables fallback.
//
// It can be injected with:
//
//	-ldflags "-X aerotunnel/internal/updater.DefaultFallbackManifestURL=https://..."
var DefaultFallbackManifestURL = ""

// Source describes one way to resolve latest.json (and optionally rewrite its
// GitHub asset URLs through a mirror prefix).
type Source struct {
	Name        string
	ManifestURL string
	ProxyPrefix string
	Fallback    bool
}

// sourceAttemptTimeout is the per-source timeout while racing manifest
// downloads. It is a variable so tests can shorten it when needed.
var sourceAttemptTimeout = 4 * time.Second

func splitSourceList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func mirrorPrefixes() []string {
	raw := strings.TrimSpace(os.Getenv("AEROTUNNEL_MIRRORS"))
	fromBuild := false
	if raw == "" {
		raw = strings.TrimSpace(DefaultPublicMirrors)
		fromBuild = raw != ""
	}
	if raw == "" {
		return append([]string(nil), DefaultMirrorPrefixes...)
	}
	if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
		return nil
	}
	out := splitSourceList(raw)
	if len(out) == 0 {
		if fromBuild {
			return nil
		}
		return append([]string(nil), DefaultMirrorPrefixes...)
	}
	return out
}

func fallbackManifestURLs() []string {
	raw := strings.TrimSpace(os.Getenv("AEROTUNNEL_VPS_MANIFEST"))
	if raw == "" {
		raw = strings.TrimSpace(DefaultFallbackManifestURL)
	}
	if raw == "" {
		return append([]string(nil), DefaultFallbackManifestURLs...)
	}
	if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
		return nil
	}
	return splitSourceList(raw)
}

func mirrorHost(prefix string) string {
	if u, err := url.Parse(strings.TrimSpace(prefix)); err == nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimSpace(prefix)
}

func shouldProxyAssetURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" || host == "codeload.github.com" ||
		strings.HasSuffix(host, ".github.com") || strings.HasSuffix(host, ".githubusercontent.com")
}

// UpdateSources returns the ordered update source chain for a primary manifest
// URL and an optional explicit proxy prefix. When the primary URL is the
// built-in GitHub manifest, the default chain is:
//
//	explicit proxy (if any) -> direct GitHub -> public mirrors -> self-hosted VPS fallback
//
// A custom manifest URL (update_manifest_url) is used as configured without
// injecting public mirrors, so self-hosted/gray deployments stay deterministic.
func UpdateSources(primaryManifestURL, explicitProxy string) []Source {
	primary := strings.TrimSpace(primaryManifestURL)
	if primary == "" {
		primary = strings.TrimSpace(DefaultManifestURL)
	}
	if primary == "" {
		return nil
	}
	sources := make([]Source, 0, 8)
	add := func(s Source) {
		if strings.TrimSpace(s.ManifestURL) == "" {
			return
		}
		for _, existing := range sources {
			if existing.ManifestURL == s.ManifestURL {
				return
			}
		}
		sources = append(sources, s)
	}

	proxy := strings.TrimSpace(explicitProxy)
	if proxy != "" {
		if proxied, err := ApplyProxy(primary, proxy); err == nil {
			add(Source{Name: "proxy:" + mirrorHost(proxy), ManifestURL: proxied, ProxyPrefix: proxy})
		}
	}
	isDefault := primary == strings.TrimSpace(DefaultManifestURL)
	add(Source{Name: "direct", ManifestURL: primary})
	if isDefault {
		for _, prefix := range mirrorPrefixes() {
			if proxied, err := ApplyProxy(DefaultManifestURL, prefix); err == nil {
				add(Source{Name: "mirror:" + mirrorHost(prefix), ManifestURL: proxied, ProxyPrefix: prefix})
			}
		}
		for _, fallbackURL := range fallbackManifestURLs() {
			add(Source{Name: "vps-fallback", ManifestURL: fallbackURL, Fallback: true})
		}
	}
	return sources
}

func fetchSourceManifest(ctx context.Context, hc *http.Client, src Source, currentVersion, userAgent string) CheckResult {
	attemptCtx, cancel := context.WithTimeout(ctx, sourceAttemptTimeout)
	defer cancel()
	res := FetchManifestWithClient(attemptCtx, hc, src.ManifestURL, currentVersion, userAgent)
	if res.OK {
		res.Source = src.Name
	}
	return res
}

func raceManifestSources(ctx context.Context, hc *http.Client, sources []Source, currentVersion, userAgent string) (CheckResult, Source, bool) {
	if len(sources) == 1 {
		res := fetchSourceManifest(ctx, hc, sources[0], currentVersion, userAgent)
		if res.OK {
			return res, sources[0], true
		}
		return res, Source{}, false
	}
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		res CheckResult
		src Source
	}
	ch := make(chan outcome, len(sources))
	for _, src := range sources {
		src := src
		go func() {
			ch <- outcome{fetchSourceManifest(raceCtx, hc, src, currentVersion, userAgent), src}
		}()
	}
	var last CheckResult
	for i := 0; i < len(sources); i++ {
		select {
		case out := <-ch:
			if out.res.OK {
				cancel()
				return out.res, out.src, true
			}
			last = out.res
		case <-ctx.Done():
			last = CheckResult{CurrentVersion: currentVersion, Error: "无法连接更新服务器"}
			return last, Source{}, false
		}
	}
	return last, Source{}, false
}

// FetchManifestFromSources races non-fallback sources in parallel and then
// tries self-hosted fallback sources sequentially. It also returns the source
// that produced the valid manifest so callers can reuse its proxy prefix.
func FetchManifestFromSources(ctx context.Context, hc *http.Client, sources []Source, currentVersion, userAgent string) (CheckResult, Source) {
	if len(sources) == 0 {
		return CheckResult{CurrentVersion: currentVersion, Error: "无法连接更新服务器"}, Source{}
	}
	live := make([]Source, 0, len(sources))
	fallback := make([]Source, 0, len(sources))
	for _, src := range sources {
		if src.Fallback {
			fallback = append(fallback, src)
		} else {
			live = append(live, src)
		}
	}
	var last CheckResult
	if len(live) > 0 {
		res, src, ok := raceManifestSources(ctx, hc, live, currentVersion, userAgent)
		if ok {
			return res, src
		}
		last = res
	}
	for _, src := range fallback {
		res := fetchSourceManifest(ctx, hc, src, currentVersion, userAgent)
		if res.OK {
			return res, src
		}
		if res.Error != "" {
			last = res
		}
	}
	if last.Error == "" {
		last = CheckResult{CurrentVersion: currentVersion, Error: "无法连接更新服务器"}
	}
	return last, Source{}
}

// FetchManifestAuto resolves latest.json using the default source chain:
// direct GitHub + public mirrors in parallel, then the self-hosted VPS mirror.
func FetchManifestAuto(ctx context.Context, manifestURL, currentVersion, userAgent string) CheckResult {
	sources := UpdateSources(manifestURL, "")
	res, _ := FetchManifestFromSources(ctx, nil, sources, currentVersion, userAgent)
	return res
}
