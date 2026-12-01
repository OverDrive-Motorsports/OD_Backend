/**
##
## OverDrive 2026
## All Technical rights reserved
##
## sse_flush_test.go - Verifies SSE frames flow through the full gateway
## middleware chain (auth, rate limit, logging, reverse proxy) incrementally
## rather than being buffered until the upstream response completes.
##
*/

package httpinbound

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"overdrive/gateway/internal/core/domain"
)

// TestStreamedResponseFlowsIncrementallyThroughGateway proves that a response
// the upstream writes and flushes chunk by chunk is delivered to the client
// chunk by chunk through the full middleware chain (RequestLogger -> RateLimit
// -> auth -> ReverseProxy), not buffered until the handler returns. It fails if
// the gap between receiving chunk 1 and chunk 2 is not clearly visible (i.e. if
// everything arrived at once at the end).
//
// race-data-service's GET /race/replay streams its JSON dump part by part and
// relies on this: the Flush() passthrough of logging_middleware.go's
// statusRecorder is easy to break by accident, see that file for why.
func TestStreamedResponseFlowsIncrementallyThroughGateway(t *testing.T) {
	const interChunkDelay = 300 * time.Millisecond

	// Fake upstream emitting three JSON lines with a deliberate delay between
	// them, flushing after each.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		for i := 0; i < 3; i++ {
			if i > 0 {
				time.Sleep(interChunkDelay)
			}
			w.Write([]byte("{\"part\":" + string(rune('0'+i)) + "}\n"))
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}

	routes := []domain.Route{{Prefix: "/v1/race-data", Targets: []*url.URL{upstreamURL}, Access: domain.AccessUser}}
	handler, err := newTestHandler(t, routes)
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}

	gateway := httptest.NewServer(handler)
	defer gateway.Close()

	req, err := http.NewRequest(http.MethodGet, gateway.URL+"/v1/race-data/flush-passthrough-check", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+signTestJWT(t, "user", time.Minute))

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	reader := bufio.NewReader(resp.Body)
	var chunkTimes []time.Time
	for len(chunkTimes) < 3 {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read line: %v (chunks seen so far: %d)", err, len(chunkTimes))
		}
		if strings.HasPrefix(line, `{"part":`) {
			chunkTimes = append(chunkTimes, time.Now())
		}
	}

	// If chunks were buffered until the response ended, all three timestamps
	// would be captured back-to-back within microseconds of each other. We
	// assert the observed gaps are a meaningful fraction of the deliberate
	// upstream delay, proving each chunk was flushed and delivered as soon as
	// the upstream produced it.
	gap1 := chunkTimes[1].Sub(chunkTimes[0])
	gap2 := chunkTimes[2].Sub(chunkTimes[1])
	minExpected := interChunkDelay / 2

	if gap1 < minExpected {
		t.Errorf("chunk 1->2 arrived too fast (%s), expected >= %s: chunks were buffered, not streamed", gap1, minExpected)
	}
	if gap2 < minExpected {
		t.Errorf("chunk 2->3 arrived too fast (%s), expected >= %s: chunks were buffered, not streamed", gap2, minExpected)
	}
	t.Logf("observed inter-chunk gaps through gateway: %s, %s (upstream delay was %s)", gap1, gap2, interChunkDelay)
}
