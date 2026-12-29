package fault

// AgentSnapshotSchemaVersion versions the metadata-only uplink sent by a
// tunnel client to its configured server over the existing encrypted Mux
// connection. It never contains PSKs, console credentials, wallet/worker
// names, pool URLs, logs or permission data.
const AgentSnapshotSchemaVersion = "aerotunnel-agent-fault-v1"

// ControlStreamPort opens a private Mux logical stream for fault telemetry.
// Port 0 cannot be a TCP forwarding target and is already reserved for
// encrypted PING/PONG; as a Mux stream it is handled locally by the server
// and is never dialled to an upstream host.
const ControlStreamPort uint16 = 0

// MaxAgentMiners bounds one snapshot to keep server ingestion and storage
// predictable even for a very large agent.
const MaxAgentMiners = 5000

// AgentMiner is one LAN miner's normalized fault state. IP/MAC are sent only
// over the encrypted tunnel to the operator's own server for fleet grouping.
type AgentMiner struct {
	IP            string `json:"ip"`
	MAC           string `json:"mac,omitempty"`
	Brand         string `json:"brand,omitempty"`
	Model         string `json:"model,omitempty"`
	Firmware      string `json:"firmware,omitempty"`
	Status        string `json:"status,omitempty"`
	LastSuccessTs int64  `json:"last_success_ts,omitempty"`
	UpdatedAtTs   int64  `json:"updated_at_ts,omitempty"`
	Report        Report `json:"report"`
}

// AgentSnapshot is a full, replace-by-agent state view. The server dedupes
// outcomes by stable fields so resent history is idempotent.
type AgentSnapshot struct {
	SchemaVersion string       `json:"schema_version"`
	AgentID       string       `json:"agent_id"`
	SiteID        string       `json:"site_id,omitempty"`
	AgentVersion  string       `json:"agent_version,omitempty"`
	GeneratedAtTs int64        `json:"generated_at_ts"`
	Sequence      uint64       `json:"sequence,omitempty"`
	Miners        []AgentMiner `json:"miners"`
	Outcomes      []Outcome    `json:"outcomes,omitempty"`
	// Events is the v2.0.8 incremental event batch (max 50 per snapshot).
	// It is omitempty so old servers/client snapshots stay compatible.
	Events []Event `json:"events,omitempty"`
}

// AgentAck is returned on the same private Mux stream after a snapshot was
// validated and stored by the server.
type AgentAck struct {
	OK            bool   `json:"ok"`
	Error         string `json:"error,omitempty"`
	ReceivedAtTs  int64  `json:"received_at_ts,omitempty"`
	Miners        int    `json:"miners,omitempty"`
	OutcomesAdded int    `json:"outcomes_added,omitempty"`
	// EventsAccepted / AcceptedEventIDs acknowledge incremental events so the
	// client can clear its bounded offline queue. Old servers omit them and
	// the client keeps events queued for a bounded retry.
	EventsAccepted   int      `json:"events_accepted,omitempty"`
	EventsAdded      int      `json:"events_added,omitempty"`
	AcceptedEventIDs []string `json:"accepted_event_ids,omitempty"`
}
