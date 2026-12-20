package miner

import (
	"context"
	"fmt"
	"strings"
)

// ExportDiagnosticLogs retrieves the stock Antminer current and historical log
// CGI resources on a best-effort basis. DigestClient caps each response at
// 512 KiB; missing endpoints on older firmware are reported only if both fail.
func (d *AntminerDriver) ExportDiagnosticLogs(ctx context.Context, ip string, creds []Credential) ([]DiagnosticLogBlob, error) {
	specs := []struct {
		name string
		path string
	}{
		{"antminer-current.log", "/cgi-bin/log.cgi"},
		{"antminer-history.log", "/cgi-bin/hlog.cgi"},
	}
	blobs := make([]DiagnosticLogBlob, 0, len(specs))
	var errs []string
	for _, spec := range specs {
		data, _, err := d.getWithCreds(ctx, ip, spec.path, creds)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", spec.path, err))
			continue
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			continue
		}
		blobs = append(blobs, DiagnosticLogBlob{Name: spec.name, Data: data})
	}
	if len(blobs) == 0 {
		if len(errs) == 0 {
			errs = append(errs, "矿机返回了空日志")
		}
		return nil, fmt.Errorf("蚂蚁日志读取失败: %s", strings.Join(errs, "；"))
	}
	return blobs, nil
}
