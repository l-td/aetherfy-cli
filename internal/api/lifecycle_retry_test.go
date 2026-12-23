package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// codeServer answers the first `failures` requests with `status`/`code`, then
// 202. Counts every request it received.
func codeServer(t *testing.T, failures int32, status int, code string) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		if n <= failures {
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"detail":{"code":%q,"message":"busy, retry in a few seconds"}}`, code)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"status":"paused"}`)
	}))

	return srv, &hits
}

// withFastBackoff records the waits the retry asks for instead of sleeping
// them, so the suite stays fast and a test can assert WHICH wait was asked for
// (an event), never how long anything took.
func withFastBackoff(t *testing.T) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	orig := lifecycleSleep
	lifecycleSleep = func(d time.Duration) { waits = append(waits, d) }
	t.Cleanup(func() { lifecycleSleep = orig })
	return &waits
}

func TestLifecycleRetriesContendedCodes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   string
	}{
		{"409 agent-row held", http.StatusConflict, "AGENT_OPERATION_IN_PROGRESS"},
		{"503 no database slot, refused before anything ran", http.StatusServiceUnavailable, "RESOURCE_BUSY"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withFastBackoff(t)
			// Busy twice, then succeed.
			srv, hits := codeServer(t, 2, tc.status, tc.code)
			defer srv.Close()

			c := NewClientWithURL(srv.URL, "afy_test_key")
			if err := c.StopAgent("some-agent"); err != nil {
				t.Fatalf("stop should have succeeded after retrying: %v", err)
			}
			if got := atomic.LoadInt32(hits); got != 3 {
				t.Errorf("server saw %d request(s); want 3 (2 contended + 1 success)", got)
			}
		})
	}
}

func TestLifecycleRetryIsBounded(t *testing.T) {
	withFastBackoff(t)
	// Never clears.
	srv, hits := codeServer(t, 1<<30, http.StatusConflict, "AGENT_OPERATION_IN_PROGRESS")
	defer srv.Close()

	c := NewClientWithURL(srv.URL, "afy_test_key")
	err := c.StopAgent("some-agent")
	if err == nil {
		t.Fatal("expected the contended error to surface once attempts are exhausted")
	}
	if got := atomic.LoadInt32(hits); got != int32(lifecycleRetryAttempts) {
		t.Errorf("server saw %d request(s); want exactly %d", got, lifecycleRetryAttempts)
	}
}

// The whole safety argument is that we retry ONLY codes meaning "never ran".
// A state answer must fail on the first response — retrying AGENT_ALREADY_PAUSED
// would spin for 30s before reporting something already true.
func TestLifecycleDoesNotRetryStateAnswers(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   string
	}{
		{"already paused", http.StatusConflict, "AGENT_ALREADY_PAUSED"},
		{"pending deployments", http.StatusConflict, "AGENT_HAS_PENDING_DEPLOYMENTS"},
		{"already archived", http.StatusConflict, "AGENT_ALREADY_ARCHIVED"},
		{"not found", http.StatusNotFound, "AGENT_NOT_FOUND"},
		{"plan limit", http.StatusForbidden, "PLAN_LIMIT_EXCEEDED"},
		{"other 503", http.StatusServiceUnavailable, "AGENT_RESUME_FAILED"},
		{"server error", http.StatusInternalServerError, "INTERNAL_ERROR"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withFastBackoff(t)
			srv, hits := codeServer(t, 1<<30, tc.status, tc.code)
			defer srv.Close()

			c := NewClientWithURL(srv.URL, "afy_test_key")
			if err := c.StopAgent("some-agent"); err == nil {
				t.Fatal("expected an error")
			}
			if got := atomic.LoadInt32(hits); got != 1 {
				t.Errorf("server saw %d request(s); want exactly 1 — %s is a state "+
					"answer and must fail fast", got, tc.code)
			}
		})
	}
}

