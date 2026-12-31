package web

import (
	"strings"
	"testing"
)

func TestV212UnifiedGatewayHeaderAndGroupingContract(t *testing.T) {
	clientJS := string(ClientGPUGatewayJS)
	for _, want := range []string{
		"isPureGatewayHost", "gatewayIdentity", "gpu-gw-head", "gpu-gw-dot",
		"当前网关：", "纯网关 · 无独立 GPU", "网关兼矿机", "网关兼矿工",
		"gpuGatewayName", "clientStatus", "/api/status",
	} {
		if !strings.Contains(clientJS, want) {
			t.Errorf("client_gpu_gateway.js missing unified gateway header contract %q", want)
		}
	}
	clientHTML := string(ClientHTML)
	for _, want := range []string{`id="gpuGatewayName"`, `id="gpuGatewayNameSep"`, `.gpu-gw-head{`, `.gpu-gw-role{`} {
		if !strings.Contains(clientHTML, want) {
			t.Errorf("client.html missing unified gateway header contract %q", want)
		}
	}
	serverJS := string(ServerGPUControlJS)
	for _, want := range []string{
		"isPureGatewayHost", "gatewayGroups", "gatewayGroupStats", "gatewayGroupHeadInner",
		"gpu-gw-group-row", "gpu-gw-group-card", "纯网关 · 无独立 GPU", "网关本机",
	} {
		if !strings.Contains(serverJS, want) {
			t.Errorf("server_gpu_control.js missing gateway grouping contract %q", want)
		}
	}
	serverHTML := string(ServerHTML)
	for _, want := range []string{".gpu-gw-group-row td{", ".gpu-gw-group-card{"} {
		if !strings.Contains(serverHTML, want) {
			t.Errorf("server.html missing gateway grouping style %q", want)
		}
	}
}
