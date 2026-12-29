package web

import (
	"strings"
	"testing"
)

func TestAgentShortNameDisplayStaticContract(t *testing.T) {
	fleet := string(ServerFleetControlJS)
	for _, want := range []string{
		`const shortAgentLabel = (name) => {`,
		`if (compact === "aerotunnel加密隧道节点" || compact === "加密隧道节点") return "隧道节点";`,
		`const agentFull = m.agent_name || m.agent_id || "—";`,
		`const agentName = shortAgentLabel(agentFull) || agentFull;`,
		`title="${esc(siteName + " · " + agentFull)}">${esc(siteName)} · ${esc(agentName)}</span>`,
	} {
		if !strings.Contains(fleet, want) {
			t.Fatalf("server_fleet_control.js missing short agent display contract %q", want)
		}
	}
	gpu := string(ServerGPUControlJS)
	for _, want := range []string{
		`function shortAgentLabel(name) {`,
		`if (compact === 'aerotunnel加密隧道节点' || compact === '加密隧道节点') return '隧道节点';`,
		`shortAgentLabel(h.agent_name)`,
		`shortAgentLabel(ag.name)`,
		`shortAgentLabel(g.name)`,
	} {
		if !strings.Contains(gpu, want) {
			t.Fatalf("server_gpu_control.js missing short agent display contract %q", want)
		}
	}
}
