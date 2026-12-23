package api

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// AnyWorker is the one spelling of "any of my agents" in allowed_workers
// (control plane shared/spawn_workers.py). It stands alone in the list: an
// empty list allows no spawns, and "*" never appears beside a name.
const AnyWorker = "*"

// SpawnableBy returns the names of SERVICE agents whose allowed_workers
// list includes jobName, or is ["*"] — i.e. the services that could spawn
// this JOB. Computed client-side from a previously-fetched agent list (no
// extra API call, no new endpoint).
func SpawnableBy(jobName string, agents []Agent) []string {
	var out []string
	for i := range agents {
		a := &agents[i]
		if !strings.EqualFold(a.AgentType, "service") {
			continue
		}
		for _, w := range a.AllowedWorkers {
			if w == jobName || w == AnyWorker {
				out = append(out, a.Name)
				break
			}
		}
	}
	return out
}

// ListAgents returns all agents for the authenticated user
func (c *Client) ListAgents() ([]Agent, error) {
	var agents []Agent
	err := c.Get("/agents", &agents)
	if err != nil {
		return nil, err
	}
	return agents, nil
}

// GetAgent returns a single agent by ID or name
func (c *Client) GetAgent(idOrName string) (*Agent, error) {
	var agent Agent
	err := c.Get("/agents/"+idOrName, &agent)
	if err != nil {
		return nil, err
	}
	return &agent, nil
}

// GetAgentYAML returns the agent's current configuration serialized as
// aetherfy.yaml (the control-plane GET /agents/{name}/yaml endpoint). The
// serialization is owned server-side and shared with the dashboard "Download
// YAML" button — the CLI never re-implements it (§64 PR 3). Returns the raw
// YAML bytes.
func (c *Client) GetAgentYAML(idOrName string) ([]byte, error) {
	return c.GetRaw("/agents/" + idOrName + "/yaml")
}

// CreateAgent creates a new agent
func (c *Client) CreateAgent(req *AgentCreateRequest) (*Agent, error) {
	var agent Agent
	err := c.Post("/agents", req, &agent)
	if err != nil {
		return nil, err
	}
	return &agent, nil
}

