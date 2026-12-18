# Changelog

All notable changes to AeroTunnel are documented here.
The project uses a unified product version for server and client releases.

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