// All four lifecycle verbs go through the retry, not just stop.
func TestEveryLifecycleVerbRetries(t *testing.T) {
	verbs := map[string]func(*Client) error{
		"stop":    func(c *Client) error { return c.StopAgent("a") },
		"start":   func(c *Client) error { _, err := c.StartAgent("a", nil); return err },
		"archive": func(c *Client) error { return c.ArchiveAgent("a") },
		"restore": func(c *Client) error { return c.RestoreAgent("a") },
	}

	for name, call := range verbs {
		t.Run(name, func(t *testing.T) {
			withFastBackoff(t)
			srv, hits := codeServer(t, 1, http.StatusConflict, "AGENT_OPERATION_IN_PROGRESS")
			defer srv.Close()

			c := NewClientWithURL(srv.URL, "afy_test_key")
			if err := call(c); err != nil {
				t.Fatalf("%s should have succeeded after one retry: %v", name, err)
			}
			if got := atomic.LoadInt32(hits); got != 2 {
				t.Errorf("%s: server saw %d request(s); want 2", name, got)
			}
		})
	}
}

// answer is one scripted reply of scriptServer.
type answer struct {
	status     int
	body       string
	retryAfter string // the Retry-After header, "" for none
}

// unavailable is the resume's "nothing was started" answer.
func unavailable(retryAfter string) answer {
	return answer{http.StatusServiceUnavailable,
		`{"detail":{"code":"SERVICE_UNAVAILABLE","message":"Could not resume agent 'a' now: nothing was started and it is still paused."}}`,
		retryAfter}
}

// notPaused is /start's refusal for an agent in state `state`.
func notPaused(state string) answer {
	return answer{http.StatusConflict,
		fmt.Sprintf(`{"detail":{"code":"AGENT_NOT_PAUSED","message":"not paused","agent":"a","current_state":%q}}`, state),
		""}
}

var resumed = answer{http.StatusOK, `{"status":"running","agent_id":"00000000-0000-0000-0000-000000000001","readiness":"serving"}`, ""}

// scriptServer answers request n with script[n], and every request past the
// script with its last answer. Counts every request.
func scriptServer(t *testing.T, script ...answer) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(atomic.AddInt32(&hits, 1)) - 1
		if n >= len(script) {
			n = len(script) - 1
		}
		a := script[n]
		w.Header().Set("Content-Type", "application/json")
		if a.retryAfter != "" {
			w.Header().Set("Retry-After", a.retryAfter)
		}
		w.WriteHeader(a.status)
		fmt.Fprint(w, a.body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func codeOf(err error) string {
	if apiErr, ok := err.(*APIError); ok {
		return apiErr.Code
	}
	return ""
}

// The resume's 503 SERVICE_UNAVAILABLE says nothing was started: the start is
// sent again after the wait the answer's Retry-After asks for.
func TestStartRetriesServiceUnavailableAfterItsRetryAfter(t *testing.T) {
	waits := withFastBackoff(t)
	srv, hits := scriptServer(t, unavailable("5"), unavailable("5"), resumed)

	result, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil)
	if err != nil {
		t.Fatalf("start should have succeeded after two refusals that started nothing: %v", err)
	}
	if got := atomic.LoadInt32(hits); got != 3 {
		t.Errorf("server saw %d request(s); want 3 (2 unavailable + 1 resumed)", got)
	}
	if want := []time.Duration{5 * time.Second, 5 * time.Second}; fmt.Sprint(*waits) != fmt.Sprint(want) {
		t.Errorf("waits asked for = %v; want %v, the answers' Retry-After", *waits, want)
	}
	if result.Status != AgentStatusRunning || result.Readiness == nil || *result.Readiness != "serving" {
		t.Errorf("result = %+v; want the final answer's (running, serving)", result)
	}
}

// Without a Retry-After the retry takes the doubling wait.
func TestStartServiceUnavailableWithoutRetryAfterTakesTheDoublingWait(t *testing.T) {
	waits := withFastBackoff(t)
	srv, _ := scriptServer(t, unavailable(""), unavailable(""), resumed)

	if _, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil); err != nil {
		t.Fatalf("start: %v", err)
	}
	if want := []time.Duration{lifecycleRetryBaseWait, 2 * lifecycleRetryBaseWait}; fmt.Sprint(*waits) != fmt.Sprint(want) {
		t.Errorf("waits asked for = %v; want %v", *waits, want)
	}
}