// UpdateAgent updates an agent by ID or name
// MoveAgent moves an agent to another workspace (POST /agents/{agent}/move).
// The control plane redeploys it there, so the new workspace applies at once.
func (c *Client) MoveAgent(idOrName, workspace string) (*AgentMove, error) {
	var out AgentMove
	if err := c.Post("/agents/"+idOrName+"/move", &AgentMoveRequest{WorkspaceName: workspace}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpdateAgent(idOrName string, req *AgentUpdateRequest) (*Agent, error) {
	var agent Agent
	err := c.Patch("/agents/"+idOrName, req, &agent)
	if err != nil {
		return nil, err
	}
	return &agent, nil
}

// DeleteAgent deletes an agent by ID or name
func (c *Client) DeleteAgent(idOrName string) error {
	return c.Delete("/agents/" + idOrName)
}

// The control-plane codes the lifecycle retry reads. The control plane's
// registry holds the spellings; test/cp_error_codes_test.go holds this file to
// them.
const (
	codeOperationInProgress = "AGENT_OPERATION_IN_PROGRESS"
	codeResourceBusy        = "RESOURCE_BUSY"
	codeAgentNotPaused      = "AGENT_NOT_PAUSED"
	// CodeServiceUnavailable: the control plane could not do the request now,
	// and its Retry-After says when to ask again. Exported because the device
	// sign-in reads it too.
	CodeServiceUnavailable = "SERVICE_UNAVAILABLE"
)

// AgentStatusRunning is the control plane's AgentStatusEnum.RUNNING, the
// status a completed resume leaves.
const AgentStatusRunning = "running"

// Bounded retry for the agent lifecycle verbs on the control-plane's explicit
// "nothing ran, ask again" answers. Delays double from 2s (2+4+8+16 = 30s
// across 5 attempts), matching the envelope the server's own messages suggest
// ("Retry in a few seconds"), unless the answer's Retry-After governs (the
// start-only codes below).
const (
	lifecycleRetryAttempts = 5
	lifecycleRetryBaseWait = 2 * time.Second
	// lifecycleMaxRetryAfter is the longest Retry-After the retry honours: the
	// longest wait of the doubling schedule (16s), so no wait of a lifecycle
	// verb is longer than the one the contended codes already take. A larger
	// Retry-After waits this long.
	lifecycleMaxRetryAfter = lifecycleRetryBaseWait << (lifecycleRetryAttempts - 2)
)

// lifecycleSleep is the retry's wait. A var only so a test can record the waits
// it is asked for instead of sleeping them.
var lifecycleSleep = time.Sleep

// lifecycleCodes is a set of control-plane codes per HTTP status.
type lifecycleCodes map[int]map[string]bool

func (s lifecycleCodes) has(e *APIError) bool {
	return s[e.StatusCode][e.Code]
}

// contendedLifecycleCodes are the control-plane responses that mean a worker
// held the agent row or no database slot was free, and OUR REQUEST NEVER
// EXECUTED — so re-sending cannot double-apply anything. Every lifecycle verb
// retries them.
//
//	409 AGENT_OPERATION_IN_PROGRESS — the lifecycle handler's bounded 3s
//	    agent-row wait expired (api/routes/agents.py _lock_agent_row_or_409).
//	503 RESOURCE_BUSY — the request's first unit found no database slot free
//	    within the slot wait, so nothing ran (shared/error_codes.py, REVIEW_FAQ
//	    §97). The control plane answers it for that refusal and nothing else.
//
// Deliberately NOT retried here: every other 409 (AGENT_ALREADY_PAUSED,
// AGENT_NOT_PAUSED, AGENT_ALREADY_ARCHIVED, AGENT_HAS_PENDING_DEPLOYMENTS) is a
// contract answer about state, and any other 5xx may have half-applied,
// 503 REQUEST_TIMED_OUT and SERVICE_UNAVAILABLE included: they can come
// partway through the request, after earlier work committed. The one
// exception is the start's (startOnlyRetryCodes).
var contendedLifecycleCodes = lifecycleCodes{
	409: {codeOperationInProgress: true},
	503: {codeResourceBusy: true},
}

// startOnlyRetryCodes are retried by the resume alone, waiting the answer's
// Retry-After.
//
//	503 SERVICE_UNAVAILABLE — the resume could not be made to take effect at
//	    the agent's address, so nothing was started and the agent is still
//	    paused; or the control plane could not reach its database.
//
// A start may be re-sent even after a SERVICE_UNAVAILABLE that came partway,
// because a start cannot apply twice: a re-sent start meets an agent that is
// either still paused (it starts it), claimed by the first (409
// AGENT_OPERATION_IN_PROGRESS, retried), or running (409 AGENT_NOT_PAUSED,
// read as the resume done: resumeCompleted). Stop, archive and restore have no
// such answer, so they keep failing fast on it.
var startOnlyRetryCodes = lifecycleCodes{
	503: {CodeServiceUnavailable: true},
}

// lifecycleRetry is what one verb adds to the retry every verb has.
type lifecycleRetry struct {
	// also are the codes this verb retries besides contendedLifecycleCodes,
	// each waiting the answer's Retry-After (the doubling wait when it has none).
	also lifecycleCodes
	// doneOnRetry reports, for an answer to a RE-SENT request, that the
	// request's effect is already in place: the call then succeeds. Never
	// consulted on the first attempt, where the same answer is a refusal.
	doneOnRetry func(*APIError) bool
	// onWait, when set, is told before each wait: the attempt that follows it,
	// of how many, and how long it waits.
	onWait func(StartWait)
}

// postLifecycle issues an agent-lifecycle POST (stop/start/archive/restore)
// with a bounded retry on server-declared "nothing ran" answers.
//
// Retrying is safe precisely BECAUSE it is keyed on codes: the contended ones
// are raised before the handler does any work (a bounded agent-row wait, the
// first unit's slot wait), so they mean "not started", never "half-done", and
// a verb's own codes (retry.also) are added only where a re-sent request
// cannot apply twice. Everything else fails fast on the first attempt.
//
// This is the deliberate, response-code-aware retry that the transport-level
// policy in client.go points at: a mutating verb earns a retry at its own call
// site, where idempotency is known — not blindly, in the HTTP layer.
func (c *Client) postLifecycle(path string, result interface{}, retry lifecycleRetry) error {
	for attempt := 1; ; attempt++ {
		err := c.Post(path, nil, result)
		apiErr, ok := err.(*APIError)
		if !ok {
			return err // nil, or no answer from the server
		}
		if attempt > 1 && retry.doneOnRetry != nil && retry.doneOnRetry(apiErr) {
			return nil
		}
		own := retry.also.has(apiErr)
		if !(own || contendedLifecycleCodes.has(apiErr)) || attempt == lifecycleRetryAttempts {
			return err
		}
		wait := lifecycleRetryBaseWait << (attempt - 1)
		if own && apiErr.RetryAfter > 0 {
			wait = min(apiErr.RetryAfter, lifecycleMaxRetryAfter)
		}
		if retry.onWait != nil {
			retry.onWait(StartWait{Attempt: attempt + 1, Of: lifecycleRetryAttempts, Wait: wait})
		}
		lifecycleSleep(wait)
	}
}

// StopAgent pauses an agent (user-invoked). The server flips Fly's auto-start
// off and stops every machine. Reversible via StartAgent.
func (c *Client) StopAgent(idOrName string) error {
	return c.postLifecycle(fmt.Sprintf("/agents/%s/stop", idOrName), nil, lifecycleRetry{})
}

// StartAgentResult is the control plane's answer to a resume.
//
// Readiness is what the agent's own /health said before the server answered:
// "serving", "starting", "load_failed" or "unconfirmed". It is nil for an agent
// that serves no requests, and for a control plane older than the field -- so a
// nil never means "serving".
//
// Resume is set when the control plane ACCEPTED the start rather than carrying
// it out in the request (status still "paused", nothing started yet): the
// agent's previous stop was still finishing, or its machine's host had no room
// (Resume.Cause "host_full"). The platform starts the agent itself.
// StopBoundSeconds is then the longest the stop can still take, and
// WaitBoundSeconds the longest until the agent runs or the start is given up
// -- the server's number, the only bound `afy start --wait` waits by. Nothing
// needs re-sending. Resume is nil on an ordinary start.
type StartAgentResult struct {
	Status           string       `json:"status"`
	AgentID          string       `json:"agent_id"`
	Readiness        *string      `json:"readiness"`
	Resume           *ResumeState `json:"resume"`
	StopBoundSeconds *int         `json:"stop_bound_seconds"`
	WaitBoundSeconds *int         `json:"wait_bound_seconds"`
}

// StartAgent resumes a paused agent. The call is short: a start the control
// plane cannot carry out in the request -- a stop still finishing, a full
// host -- is ACCEPTED (Resume), and `afy start --wait` follows the agent's
// status, so the client's own timeout applies.
//
// A start answered 503 SERVICE_UNAVAILABLE is sent again (startOnlyRetryCodes),
// and onWait, when given, is told before each wait of the retry so the command
// can say why it pauses. When a re-sent start finds the agent running, the
// resume is done: the result then says running, with no readiness, because no
// answer said what the agent's code was doing.
func (c *Client) StartAgent(idOrName string, onWait func(StartWait)) (*StartAgentResult, error) {
	var result StartAgentResult
	retry := lifecycleRetry{
		also:   startOnlyRetryCodes,
		onWait: onWait,
		doneOnRetry: func(e *APIError) bool {
			if !resumeCompleted(e) {
				return false
			}
			result = StartAgentResult{Status: AgentStatusRunning}
			return true
		},
	}
	if err := c.postLifecycle(fmt.Sprintf("/agents/%s/start", idOrName), &result, retry); err != nil {
		return nil, err
	}
	return &result, nil
}

// StartWait is one wait of the start's retry: the attempt that follows it, of
// how many attempts in all, and how long it waits first.
type StartWait struct {
	Attempt int
	Of      int
	Wait    time.Duration
}

// resumeCompleted reports whether a start's refusal says the agent is running:
// 409 AGENT_NOT_PAUSED with current_state running. The same code answers an
// archiving, archived or usage-paused agent, with that current_state, and
// those are refusals whatever the attempt.
func resumeCompleted(e *APIError) bool {
	return e.StatusCode == 409 && e.Code == codeAgentNotPaused && e.CurrentState == AgentStatusRunning
}

// ArchiveAgent archives an agent: the server destroys its Fly app (freeing the
// plan quota slot) while preserving all config and the S3 code bundle.
// Reversible via RestoreAgent. Returns 202 on success.
func (c *Client) ArchiveAgent(idOrName string) error {
	return c.postLifecycle(fmt.Sprintf("/agents/%s/archive", idOrName), nil, lifecycleRetry{})
}

// RestoreAgent re-provisions an archived agent from its preserved code bundle.
// Quota is re-checked server-side (may 403 PLAN_LIMIT_EXCEEDED). Returns 202 on
// success; the deploy then runs asynchronously.
func (c *Client) RestoreAgent(idOrName string) error {
	return c.postLifecycle(fmt.Sprintf("/agents/%s/restore", idOrName), nil, lifecycleRetry{})
}

// GetAgentStatus returns detailed status for an agent
func (c *Client) GetAgentStatus(idOrName string) (*Agent, error) {
	return c.GetAgent(idOrName)
}

// SpawnAgent spawns a JOB agent from a SERVICE agent
func (c *Client) SpawnAgent(agentID string, req *SpawnRequest) (*SpawnResponse, error) {
	var resp SpawnResponse
	err := c.Post(fmt.Sprintf("/agents/%s/spawn", agentID), req, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// RunAgent triggers a manual "run now" of a deployed agent (POST
// /agents/{id}/run). The run is a ROOT run: no parent, trigger_source=manual.
// payload is optional (nil omits the body field). Errors carry the CP-4 code
// taxonomy — AGENT_NOT_DEPLOYED (422),
// AGENT_RUN_INELIGIBLE_STATE / AGENT_OPERATION_IN_PROGRESS (409),
// AGENT_RUN_LINE_FULL (429, the account's line of waiting runs is full)
// and the billing-gate 403s — for callers to switch on.
func (c *Client) RunAgent(idOrName string, payload map[string]interface{}) (*RunAgentResponse, error) {
	var resp RunAgentResponse
	err := c.Post(fmt.Sprintf("/agents/%s/run", idOrName), &RunAgentRequest{Payload: payload}, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// ListAgentRuns returns the run history (GET /agents/{id}/runs): every run the agent
// executed, whatever started it (cron, manual, or spawned by another agent, which the row
// names). Empty query returns the server defaults (all three triggers, newest first).
func (c *Client) ListAgentRuns(idOrName string, q RunsQuery) ([]AgentRun, error) {
	path := fmt.Sprintf("/agents/%s/runs", idOrName)
	params := url.Values{}
	if q.TriggerSource != "" {
		params.Set("trigger_source", q.TriggerSource)
	}
	if q.Limit > 0 {
		params.Set("limit", fmt.Sprintf("%d", q.Limit))
	}
	if q.Before != "" {
		params.Set("before", q.Before)
	}
	if encoded := params.Encode(); encoded != "" {
		path = path + "?" + encoded
	}

	var runs []AgentRun
	if err := c.Get(path, &runs); err != nil {
		return nil, err
	}
	return runs, nil
}

// PauseSchedule pauses an agent's cron schedule (POST
// /agents/{id}/schedule/pause). Idempotent: Changed is false when it was
// already paused. 422 AGENT_SCHEDULE_NOT_SET when the agent has no schedule.
func (c *Client) PauseSchedule(idOrName string) (*ScheduleStateResponse, error) {
	var resp ScheduleStateResponse
	err := c.Post(fmt.Sprintf("/agents/%s/schedule/pause", idOrName), nil, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// ResumeSchedule resumes a paused cron schedule (POST
// /agents/{id}/schedule/resume). The server recomputes cron_next_run_at from
// now (skip-to-future; elapsed occurrences are never backfired). Idempotent:
// Changed is false when it was already live.
func (c *Client) ResumeSchedule(idOrName string) (*ScheduleStateResponse, error) {
	var resp ScheduleStateResponse
	err := c.Post(fmt.Sprintf("/agents/%s/schedule/resume", idOrName), nil, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}
