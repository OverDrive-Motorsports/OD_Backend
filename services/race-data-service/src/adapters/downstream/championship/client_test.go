/**
##
## OverDrive 2026
## All Technical rights reserved
##
## client_test.go - Package championshipclient source file for services/race-data-service/src/adapters/downstream/championship.
##
*/

package championshipclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"overdrive/shared/bootstrap"
)

func testServer(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(server.URL, 2*time.Second)
}

// TestClient_GetSession_SuccessDecode proves a 200 JSON response decodes into
// ports.ChampionshipSessionRef correctly.
func TestClient_GetSession_SuccessDecode(t *testing.T) {
	client := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sessions/s1" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sessionId": "s1", "name": "Race"})
	})

	got, err := client.GetSession(context.Background(), "s1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || got.ID != "s1" || got.Name != "Race" {
		t.Fatalf("unexpected decoded session: %+v", got)
	}
}

// TestClient_GetSession_UpstreamNotFound proves a 404 upstream response translates into (nil, nil)
// rather than an error - this is how the usecase layer's "session doesn't exist" contract is built.
func TestClient_GetSession_UpstreamNotFound(t *testing.T) {
	client := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	got, err := client.GetSession(context.Background(), "missing")
	if err != nil || got != nil {
		t.Fatalf("expected nil, nil for a 404 upstream, got %v %v", got, err)
	}
}

// TestClient_GetSession_UpstreamServerError proves a 5xx (or any >=400 non-404) upstream response
// is surfaced as a real error, distinct from the 404 "not found" case.
func TestClient_GetSession_UpstreamServerError(t *testing.T) {
	client := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	got, err := client.GetSession(context.Background(), "s1")
	if err == nil {
		t.Fatal("expected an error for a 500 upstream response")
	}
	if got != nil {
		t.Fatalf("expected a nil payload alongside the error, got %+v", got)
	}
}

// TestClient_GetSession_MalformedJSON proves a response body that isn't valid JSON is surfaced as
// a decode error.
func TestClient_GetSession_MalformedJSON(t *testing.T) {
	client := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not-json"))
	})

	_, err := client.GetSession(context.Background(), "s1")
	if err == nil {
		t.Fatal("expected a JSON decode error")
	}
}

// TestClient_GetSession_ConnectionFailure proves a request to an address with nothing listening
// surfaces as an error rather than hanging or panicking.
func TestClient_GetSession_ConnectionFailure(t *testing.T) {
	client := New("http://127.0.0.1:1", 200*time.Millisecond)

	_, err := client.GetSession(context.Background(), "s1")
	if err == nil {
		t.Fatal("expected a connection error")
	}
}

// TestNew_TrimsTrailingSlash proves New normalizes a trailing slash on baseURL so path
// concatenation never produces a double slash.
func TestNew_TrimsTrailingSlash(t *testing.T) {
	client := New("http://example.com/", time.Second)
	if client.baseURL != "http://example.com" {
		t.Fatalf("expected trailing slash to be trimmed, got %q", client.baseURL)
	}
}

// TestClient_ListChampionshipSessions proves the call hits /championships/{code}/sessions with
// the code path-escaped, decodes the typed rows, maps 404 to (nil, nil), an empty body array
// to a non-nil empty slice, and any other error status to an error.
func TestClient_ListChampionshipSessions(t *testing.T) {
	var gotPath string
	client := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		_, _ = w.Write([]byte(`[{"sessionId":"s1","name":"Race","type":"race","startTime":"2024-03-02T15:00:00Z","eventName":"Bahrain Grand Prix","seasonYear":2024,"circuit":"Bahrain International Circuit"}]`))
	})
	got, err := client.ListChampionshipSessions(context.Background(), "f1/../x")
	if err != nil || len(got) != 1 || got[0].SessionID != "s1" || got[0].SeasonYear != 2024 || got[0].EventName != "Bahrain Grand Prix" || !got[0].StartTime.Equal(time.Date(2024, 3, 2, 15, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected result: %+v err=%v", got, err)
	}
	if gotPath != "/championships/f1%2F..%2Fx/sessions" {
		t.Fatalf("expected the code path-escaped, got %q", gotPath)
	}

	notFound := testServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	if got, err := notFound.ListChampionshipSessions(context.Background(), "nope"); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) on 404, got %+v err=%v", got, err)
	}

	empty := testServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
	if got, err := empty.ListChampionshipSessions(context.Background(), "f1"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("expected an empty non-nil slice, got %#v err=%v", got, err)
	}

	failing := testServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	if _, err := failing.ListChampionshipSessions(context.Background(), "f1"); err == nil {
		t.Fatal("expected an error on a 500 response")
	}
}

// TestClient_PathSegmentsAreEscaped proves client-supplied identifiers cannot change the path
// called on championship-service: "/" and ".." stay inside one escaped segment (no traversal to
// another route), while regular IDs such as "openf1:session:9998" are sent unchanged.
func TestClient_PathSegmentsAreEscaped(t *testing.T) {
	var gotPaths []string
	client := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.EscapedPath())
		w.WriteHeader(http.StatusNotFound)
	})
	ctx := context.Background()
	_, _ = client.GetSession(ctx, "../../internal/ingestion/batches")
	_, _ = client.ListChampionshipSessions(ctx, "f1/../x")
	_, _ = client.GetSession(ctx, "openf1:session:9998")

	want := []string{
		"/sessions/..%2F..%2Finternal%2Fingestion%2Fbatches",
		"/championships/f1%2F..%2Fx/sessions",
		"/sessions/openf1:session:9998",
	}
	if len(gotPaths) != len(want) {
		t.Fatalf("expected %d calls, got %v", len(want), gotPaths)
	}
	for index := range want {
		if gotPaths[index] != want[index] {
			t.Fatalf("call %d: path = %q, want %q", index, gotPaths[index], want[index])
		}
	}
}

// TestClient_GetSession_OversizedResponse proves a championship-service response larger than
// maxResponseBytes fails with bootstrap.ErrResponseTooLarge instead of being decoded whole.
// Streaming 32 MiB through the decoder takes seconds on a CI runner under -race and coverage,
// so this test gets a generous client timeout: it checks the size limit, not the timeout.
func TestClient_GetSession_OversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sessionId":"s1","name":"`))
		chunk := bytes.Repeat([]byte("a"), 1<<20)
		for written := int64(0); written <= maxResponseBytes; written += int64(len(chunk)) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		_, _ = w.Write([]byte(`"}`))
	}))
	t.Cleanup(server.Close)
	client := New(server.URL, time.Minute)

	_, err := client.GetSession(context.Background(), "s1")
	if !errors.Is(err, bootstrap.ErrResponseTooLarge) {
		t.Fatalf("err = %v, want ErrResponseTooLarge", err)
	}
}