// The contended codes keep the doubling wait even when the answer carries a
// Retry-After: only the start's own codes are timed by the header.
func TestContendedCodesKeepTheDoublingWait(t *testing.T) {
	waits := withFastBackoff(t)
	busy := answer{http.StatusServiceUnavailable, `{"detail":{"code":"RESOURCE_BUSY","message":"busy"}}`, "5"}
	srv, _ := scriptServer(t, busy, busy, resumed)

	if _, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil); err != nil {
		t.Fatalf("start: %v", err)
	}
	if want := []time.Duration{lifecycleRetryBaseWait, 2 * lifecycleRetryBaseWait}; fmt.Sprint(*waits) != fmt.Sprint(want) {
		t.Errorf("waits asked for = %v; want %v", *waits, want)
	}
}

func TestStartRetryOfServiceUnavailableIsBounded(t *testing.T) {
	withFastBackoff(t)
	srv, hits := scriptServer(t, unavailable("5"))

	_, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil)
	if codeOf(err) != CodeServiceUnavailable {
		t.Fatalf("err = %v; want the SERVICE_UNAVAILABLE refusal once attempts are exhausted", err)
	}
	if got := atomic.LoadInt32(hits); got != int32(lifecycleRetryAttempts) {
		t.Errorf("server saw %d request(s); want exactly %d", got, lifecycleRetryAttempts)
	}
}

// Stop, archive and restore keep failing fast on SERVICE_UNAVAILABLE: there it
// can come partway through, and a re-sent request has no answer that says it
// already took effect.
func TestOtherVerbsFailFastOnServiceUnavailable(t *testing.T) {
	verbs := map[string]func(*Client) error{
		"stop":    func(c *Client) error { return c.StopAgent("a") },
		"archive": func(c *Client) error { return c.ArchiveAgent("a") },
		"restore": func(c *Client) error { return c.RestoreAgent("a") },
	}
	for name, call := range verbs {
		t.Run(name, func(t *testing.T) {
			withFastBackoff(t)
			srv, hits := scriptServer(t, unavailable("5"))
			if err := call(NewClientWithURL(srv.URL, "afy_test_key")); codeOf(err) != CodeServiceUnavailable {
				t.Fatalf("err = %v; want SERVICE_UNAVAILABLE", err)
			}
			if got := atomic.LoadInt32(hits); got != 1 {
				t.Errorf("%s: server saw %d request(s); want exactly 1", name, got)
			}
		})
	}
}

// The start retries SERVICE_UNAVAILABLE and nothing else beyond the contended
// codes: any other server answer may have half-applied.
func TestStartFailsFastOnOtherServerAnswers(t *testing.T) {
	for _, a := range []answer{
		{http.StatusServiceUnavailable, `{"detail":{"code":"AGENT_RESUME_FAILED","message":"x"}}`, "5"},
		{http.StatusServiceUnavailable, `{"detail":{"code":"REQUEST_TIMED_OUT","message":"x"}}`, "5"},
		{http.StatusInternalServerError, `{"detail":{"code":"INTERNAL_ERROR","message":"x"}}`, ""},
		// SERVICE_UNAVAILABLE under another status is not the resume's answer.
		{http.StatusBadGateway, `{"detail":{"code":"SERVICE_UNAVAILABLE","message":"x"}}`, "5"},
	} {
		t.Run(a.body, func(t *testing.T) {
			withFastBackoff(t)
			srv, hits := scriptServer(t, a)
			if _, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil); err == nil {
				t.Fatal("expected an error")
			}
			if got := atomic.LoadInt32(hits); got != 1 {
				t.Errorf("server saw %d request(s); want exactly 1", got)
			}
		})
	}
}

// A re-sent start that finds the agent running is the resume done.
func TestAReSentStartThatFindsTheAgentRunningSucceeds(t *testing.T) {
	withFastBackoff(t)
	srv, hits := scriptServer(t, unavailable("5"), notPaused(AgentStatusRunning))

	result, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil)
	if err != nil {
		t.Fatalf("a re-sent start answered AGENT_NOT_PAUSED (running) is the resume done, got %v", err)
	}
	if got := atomic.LoadInt32(hits); got != 2 {
		t.Errorf("server saw %d request(s); want 2", got)
	}
	if result.Status != AgentStatusRunning || result.Readiness != nil || result.Resume != nil {
		t.Errorf("result = %+v; want status running and nothing else claimed", result)
	}
}

