package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/l-td/aetherfy-cli/internal/api"
)

// startRetryServer answers the first start 503 SERVICE_UNAVAILABLE with a
// Retry-After of one second (the smallest the header can say), then 200.
func startRetryServer(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var starts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/agents/api/start") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if atomic.AddInt32(&starts, 1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"detail":{"code":"SERVICE_UNAVAILABLE","message":"Could not resume agent 'api' now: nothing was started and it is still paused."}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"running","agent_id":"a","readiness":"serving"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &starts
}

// Before each wait of the start's retry `afy start` writes one line to stderr,
// in text and in JSON mode alike, and never to stdout: in JSON mode stdout is
// the result alone.
func TestAStartThatWaitsSaysSoOnStderrOnly(t *testing.T) {
	line := startRetryLine("api", api.StartWait{Attempt: 2, Of: 5, Wait: time.Second})
	for _, mode := range []struct {
		name string
		json bool
	}{{"text", false}, {"json", true}} {
		t.Run(mode.name, func(t *testing.T) {
			jsonRun(t, mode.json)
			srv, starts := startRetryServer(t)
			client := api.NewClientWithURL(srv.URL, "afy_test_key")

			var err error
			var stderr string
			stdout := captureStdout(t, func() {
				stderr = captureStderr(t, func() { err = startAgent(client, "api", false) })
			})
			if err != nil {
				t.Fatalf("start: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
			}
			if got := atomic.LoadInt32(starts); got != 2 {
				t.Fatalf("%d start(s); want 2", got)
			}
			if n := strings.Count(stderr, line); n != 1 {
				t.Errorf("the wait's line is on stderr %d time(s); want once:\n%s", n, stderr)
			}
			if strings.Contains(stdout, "trying again") {
				t.Errorf("the wait's line reached stdout:\n%s", stdout)
			}
			if mode.json && !strings.HasPrefix(strings.TrimSpace(stdout), "{") {
				t.Errorf("JSON-mode stdout is not the result alone:\n%s", stdout)
			}
		})
	}
}

// The line says why the command pauses, in plain words: how long, which
// attempt of how many, and that nothing was started.
func TestTheStartRetryLineSaysWhyAndHowLong(t *testing.T) {
	got := startRetryLine("api", api.StartWait{Attempt: 2, Of: 5, Wait: 5 * time.Second})
	want := "Aetherfy could not start agent 'api' yet, and nothing was started; trying again in 5s (attempt 2 of 5)."
	if got != want {
		t.Errorf("line = %q\nwant   %q", got, want)
	}
}
