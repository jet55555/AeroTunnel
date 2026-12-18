package proxy

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"
)

// Mining pools answer a repeated (job_id, nonce) with error 22 "duplicate" and
// count it as a rejected share for the worker. ASIC firmware re-sends a share
// whenever it does not see the verdict in time (job switch, dropped response,
// brief reconnect), so the pool ends up rejecting work it already accepted.
//
// shareReplyCache remembers the upstream verdict for each recently submitted
// share. A retry of the very same share is answered locally with that verdict
// instead of being forwarded a second time: the pool never sees the duplicate,
// and the miner still learns the true result (accepted when the first copy was
// accepted), so its own reject counter stays clean too.
const (
	// shareReplyTTL is long enough to cover firmware retry timers and short
	// enough that a job id reused much later is not mistaken for a retry.
	shareReplyTTL = 10 * time.Minute
	// shareReplyLimit bounds the cache; it holds ~1 entry per share, so this is
	// several minutes of a busy rule.
	shareReplyLimit = 4096
	// shareReplyWaits bounds how many retries may queue on one in-flight share.
	shareReplyWaits = 8
)

type shareReplyEntry struct {
	at   time.Time
	resp []byte            // upstream response line, original request id
	wait []json.RawMessage // request ids of retries waiting for the verdict
}

type shareReplyCache struct {
	mu  sync.Mutex
	m   map[string]*shareReplyEntry
	ops int
	now func() time.Time
}

func newShareReplyCache() *shareReplyCache {
	return &shareReplyCache{m: make(map[string]*shareReplyEntry, 256), now: time.Now}
}

func (c *shareReplyCache) pruneLocked(now time.Time) {
	for k, e := range c.m {
		if now.Sub(e.at) > shareReplyTTL {
			delete(c.m, k)
		}
	}
}

// begin registers a submitted share. first is true when this is the first time
// the share is seen and it must be forwarded upstream. When first is false the
// verdict may already be known (hasResp).
func (c *shareReplyCache) begin(key string) (resp []byte, hasResp, first bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	c.ops++
	if c.ops%64 == 0 || len(c.m) >= shareReplyLimit {
		c.pruneLocked(now)
	}
	if e, ok := c.m[key]; ok {
		if now.Sub(e.at) > shareReplyTTL {
			delete(c.m, key)
		} else {
			return e.resp, len(e.resp) > 0, false
		}
	}
	if len(c.m) >= shareReplyLimit {
		// Cache pressure: drop the oldest verdict so a busy rule keeps working.
		oldestKey := ""
		var oldest time.Time
		for k, e := range c.m {
			if oldestKey == "" || e.at.Before(oldest) {
				oldestKey, oldest = k, e.at
			}
		}
		if oldestKey != "" {
			delete(c.m, oldestKey)
		}
	}
	c.m[key] = &shareReplyEntry{at: now}
	return nil, false, true
}

// addWaiter attaches a retry to a share whose first copy is still in flight.
func (c *shareReplyCache) addWaiter(key string, id json.RawMessage) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || len(id) == 0 || len(e.resp) > 0 || len(e.wait) >= shareReplyWaits {
		return false
	}
	e.wait = append(e.wait, append(json.RawMessage(nil), id...))
	return true
}

// store records the upstream verdict and returns the retries that must be
// answered with it.
func (c *shareReplyCache) store(key string, resp []byte) ([]json.RawMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok {
		return nil, false
	}
	e.resp = append([]byte(nil), resp...)
	wait := e.wait
	e.wait = nil
	return wait, true
}

// forget drops a share that was never forwarded (dropped locally), so a later
// retry can be forwarded normally instead of being answered with a stale miss.
func (c *shareReplyCache) forget(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
}

func (c *shareReplyCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// shareKey builds the identity of one submitted share. Every submit parameter
// is part of the key, so two different shares can never collide.
func shareKey(scope string, params json.RawMessage) string {
	var compact bytes.Buffer
	var buf bytes.Buffer
	buf.WriteString(scope)
	buf.WriteByte('|')
	if err := json.Compact(&compact, params); err == nil {
		buf.Write(compact.Bytes())
	} else {
		buf.Write(params)
	}
	return buf.String()
}

// rawID converts a decoded JSON-RPC id back into raw JSON so it can be written
// into a replayed response.
func rawID(v any) json.RawMessage {
	out, err := json.Marshal(v)
	if err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// duplicateReply answers a retry that cannot be queued behind the first copy
// (waiter list full) so the miner stops retrying instead of hanging.
func duplicateReply(id json.RawMessage) []byte {
	if len(id) == 0 {
		return nil
	}
	var buf bytes.Buffer
	buf.WriteString(`{"id":`)
	buf.Write(id)
	buf.WriteString(`,"result":false,"error":[22,"duplicate",null]}`)
	return buf.Bytes()
}

// rewriteReplyID returns resp with the request id replaced, so a cached verdict
// can answer a retry that used a different id.
func rewriteReplyID(resp []byte, id json.RawMessage) []byte {
	if len(resp) == 0 || len(id) == 0 {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(resp, &obj); err != nil {
		return nil
	}
	obj["id"] = id
	out, err := json.Marshal(obj)
	if err != nil {
		return nil
	}
	return out
}
