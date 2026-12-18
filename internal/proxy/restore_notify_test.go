package proxy

import (
	"bytes"
	"encoding/json"
	"testing"
)

func cleanJobsFlag(t *testing.T, line []byte) bool {
	t.Helper()
	var obj struct {
		Params []any `json:"params"`
	}
	if err := json.Unmarshal(line, &obj); err != nil {
		t.Fatalf("unmarshal notify: %v", err)
	}
	if len(obj.Params) < 2 {
		t.Fatalf("notify params too short: %d", len(obj.Params))
	}
	flag, ok := obj.Params[len(obj.Params)-1].(bool)
	if !ok {
		t.Fatalf("last notify param is not a bool: %T", obj.Params[len(obj.Params)-1])
	}
	return flag
}

// Re-sending the exact same job with clean_jobs=true after a fee window makes
// ASICs restart the job from the same nonce base and re-submit shares the pool
// already accepted (F2Pool "duplicate"). The unchanged job must be restored
// verbatim so the miner keeps its nonce space.
func TestRestoreNotifyLineUnchangedJobKeepsNonceSpace(t *testing.T) {
	job := []byte(`{"id":null,"method":"mining.notify","params":["jobA","0000","gen","merkle",[],"20000000","1d00ffff","65a00000",false]}`)

	out, id := restoreNotifyLine(job, "jobA")
	if id != "jobA" {
		t.Fatalf("last job id = %q, want jobA", id)
	}
	if !bytes.Equal(out, job) {
		t.Fatalf("unchanged job should be forwarded verbatim, got %s", out)
	}
	if cleanJobsFlag(t, out) {
		t.Fatal("clean_jobs must stay false for an already-mined job")
	}
}

// A job the pool produced while the fee window ran is new to the miner and must
// force a work restart.
func TestRestoreNotifyLineNewJobForcesCleanJobs(t *testing.T) {
	job := []byte(`{"id":null,"method":"mining.notify","params":["jobB","0000","gen","merkle",[],"20000000","1d00ffff","65a00000",false]}`)

	out, id := restoreNotifyLine(job, "jobA")
	if id != "jobB" {
		t.Fatalf("last job id = %q, want jobB", id)
	}
	if !cleanJobsFlag(t, out) {
		t.Fatal("clean_jobs should be forced for a new job")
	}
}

func TestRestoreNotifyLineUnparsableJob(t *testing.T) {
	job := []byte(`not-json`)
	out, id := restoreNotifyLine(job, "jobA")
	if id != "" {
		t.Fatalf("last job id = %q, want empty", id)
	}
	if !bytes.Equal(out, job) {
		t.Fatalf("unparsable job should pass through unchanged")
	}
}
