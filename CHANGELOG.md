# Changelog

All notable changes to AeroTunnel are documented here.
The project uses a unified product version for server and client releases.

## v1.1.2

- Fixed the client's passwordless WhatsMiner Web UI reverse proxy (`internal/client/fleet_webproxy.go`, `internal/client/http_api.go`) returning `{"error":"未知接口","ok":false}`:
  - Rewrote root `<base href="/">` and remaining root-relative attributes so miner LuCI static files, AJAX calls and dynamic navigation stay inside `/api/fleet/webproxy/<ip>/` (including custom console base paths).
  - Propagated same-origin Referer for proxied pages and redirected escaped root-relative requests (including top-level navigation and POSTs) back under the per-miner proxy with HTTP 307 instead of letting them hit the client console API.
  - Namespaced upstream cookies per miner, forced `Path=/; HttpOnly`, and filtered cookies before forwarding so sessions survive escaped-request recovery without leaking the console session or other miners' cookies. Removed restrictive upstream `no-referrer` policies/meta tags for proxied pages.
- Fixed inaccurate WhatsMiner power-mode telemetry while the miner is idle/suspended (`internal/miner/driver_whatsminer.go`):
  - Reads the plaintext `status` command and treats `mineroff`/`btmineroff` or `power_mode` sleep/off as `sleep`, overriding the stale `Power Mode` still reported by `summary`.
  - Supports Msg-wrapped, top-level and legacy SUMMARY status shapes while retaining summary mode as a fallback for older firmware; updated the client fleet UI to show `-` rather than assuming `正常` when a mode is genuinely unknown.
- Added regression coverage for WhatsMiner status shapes, stale summary after power-off, LuCI root-path rewriting, namespaced cookie round-trips, escaped-request 307 recovery and custom console base paths (`internal/miner/miner_test.go`, `internal/client/fleet_webproxy_test.go`).

## v1.1.1

- Highlighted the core 2-in-1 product positioning (**"Encrypted Tunnel + Multi-Brand LAN Miner Fleet in One ~7 MB Zero-Dependency Binary"**) in `README.md`, adding a head-to-head comparison table against fragmented multi-tool setups and a complete Merged Mining (`AuxPoW`) & Dual Mining architecture and configuration guide.
- Expanded built-in F2Pool active PoW mainchain presets from 10 to **17 coins** (`BTC`, `FB`, `BCH`, `LTC`, `CKB`, `ETC`, `ETHW`, `CFX`, `KAS`, `ALPH`, `ALEO`, `ZEC`, `DASH`, `SC`, `QUAI`, `PRL`, `QTC`), excluding delisted F2Pool pools (`RVN`, `HNS`, `IRON`, `ZEN`, `KDA`, `SPACE`, `NEXA`):
  - Added Fractal Bitcoin (`FB`) standalone SHA-256d pool to dynamic `mining.suggest_difficulty` high-difficulty alignment in `internal/proxy/splitter.go` alongside `BTC` and `BCH`.
  - Automatically exempted pure wallet-address mining coin Siacoin (`SC`) from account-based built-in service fee resolution in `internal/config/devfee.go` so `sc.f2pool.com` never receives an F2Pool account username.
  - Updated `server.html` currency selector with merged-mining ecosystem annotations (`LTC + DOGE/BELLS/LKY/PEP/JKC`, `BTC + FB/ELA/NMC`) and F2Pool subaccount bonus-coin payout address reminders.
- Natural local LAN IP integration for client port mappings (`internal/miner/types.go`, `internal/client/http_api.go`, `internal/web/client.html`, `internal/web/client_fleet.js`):
  - Upgraded `DetectLocalLANIP()` / `DetectLocalLANIPs()` to prioritize the kernel's primary outbound private IPv4 route ahead of WSL / Hyper-V / Docker / VMware virtual adapters and exposed them in `/api/status`.
  - Pre-filled the detected local LAN IP automatically when adding a new local port mapping in `client.html` with one-click NIC / `0.0.0.0` selector chips, live `stratum+tcp://<LAN_IP>:<Port>` preview, and direct `<LAN_IP>:<Port>` display + one-click copy in the mappings table.

## v1.1.0

- Added zero-dependency multi-brand LAN miner fleet management (`internal/miner`, integrated into `tunnel-client` and `internal/web/client_fleet.js`):
  - Full drivers for Antminer (including S21e Hyd / S21 Pro / L9 power measurement & model-efficiency power estimation), WhatsMiner (including API v2 / 2.2.3 hydro telemetry), Avalon (including 1566HA / 15xHY hydro average & peak temperature threshold calibration), and generic CGMiner port-4028 fallback.
  - Concurrent subnet discovery, auto-polling, anomaly quick-filters (high-temp, zero-hash, chain fault, offline), batch pool switching with worker template preview, LED blink locator, reboot/power-mode control, rack tags, CSV export, and persistent state migration.