// On the first attempt AGENT_NOT_PAUSED is the refusal it says: the agent was
// not paused when this command asked.
func TestAgentNotPausedOnTheFirstStartIsARefusal(t *testing.T) {
	withFastBackoff(t)
	srv, hits := scriptServer(t, notPaused(AgentStatusRunning))

	if _, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil); codeOf(err) != codeAgentNotPaused {
		t.Fatalf("err = %v; want the AGENT_NOT_PAUSED refusal", err)
	}
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Errorf("server saw %d request(s); want exactly 1", got)
	}
}

// The same code answers an agent an archive or a usage pause holds. A re-sent
// start that meets one is refused, never read as resumed.
func TestAReSentStartRefusedForAnotherStateIsARefusal(t *testing.T) {
	for _, state := range []string{"archiving", "archived", "usage_paused"} {
		t.Run(state, func(t *testing.T) {
			withFastBackoff(t)
			srv, hits := scriptServer(t, unavailable("5"), notPaused(state))

			_, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil)
			if codeOf(err) != codeAgentNotPaused {
				t.Fatalf("err = %v; want the AGENT_NOT_PAUSED refusal (current_state %s)", err, state)
			}
			if apiErr := err.(*APIError); apiErr.CurrentState != state {
				t.Errorf("CurrentState = %q; want %q", apiErr.CurrentState, state)
			}
			if got := atomic.LoadInt32(hits); got != 2 {
				t.Errorf("server saw %d request(s); want 2", got)
			}
		})
	}
}

// The longest Retry-After honoured is the longest wait the doubling schedule
// takes: a larger one waits that long, never longer.
func TestAStartRetryAfterAboveTheCapWaitsTheCap(t *testing.T) {
	waits := withFastBackoff(t)
	busy := answer{http.StatusConflict, `{"detail":{"code":"AGENT_OPERATION_IN_PROGRESS","message":"busy"}}`, ""}
	// The doubling schedule, read from a start the row stays busy for: its
	// last wait is the longest.
	srv, _ := scriptServer(t, busy)
	if _, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil); err == nil {
		t.Fatal("a row that stays busy should surface once attempts are exhausted")
	}
	schedule := append([]time.Duration(nil), (*waits)...)
	longest := schedule[len(schedule)-1]

	*waits = nil
	srv2, _ := scriptServer(t, unavailable("3600"), resumed)
	if _, err := NewClientWithURL(srv2.URL, "afy_test_key").StartAgent("a", nil); err != nil {
		t.Fatalf("start: %v", err)
	}
	if want := []time.Duration{longest}; fmt.Sprint(*waits) != fmt.Sprint(want) {
		t.Errorf("a Retry-After of 3600 s waited %v; want %v, the longest wait of the schedule %v",
			*waits, want, schedule)
	}
}

// A Retry-After under the cap is waited as given.
func TestAStartRetryAfterUnderTheCapIsWaitedAsGiven(t *testing.T) {
	waits := withFastBackoff(t)
	srv, _ := scriptServer(t, unavailable("7"), resumed)
	if _, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", nil); err != nil {
		t.Fatalf("start: %v", err)
	}
	if want := []time.Duration{7 * time.Second}; fmt.Sprint(*waits) != fmt.Sprint(want) {
		t.Errorf("waits = %v; want %v", *waits, want)
	}
}

// The start tells its caller before each wait (never after it), with the
// attempt that follows, the number of attempts and the wait itself.
func TestTheStartTellsEachWaitBeforeItWaits(t *testing.T) {
	var events []string
	orig := lifecycleSleep
	lifecycleSleep = func(d time.Duration) { events = append(events, fmt.Sprintf("sleep %v", d)) }
	t.Cleanup(func() { lifecycleSleep = orig })
	busy := answer{http.StatusServiceUnavailable, `{"detail":{"code":"RESOURCE_BUSY","message":"busy"}}`, ""}
	srv, _ := scriptServer(t, unavailable("5"), busy, resumed)

	_, err := NewClientWithURL(srv.URL, "afy_test_key").StartAgent("a", func(w StartWait) {
		events = append(events, fmt.Sprintf("told %d/%d %v", w.Attempt, w.Of, w.Wait))
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	want := []string{"told 2/5 5s", "sleep 5s", "told 3/5 4s", "sleep 4s"}
	if fmt.Sprint(events) != fmt.Sprint(want) {
		t.Errorf("events = %v; want %v", events, want)
	}
}
