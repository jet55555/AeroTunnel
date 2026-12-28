// Command aerotunnel-license-tool is the vendor-side offline utility for
// issuing and verifying AeroTunnel 2.x feature licenses.
//
// The Ed25519 private key is never embedded in this tool or in the server; keep
// it offline and pass its path with -key when issuing a license.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/license"
)

func usage() {
	fmt.Fprintf(os.Stderr, `AeroTunnel License Tool

Commands:
  keygen -out <private-key-file>
      Generate a new Ed25519 keypair. Prints the public key to embed in the
      server build. Never commit or share the private key file.

  gen -key <private-key-file> -install-id <inst_...> [options]
      Generate an AT2 license code.
      Options:
        -customer <name>         Customer / site name
        -edition <name>          edition field (default "standard")
        -features <list>         comma separated feature flags
                                 (default "fleet_asic"; use "all" for all known)
        -days <n>                validity days from issued time
        -expires <unix|yyyy-mm-dd> explicit expiry time
        -perpetual               perpetual license (no expiry)
        -trial                   mark as trial license
        -managed                 mark as vendor-managed/hosted license
        -license-id <id>         explicit license id (default generated)
        -issued <unix|yyyy-mm-dd> issued time (default now)
        -json                    print claims summary as JSON

  verify -code <AT2...> [-install-id <inst_...>] [-pubkey <base64>]
      Verify a license code with the embedded vendor public key (or -pubkey),
      optionally check installation binding and print its claims/status.

  show-key
      Print the embedded vendor public key.
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = cmdKeygen(os.Args[2:])
	case "gen":
		err = cmdGen(os.Args[2:])
	case "verify":
		err = cmdVerify(os.Args[2:])
	case "show-key":
		fmt.Println(license.EncodePublicKey(license.DefaultPublicKey()))
	case "-h", "--help", "help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func cmdKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := fs.String("out", "", "private key output file (0600)")
	_ = fs.Parse(args)
	if strings.TrimSpace(*out) == "" {
		return fmt.Errorf("必须指定 -out <私钥文件路径>")
	}
	if _, err := os.Stat(*out); err == nil {
		return fmt.Errorf("私钥文件已存在，拒绝覆盖: %s", *out)
	}
	pub, priv, err := license.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(*out, []byte(license.EncodePrivateKey(priv)+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Println("private_key_file:", *out)
	fmt.Println("public_key:", license.EncodePublicKey(pub))
	fmt.Println("已将 private_key 写入上述文件（0600）。请离线妥善备份，切勿提交到代码仓库或发给客户。")
	return nil
}

func parseTimeArg(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return n, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
		return t.Unix(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Unix(), nil
	}
	return 0, fmt.Errorf("无法解析时间 %q（支持 Unix 时间戳、yyyy-mm-dd 或 RFC3339）", raw)
}

func parseFeatures(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []string{license.FeatureFleetASIC}
	}
	if strings.EqualFold(raw, "all") {
		return append([]string(nil), license.AllFeatures...)
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdGen(args []string) error {
	fs := flag.NewFlagSet("gen", flag.ExitOnError)
	keyPath := fs.String("key", "", "Ed25519 private key file")
	installID := fs.String("install-id", "", "server installation ID (inst_...)")
	customer := fs.String("customer", "", "customer / site name")
	edition := fs.String("edition", "standard", "edition label")
	featuresRaw := fs.String("features", license.FeatureFleetASIC, "comma separated features or all")
	days := fs.Int("days", 0, "validity in days (if expires not set; 0 = 365)")
	expiresRaw := fs.String("expires", "", "explicit expiry (unix or yyyy-mm-dd)")
	issuedRaw := fs.String("issued", "", "issued time (unix or yyyy-mm-dd, default now)")
	perpetual := fs.Bool("perpetual", false, "perpetual license")
	trial := fs.Bool("trial", false, "trial license")
	managed := fs.Bool("managed", false, "vendor-managed/hosted license")
	licenseID := fs.String("license-id", "", "explicit license id")
	jsonOut := fs.Bool("json", false, "print claims JSON")
	_ = fs.Parse(args)
	if strings.TrimSpace(*keyPath) == "" {
		return fmt.Errorf("必须指定 -key <私钥文件>")
	}
	if !license.ValidInstallID(strings.TrimSpace(*installID)) {
		return fmt.Errorf("-install-id 格式无效（应为 inst_ 加十六进制字符串）")
	}
	keyRaw, err := os.ReadFile(*keyPath)
	if err != nil {
		return fmt.Errorf("读取私钥失败: %w", err)
	}
	priv, err := license.DecodePrivateKey(string(keyRaw))
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	issuedAt := now
	if strings.TrimSpace(*issuedRaw) != "" {
		issuedAt, err = parseTimeArg(*issuedRaw)
		if err != nil {
			return err
		}
	}
	var expiresAt int64
	if *perpetual {
		if strings.TrimSpace(*expiresRaw) != "" || *days > 0 {
			return fmt.Errorf("-perpetual 不能同时指定 -expires 或 -days")
		}
	} else if strings.TrimSpace(*expiresRaw) != "" {
		expiresAt, err = parseTimeArg(*expiresRaw)
		if err != nil {
			return err
		}
	} else {
		d := *days
		if d <= 0 {
			d = 365
		}
		expiresAt = time.Unix(issuedAt, 0).AddDate(0, 0, d).Unix()
	}
	licID := strings.TrimSpace(*licenseID)
	if licID == "" {
		licID = "lic_" + time.Unix(now, 0).UTC().Format("20060102-150405")
	}
	claims := license.Claims{
		V: 2, LicenseID: licID, Customer: strings.TrimSpace(*customer),
		InstallID: strings.TrimSpace(*installID), Edition: strings.TrimSpace(*edition),
		Features: parseFeatures(*featuresRaw), IssuedAt: issuedAt, ExpiresAt: expiresAt,
		Perpetual: *perpetual, Trial: *trial, Managed: *managed,
	}
	code, err := license.Sign(claims, priv)
	if err != nil {
		return err
	}
	if *jsonOut {
		raw, _ := json.MarshalIndent(claims, "", "  ")
		fmt.Println(string(raw))
	} else {
		fmt.Println(code)
	}
	return nil
}

func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	code := fs.String("code", "", "AT2 license code")
	installID := fs.String("install-id", "", "optional installation ID to check")
	pubText := fs.String("pubkey", "", "optional public key override (base64)")
	_ = fs.Parse(args)
	if strings.TrimSpace(*code) == "" {
		return fmt.Errorf("必须指定 -code <授权码>")
	}
	pub := license.DefaultPublicKey()
	if strings.TrimSpace(*pubText) != "" {
		var err error
		pub, err = license.DecodePublicKey(*pubText)
		if err != nil {
			return err
		}
	}
	claims, err := license.VerifyCode(*code, pub)
	if err != nil {
		return err
	}
	fmt.Printf("license_id=%s customer=%s edition=%s install_id=%s trial=%v managed=%v perpetual=%v\n",
		claims.LicenseID, claims.Customer, claims.Edition, claims.InstallID, claims.Trial, claims.Managed, claims.Perpetual)
	fmt.Printf("features=%s issued_at=%d expires_at=%d\n", strings.Join(claims.Features, ","), claims.IssuedAt, claims.ExpiresAt)
	if strings.TrimSpace(*installID) != "" {
		st := license.Evaluate(claims, strings.TrimSpace(*installID), time.Now(), license.DefaultGraceDays)
		fmt.Printf("status=%s active=%v message=%s\n", st.State, st.Active, st.Message)
	}
	return nil
}
