package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"strings"

	"aerotunnel/internal/fleetcontrol"
)

// fleetReplayConn prepends the already-consumed first line while preserving
// any bytes the shared bufio.Reader read-ahead from the underlying Mux stream.
type fleetReplayConn struct {
	net.Conn
	r io.Reader
}

func (c *fleetReplayConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// handleControlStream is the compatibility router for Mux targetPort 0. Old
// v1.6.17 fault snapshots and their FaultHub semantics are left untouched; new
// fleet-control envelopes are dispatched only when the protocol field matches.
func (ts *TunnelServer) handleControlStream(conn net.Conn) {
	if conn == nil {
		return
	}
	br := bufio.NewReaderSize(conn, 32*1024)
	line, err := fleetcontrol.ReadLine(br, fleetcontrol.MaxControlLine)
	if err != nil {
		_ = conn.Close()
		return
	}
	var probe struct {
		Protocol string `json:"protocol"`
	}
	_ = json.Unmarshal(bytes.TrimSpace(line), &probe)
	if strings.HasPrefix(probe.Protocol, "aerotunnel-fleet-control") {
		if ts.fleetControl == nil {
			_ = conn.Close()
			return
		}
		ts.fleetControl.HandleStreamWithReader(conn, br, line)
		return
	}
	if strings.HasPrefix(probe.Protocol, "aerotunnel-gpu-control") {
		if ts.gpuControl == nil {
			_ = conn.Close()
			return
		}
		ts.gpuControl.HandleStreamWithReader(conn, br, line)
		return
	}
	if ts.faultHub == nil {
		_ = conn.Close()
		return
	}
	// The default FaultHub handler re-parses the same first line and applies its
	// existing schema/size/privacy checks, preserving old-client behavior.
	ts.faultHub.HandleStream(&fleetReplayConn{Conn: conn, r: io.MultiReader(bytes.NewReader(line), br)})
}