- Added local passwordless miner Web UI reverse proxy (`/api/fleet/webproxy/<ip>/` in `internal/client/fleet_webproxy.go`) with private-LAN anti-SSRF guardrails, seamless Antminer HTTP Digest pass-through, one-shot auto-fill for WhatsMiner/Avalon login forms, and hierarchical "brand default + model/CIDR override" credential management.
- Added native windowless Windows GUI + system tray mode (`-H=windowsgui`, pure Go Win32 API in `cmd/tunnel-client/tray_windows.go`):
  - Crisp DPI-aware tray icon loaded from embedded `client_favicon.ico`, single-instance per-port mutex (re-launching opens the browser cleanly), left-click console open, right-click menu (open console / view log / open data folder / graceful quit), `TaskbarCreated` auto-recovery, and CLI parent-console attachment (`-version`, `-update`, `-rollback`, `-no-tray`, `-no-open`).
  - Added 5-size HD `client_favicon.ico` and Windows EXE icon resource (`cmd/tunnel-client/rsrc_windows_amd64.syso`).
- Upgraded both client and server Web consoles to a unified widescreen layout with a header theme capsule supporting Light/Dark × 3 skins (**Morandi / Frost White / Titanium**).
- Separated server 0.2% built-in software service fee worker naming (`dev_{client_wallet}`) from rule split-fee workers (`{client_wallet}`), extended `resolveWorkerTemplate` in `internal/proxy/splitter.go` to support prefixed/suffixed placeholders with port-level convergence and 32-char safe truncation, and sealed built-in service fee parameters with AES-256-GCM + HMAC-SHA256 startup integrity verification (`internal/config/devfee.go`).

## v1.0.15

- Added zero-dependency two-factor authentication (2FA / RFC 6238 TOTP) for the server
  management panel:
  - Implemented standard RFC 6238 TOTP (`internal/crypto/totp.go`: HMAC-SHA1, 30s period,
    6-digit codes, ±1 time-step tolerance, constant-time comparison, and single-code
    anti-replay via persisted `totp_last_step`), 8 one-time recovery codes stored strictly
    as SHA-256 hashes, and a pure Go offline ISO/IEC 18004 SVG QR code encoder
    (`internal/crypto/qrcode.go`, zero external CDN or third-party dependencies).
  - Added backward-compatible `omitempty` 2FA fields to `WebConfig`, protected setup/enable/
    disable endpoints (`/api/2fa/setup`, `/api/2fa/enable`, `/api/2fa/disable`), and two-step
    2FA/recovery login verification integrated with `LoginLimiter` brute-force lockout.
  - Added 2FA dynamic code input to the server login view and a 2FA management card
    (offline QR binding, one-time recovery code copy/download, and disable flow) to the
    server settings page (`internal/web/server.html`).
  - Added `-reset-2fa` emergency CLI flag to `aerotunnel-server` to disable 2FA locally
    when an authenticator device is lost.
- Upgraded wallet/worker hot-replacement into a multi-rule + legitimate wallet whitelist
  shield (`hot_replace_rules`, `hot_replace_whitelist` with full legacy compatibility) to
  block hidden devfee backdoors in third-party miner firmware: whitelisted wallets pass
  through untouched while recording per-connection and per-miner-IP ownership (with shared
  NAT ambiguity protection), automatically returning intercepted firmware backdoor logins
  directly back to the affected customer's own wallet (or fallback rule when unknown).
- Updated new forwarding rule default protocol in `server.html` to `ATTP-Z` compressed
  encrypted tunnel (`attp_z`), while keeping legacy config compatibility intact.
- Refined product branding and descriptions to **AeroTunnel Mining** across Web consoles,
  default config titles, and `README.md`, highlighting encrypted mining-pool relay,
  miner firmware backdoor shielding, and supported PoW coins (BTC, LTC, DOGE, ETC, KAS,
  BCH, ZEC, DASH, ALPH, PRL, QTC).

## v1.0.14

