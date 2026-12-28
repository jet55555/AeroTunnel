package server

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/fault"
	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/proxy"
)

func TestControlStreamRouterKeepsLegacyFaultSnapshotsAndFleetEnvelopesSeparate(t *testing.T) {
	faultHub := NewFaultHub()
	fleetHub := NewFleetControlHub()
	ts := &TunnelServer{faultHub: faultHub, fleetControl: fleetHub}
	now := time.Now().UnixMilli()
	snap := sampleAgentSnapshot("ag_0123456789ab", "line-legacy", now)
	client, server := net.Pipe()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan struct{})
	go func() { ts.handleControlStream(server); close(done) }()
	raw, _ := json.Marshal(snap)
	_, _ = client.Write(append(raw, '\n'))
	var ack fault.AgentAck
	line, err := fleetcontrol.ReadLine(bufio.NewReaderSize(client, 4096), fleetcontrol.MaxControlReply)
	_ = client.Close()
	<-done
	if err != nil || json.Unmarshal(line, &ack) != nil || !ack.OK || ack.Miners != len(snap.Miners) {
		t.Fatalf("legacy fault snapshot did not reach FaultHub: ack=%+v err=%v line=%s", ack, err, line)
	}
	if ov := faultHub.Overview(now); ov.Summary.Agents != 1 || ov.Summary.Miners != len(snap.Miners) {
		t.Fatalf("FaultHub aggregation changed: %+v", ov.Summary)
	}

	// Simulate the old v1.6.17 server: its FaultHub receives a new fleet
	// envelope. It must reject it as an invalid snapshot without mutating state.
	oldFaultHub := NewFaultHub()
	client, server = net.Pipe()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	done = make(chan struct{})
	go func() { oldFaultHub.HandleStream(server); close(done) }()
	reqID, _ := fleetcontrol.NewRequestID()
	env, _ := json.Marshal(fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge,
		AgentID: "fca_0123456789abcdef01234567", RequestID: reqID,
	})
	_, _ = client.Write(append(env, '\n'))
	line, err = fleetcontrol.ReadLine(bufio.NewReaderSize(client, 4096), fleetcontrol.MaxControlReply)
	_ = client.Close()
	<-done
	if err != nil || json.Unmarshal(line, &ack) != nil || ack.OK {
		t.Fatalf("old FaultHub unexpectedly accepted new envelope: ack=%+v err=%v line=%s", ack, err, line)
	}
	if ov := oldFaultHub.Overview(now); ov.Summary.Agents != 0 || ov.Summary.Miners != 0 {
		t.Fatalf("old FaultHub mutated by new envelope: %+v", ov.Summary)
	}
}

func TestNonMuxTargetZeroProbeCannotCarryControlEnvelopes(t *testing.T) {
	psk := bytes.Repeat([]byte{0xab}, 32)
	pskText := base64.RawURLEncoding.EncodeToString(psk)
	ts := &TunnelServer{
		cfg:          &config.ServerConfig{Tunnel: config.TunnelServerConfig{PSK: pskText}},
		replay:       atcrypto.NewReplayCache(5 * time.Second),
		faultHub:     NewFaultHub(),
		fleetControl: NewFleetControlHub(),
		gpuControl:   NewGPUControlHub(),
		logger:       proxy.NewLogBuffer(10),
	}
	clientRaw, serverRaw := net.Pipe()
	done := make(chan struct{})
	go func() { ts.handleIncoming(serverRaw); close(done) }()
	clientTC, err := atcrypto.ClientHandshake(clientRaw, atcrypto.ClientHandshakeConfig{
		PSK: psk, TargetPort: 0, CipherSuite: atcrypto.CipherAES256GCM, Timeout: 3 * time.Second, Mux: false,
	})
	if err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	env := `{"protocol":"aerotunnel-fleet-control-v1","type":"challenge","agent_id":"fca_0123456789abcdef01234567","request_id":"req_0123456789abcdef0123456789abcdef"}` + "\n"
	// The server probe may close after reading its 64-byte buffer, so a write
	// error here is expected; what matters is that it never dispatches to hubs.
	_, _ = clientTC.Write([]byte(env))
	_ = clientTC.SetReadDeadline(time.Now().Add(600 * time.Millisecond))
	buf := make([]byte, 512)
	if n, rerr := clientTC.Read(buf); n > 0 {
		t.Fatalf("non-Mux targetPort 0 returned control data (%v): %q", rerr, buf[:n])
	}
	_ = clientTC.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("non-Mux targetPort 0 probe connection was not closed")
	}
}

func TestControlStreamRouterUnknownFleetVersionIsAnsweredByFleetHub(t *testing.T) {
	fleetHub := NewFleetControlHub()
	if err := fleetHub.SetStoreDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	ts := &TunnelServer{faultHub: NewFaultHub(), fleetControl: fleetHub}
	client, server := net.Pipe()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan struct{})
	go func() { ts.handleControlStream(server); close(done) }()
	env, _ := json.Marshal(fleetcontrol.Envelope{Protocol: "aerotunnel-fleet-control-v99", Type: "challenge", AgentID: "fca_0123456789abcdef01234567", RequestID: "req_0123456789abcdef0123456789abcdef"})
	_, _ = client.Write(append(env, '\n'))
	line, err := fleetcontrol.ReadLine(bufio.NewReaderSize(client, 4096), fleetcontrol.MaxControlReply)
	_ = client.Close()
	<-done
	var rep fleetcontrol.Reply
	if err != nil || json.Unmarshal(line, &rep) != nil || rep.OK || rep.ErrorCode != "unsupported_protocol" {
		t.Fatalf("unknown fleet version reply=%+v err=%v line=%s", rep, err, line)
	}
}
