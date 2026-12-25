package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/l-td/aetherfy-cli/internal/api"
	"github.com/l-td/aetherfy-cli/test/cpbudgets"
	"github.com/l-td/aetherfy-cli/test/cperrors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AFTER A SERVICE GOES LIVE the control plane sends one request to its address through the edge and records what
// answered (aetherfy-control-plane shared/reachability_probe.py). `afy deploy` waits for that result and says it after
// the URL. Each test serves the deployment's reads in turn: the first read is the release going live with its check
// pending, the next ones are what the check recorded.

const reachURL = "https://reach-k3m7x2.aetherfy.dev"

func reachabilityServer(t *testing.T, reads ...string) (*api.Client, func() int) {
	t.Helper()
	var mu sync.Mutex
	served := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/deployments/d-4":
			mu.Lock()
			i := served
			if i >= len(reads) {
				i = len(reads) - 1
			}
			served++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"d-4","version":4,"state":"active","reachability":` + reads[i] + `}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/agents/"):
			_, _ = w.Write([]byte(`{"id":"a-1","name":"reach","url":"` + reachURL + `"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return api.NewClientWithURL(srv.URL, "afy_test_key"), func() int { mu.Lock(); defer mu.Unlock(); return served }
}

const pendingCheck = `{"state":"pending","code":null,"status":null,"checked_at":null}`

func watchFor(t *testing.T, client *api.Client) (string, error) {
	var err error
	out := captureStdout(t, func() { err = watchDeployment(client, "a-1", "d-4", fastPoll, time.Minute) })
	return out, err
}

func TestTheWatchWaitsForTheCheckAndSaysTheAddressAnswered(t *testing.T) {
	client, served := reachabilityServer(t, pendingCheck, pendingCheck,
		`{"state":"reachable","code":null,"status":200,"checked_at":"2026-12-25T12:00:00Z"}`)
	out, err := watchFor(t, client)
	require.NoError(t, err)
	assert.Contains(t, out, "Reachable at "+reachURL)
	assert.GreaterOrEqual(t, served(), 3, "the watch did not wait for the check's result")
}

func TestAnAddressThatDidNotAnswerIsSaidWithItsCodeAndTheDeployStillSucceeds(t *testing.T) {
	client, _ := reachabilityServer(t, pendingCheck,
		`{"state":"unreachable","code":"AGENT_NOT_REACHABLE","status":404,"checked_at":"2026-12-25T12:00:00Z"}`)
	out, err := watchFor(t, client)
	require.NoError(t, err, "the check is an observation: a live release is a deploy that succeeded")
	assert.Contains(t, out, "Not reachable from Aetherfy's check: AGENT_NOT_REACHABLE (404).")
}

func TestNoAnswerAtAllIsSaidAsNoAnswer(t *testing.T) {
	client, _ := reachabilityServer(t,
		`{"state":"unreachable","code":null,"status":null,"checked_at":"2026-12-25T12:00:00Z"}`)
	out, err := watchFor(t, client)
	require.NoError(t, err)
	assert.Contains(t, out, "Not reachable from Aetherfy's check: no answer within 10s.")
}

func TestACheckThatNeverReportedIsSaidSo(t *testing.T) {
	client, _ := reachabilityServer(t, pendingCheck, `{"state":"not_reported","code":null,"status":null,"checked_at":null}`)
	out, err := watchFor(t, client)
	require.NoError(t, err)
	assert.Contains(t, out, "did not report")
}

func TestAReleaseWithNoCheckSaysNothingAndIsNotReadAgain(t *testing.T) {
	client, served := reachabilityServer(t, `null`)
	out, err := watchFor(t, client)
	require.NoError(t, err)
	assert.NotContains(t, out, "Reachable")
	assert.NotContains(t, out, "check")
	assert.Equal(t, 1, served(), "a release with no check was read again")
}

// CONTROL: without the wait, the watch ends on the release's first live read, whose check is still pending, so the first
// test's assertion goes red.
func TestControlAWatchThatDoesNotWaitMissesTheResult(t *testing.T) {
	real := reachabilityWaiter
	reachabilityWaiter = func(_ *api.Client, d *api.Deployment, _ time.Duration) *api.Deployment { return d }
	t.Cleanup(func() { reachabilityWaiter = real })
	client, _ := reachabilityServer(t, pendingCheck,
		`{"state":"reachable","code":null,"status":200,"checked_at":"2026-12-25T12:00:00Z"}`)
	out, err := watchFor(t, client)
	require.NoError(t, err)
	assert.NotContains(t, out, "Reachable at "+reachURL)
}

// THE WAIT COVERS THE CHECK. Each part of it is the control plane's own number; live against the sibling checkout:
// skipped where there is none, FAILED where cperrors.RequireEnv says there must be (the e2e nightly).
func TestTheReachabilityWaitCoversTheControlPlanesCheck(t *testing.T) {
	cpRoot := cperrors.Root("..")
	if !cperrors.RootExists(cpRoot) {
		cperrors.SkipUnlessRequired(t, "SKIPPED: no control-plane checkout at %s (set %s to point elsewhere)",
			cpRoot, cperrors.RootEnv)
	}
	attempts, err := cpbudgets.ReadCount(cpRoot, cpbudgets.ReachabilityAttempts)
	require.NoError(t, err)
	timeout, err := cpbudgets.Read(cpRoot, cpbudgets.ReachabilityTimeout)
	require.NoError(t, err)
	capped, err := cpbudgets.Read(cpRoot, cpbudgets.ReachabilityRetryAfterCap)
	require.NoError(t, err)
	assert.Equal(t, attempts, cpReachabilityProbeAttempts)
	assert.Equal(t, timeout, cpReachabilityProbeTimeout)
	assert.Equal(t, capped, cpReachabilityRetryAfterCap)
	assert.Equal(t, time.Duration(attempts)*timeout+time.Duration(attempts-1)*capped, reachabilityWait)
}