- High-concurrency memory and CPU optimizations for 5,000+ miner deployments:
  - Reduced initial Stratum scanner buffers in `internal/proxy/splitter.go` from 64 KB to
    4 KB (retaining 512 KB max dynamic growth) and copy buffer pools in `manager.go` /
    `client/engine.go` from 32 KB to 8 KB, cutting live heap footprint by ~58% (~900 MB
    saved at 5,000 concurrent sessions) and reducing P95 share RTT under load.
  - Pooled `MuxStream.Write` frame buffers (`sync.Pool`), switched `TunnelConn.readRawFrame`
    to in-place AEAD decryption with reusable receive scratch buffers, and capped idle
    per-stream read buffers in `internal/crypto/mux.go`.
  - Replaced full-session slice copy + sort in `/api/overview` with zero-sort
    `Manager.OverviewStats()` (2 allocs / ~1.7 ms at 5,000 miners).
  - Added server-side filtering and pagination (`page`, `page_size`, `q`, `rule_id` /
    `mapping_id`) to `/api/sessions` on both server and client, on-demand session loading
    for expanded port rows, and pagination controls in `server.html`.
  - Added reproducible Go concurrency stress benchmark (`scripts/bench/main.go`).

## v1.0.13

- Added zero-dependency one-line self-update and rollback (`-update`, `-rollback`,
  `-update-url`, `-update-proxy`, `-update-force`, `-update-no-restart`) to both
  `aerotunnel-server` and `aerotunnel-client` via shared `internal/updater`: downloads
  the matching release bundle, enforces SHA-256 verification, extracts the matching
  architecture binary, backs up the old binary (`.bak-<timestamp>`), atomically swaps
  without touching `data/`, and auto-restarts systemd / OpenWrt / Windows scheduled task.
- Added `/api/update/check` to server panel and copyable one-line update modals to both
  server and client Web consoles.
- Added remote one-line upgrade scripts `scripts/update.sh` (Linux/OpenWrt) and
  `scripts/update.ps1` (Windows) and bundled them into GitHub Release assets for upgrading
  legacy deployments.

## v1.0.12

- Port-level disconnect fee-credit bank (`feeCreditBank`): unserved fee time from short-lived
  miner connections that disconnect before their scheduled fee window is now preserved at the
  port level and smoothly claimed (up to 1x nominal slice per cycle) by active sessions on the
  same port; zero-work probe connections do not accrue credit.
- Dynamic in-place fee difficulty alignment: persistent BTC/BCH fee sockets now send an updated
  `mining.suggest_difficulty` hint during background upkeep / 3s pre-warm once the primary
  session's VarDiff ramps up, eliminating 8192-diff share floods and `stale-work` burst rejects
  on high-hashrate ASICs without closing the persistent fee socket.

## v1.0.11

- Client console port mapping drill-down: click any local listening mapping row to expand
  live connected miners with their real LAN IP (`miner_ip`), passively extracted Stratum
  worker name, online duration, and traffic; supports sorting by LAN IP (IPv4 numeric order)
  and worker name.
- Server console port forwarding drill-down: added clickable worker-name header sorting
  (ascending / descending / default hashrate order).

## v1.0.10

- Port-level single fee worker ID (`<subaccount>.<client_subaccount>`): all sessions on one
  forwarding port now converge `{client_wallet}` to that port's canonical customer subaccount,
  and `mining.submit` always reuses the exact authorized fee login so stray/rogue miner logins
  or short submit worker names no longer spawn extra workers on F2Pool.
- Server console no longer lists dedicated compatible-mode fee sessions as extra miners and
  removes the `分账中` badge from customer miner rows.

## v1.0.9

- Client package names now include the version, e.g.
  `AeroTunnel-Client-Windows-x64-v1.0.9.zip`.
- Added `升级说明.txt` / `docs/UPGRADE.md` covering safe upgrade, rollback,
  data preservation, and the expected short miner reconnect.
- Windows installer now requests UAC elevation automatically when registering or
  unregistering the logon scheduled task.
- Added versioned release manifest and checksum generation for GitHub Releases.
- Unified server/client display version at 1.0.9.
- Client console now checks the release manifest for a newer version (at most once
  per day, or manually via "检查更新") and shows a link to the release notes. It
  never downloads or replaces binaries automatically.
- Added Linux/OpenWrt client upgrade option (`6. 升级客户端（保留 data）`) with
  automatic binary backup and service restart.
- Added CI (Linux + Windows) and tag-driven GitHub Release workflows.

## v1.0.7

- Server panel port drill-down: expand a forwarding rule to list its online
  miners, hashrate, latency, shares, fee shares, and traffic.
- Frontend refresh preserves expanded rows.

## v1.0.6

- Added embedded favicon under the panel base path; root `/favicon.ico` remains 404.
- Windows client package fixes: UTF-8 without BOM for `.bat` files, version stamp,
  and clearer support instructions.

## v1.0.5

- Read-only integration API with `atk_` bearer keys, optional IP/CIDR allowlist,
  GET/HEAD only, disabled-by-default 404 behavior, and wallet masking.
- Added API key management card to the settings page.

## v1.0.4

- Structured reject-reason buckets, same-second fee-window collision counter,
  and fee hashrate baseline selection.
- Added regression tests for reject classification and fee-window counters.
