package api

import (
	"time"
)

// Agent represents an agent in the system
type Agent struct {
	ID            string `json:"id"`
	UserID        string `json:"user_id"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	Status        string `json:"status"`
	AgentType     string `json:"agent_type"`
	Runtime       string `json:"runtime,omitempty"`
	WorkspaceID   string `json:"workspace_id,omitempty"`
	WorkspaceName string `json:"workspace_name,omitempty"`
	SpawnEnabled  bool   `json:"spawn_enabled"`
	// TWO FIELDS, TWO QUESTIONS (server AgentResponse).
	//
	// Deployed — does this agent hold a live app? True for a scheduled task,
	// which deploys and serves nothing. This is what "is it up" gates on.
	//
	// URL — where to send a request. Empty for a scheduled task, and empty for
	// every agent until the edge serving *.aetherfy.dev is live. The SERVER
	// decides; the CLI prints what it is given and adds no rule of its own,
	// because a second copy of "does this agent have an endpoint" is a second
	// answer waiting to disagree.
	//
	// Both replaced `fly_app_name`, which clients used to build
	// `<app>.<provider>` from — a vendor's namespace in a customer contract,
	// carrying a fragment of the owner's account id.
	Deployed bool   `json:"deployed"`
	URL      string `json:"url,omitempty"`
	// Resume: a start asked for while the agent's previous stop was still
	// finishing (server AgentResponse.resume) -- pending, queued, or dropped
	// with a reason. nil when there is none. No omitempty: `--json` readers
	// see an explicit null.
	Resume *ResumeState `json:"resume"`
	// MachinesRecreated: how many of the agent's machines its latest start
	// replaced with new ones from its current release, because their host
	// had no room to resume them -- a cold start rather than a resume (server
	// AgentResponse.machines_recreated). 0 when that start recreated none, or
	// when the agent's latest lifecycle step was not a start.
	MachinesRecreated int `json:"machines_recreated"`
	// AllowedWorkers pulls through from the server's AgentResponse: the agent
	// names this agent may spawn. There is no parent field: who spawned a run
	// is recorded on the run, never on the agent.
	AllowedWorkers []string  `json:"allowed_workers,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	// Derived resource health from the server's AgentResponse (control-plane
	// REVIEW_FAQ §63) — computed from the agent's CURRENT deployment, not a
	// stored status. IsDegraded = a partial multi-region deploy still
	// converging; DegradedReason is a human summary. Surfaced on
	// `afy list` / `afy status`. No omitempty on IsDegraded:
	// health must serialize explicitly so `--json` health-check scripts can
	// read it. (No is_serving — agent.Status answers "is it up"; the server
	// keeps is_serving on the deployment, where it's well-defined.)
	IsDegraded     bool   `json:"is_degraded"`
	RegionsTotal   int    `json:"regions_total"`
	RegionsReady   int    `json:"regions_ready"`
	DegradedReason string `json:"degraded_reason,omitempty"`
	// Warnings: what the server says to know about this agent today (server AgentResponse.warnings), empty
	// when there is nothing. Today the only one is RUNTIME_DEPRECATED. No omitempty: `--json` says []
	// rather than dropping the key.
	Warnings []Warning `json:"warnings"`
	// WHY THE AGENT IS NOT WHERE ITS OWNER ASKED, when nothing else on the
	// record says: `failed` because the compute plane lost its app or image,
	// or still `archived` because a restore was refused (the plan's agent
	// limit, a payment issue, code that can no longer be used, ...). Read it on
	// ANY status. The server sets the two together: the CODE is the contract a
	// script branches on, the MESSAGE is the platform's own prose and may be
	// reworded between releases. That is why the terminal prints the message
	// rather than a sentence of the CLI's own — one wording, composed where the
	// state is.
	FailureCode    string `json:"failure_code,omitempty"`
	FailureMessage string `json:"failure_message,omitempty"`
	// The agent's actual region footprint, from the server's AgentResponse
	// `regions` (the full target list) and `pending_regions` (the subset still
	// converging). This replaces a singular `Region` field that the server has
	// never sent: it unmarshalled to "" and printed as a permanently blank
	// REGION column on `afy list` and a blank `Region:` on status.
	// Declaring a field the API does not send is how that survived — it fails
	// as an empty value, never as an error.
	Regions        []string `json:"regions,omitempty"`
	PendingRegions []string `json:"pending_regions,omitempty"`
	// The agent's GitHub link, carried on the agent itself (server
	// AgentResponse.github — the same object GET /agents/{id}/github serves on
	// its own), so `afy status` has it from the one agent read. Every agent
	// answer carries it (`linked: false` when there is no link), so it is a
	// value, and nothing inside it takes omitempty: `--json` prints the object
	// the server sent.
	GitHub GitHubLinkStatus `json:"github"`
	// Cron scheduling (CP-4). Carried on the agent list + detail responses.
	// CronSchedule is the 5-field UTC expression (empty = no schedule); the
	// rest is scheduler-written fire-time telemetry feeding the CLI badges.
	// CronLastStatus is one of 'fired'|'skipped'|'missed'; CronLastReason is
	// the reason/error code when a fire did not happen.
	CronSchedule   string     `json:"cron_schedule,omitempty"`
	CronNextRunAt  *time.Time `json:"cron_next_run_at,omitempty"`
	CronPaused     bool       `json:"cron_paused,omitempty"`
	CronLastRunAt  *time.Time `json:"cron_last_run_at,omitempty"`
	CronLastStatus string     `json:"cron_last_status,omitempty"`
	CronLastReason string     `json:"cron_last_reason,omitempty"`
	// CronDeadlineMinutes is the schedule's deadline_minutes (server
	// AgentResponse.cron_deadline_minutes): how long after its time a scheduled
	// run may still start before the schedule gives it up. null when the
	// schedule sets none. No omitempty: `--json` says null rather than dropping
	// the key, as Resume does.
	CronDeadlineMinutes *int `json:"cron_deadline_minutes"`
	// The agent's most recent run, whatever started it, as `afy runs` lists it:
	// what the RUN did, where CronLastStatus is what the schedule did. Nil when
	// the agent has never run.
	LastRun *LastRun `json:"last_run,omitempty"`
}

// LastRun is AgentResponse.last_run: the outcome of an agent's most recent run.
type LastRun struct {
	ID            string    `json:"id"`
	TriggerSource string    `json:"trigger_source"`
	State         string    `json:"state"`
	CreatedAt     time.Time `json:"created_at"`
	ErrorMessage  string    `json:"error_message,omitempty"`
	// Why a failed run failed, as the server's code (its failure_code); empty on any other run.
	FailureCode    string `json:"failure_code,omitempty"`
	ReleaseVersion *int   `json:"release_version"`
	// The retry the platform is making of this run's attempt, null when none. No omitempty: `--json` says null
	// rather than dropping the key, as ReleaseVersion does.
	Retry *RetryState `json:"retry"`
}

// RetryState is the read-time `retry` of a deployment or a run: while the platform retries an attempt that met a
// temporary unavailability of its own (a rate limit, a full host, a machine ceiling, an unreachable compute
// plane), the attempt it will make next and when. The record carries null whenever nothing is being retried.
// Code is the server's reason, carried on as sent (`--json` shows it): the CLI says the same line for every
// code and branches on none.
type RetryState struct {
	Code string `json:"code"`
	// The number of the attempt that will be made next, from 2 to MaxAttempts.
	Attempt     int `json:"attempt"`
	MaxAttempts int `json:"max_attempts"`
	// When that attempt is due (the server sends ISO 8601, UTC).
	NextAttemptAt time.Time `json:"next_attempt_at"`
}

// Reachability is what the platform's one request to a service's address answered after its release went live (server
// DeploymentReachability). State is pending, reachable, unreachable, not_applicable or not_reported; Code and Status say
// what answered when the address did not serve (both nil when nothing answered at all). No omitempty: `--json` says null.
type Reachability struct {
	State     string     `json:"state"`
	Code      *string    `json:"code"`
	Status    *int       `json:"status"`
	CheckedAt *time.Time `json:"checked_at"`
}

// AgentCreateRequest is the request body for creating an agent
type AgentCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// The workspace the agent lives in, by id (the control plane takes
	// exactly one of workspace_id or workspace_name, and refuses a create
	// without one). How the agent runs is aetherfy.yaml's, set by a deploy.
	WorkspaceID string `json:"workspace_id"`
}

// AgentUpdateRequest is the request body for updating an agent
type AgentUpdateRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

// AgentMoveRequest is the body of POST /agents/{agent}/move: the workspace the
// agent moves to, by name (a person types names). The control plane takes
// exactly one of workspace_name or workspace_id.
type AgentMoveRequest struct {
	WorkspaceName string `json:"workspace_name"`
}

// AgentMove is POST /agents/{agent}/move's answer. A move REDEPLOYS the agent:
// Deployment is that redeploy, nil when nothing was serving. Changed is false
// when the agent already lived in the workspace.
type AgentMove struct {
	AgentID           string       `json:"agent_id"`
	Agent             string       `json:"agent"`
	Workspace         WorkspaceRef `json:"workspace"`
	PreviousWorkspace WorkspaceRef `json:"previous_workspace"`
	NoOp              bool         `json:"no_op"`
	Redeployed        bool         `json:"redeployed"`
	Deployment        *Deployment  `json:"deployment"`
}

// Deployment represents a deployment
type Deployment struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	Version int    `json:"version"`
	// On a run, the release it executed; Version is the run's own place in the
	// sequence. Nil on a release. No omitempty: `--json` says null rather than
	// dropping the key, as AgentRun.ReleaseVersion does.
	ReleaseVersion *int     `json:"release_version"`
	Status         string   `json:"state"`
	Regions        []string `json:"regions,omitempty"`
	ErrorMessage   string   `json:"error_message,omitempty"`
	// Why a failed deployment failed, as the server's code (its failure_code), beside ErrorMessage, its
	// sentence: the contract a script switches on. Empty on a deployment that did not fail, and on one that
	// failed before the server recorded codes.
	FailureCode string `json:"failure_code,omitempty"`
	// The retry the platform is making of this deployment's attempt, null when none (see RetryState). No
	// omitempty: `--json` says null rather than dropping the key, as ReleaseVersion does.
	Retry *RetryState `json:"retry"`
	// WHICH BUILD STEP FAILED, and what it printed. ErrorMessage above is the
	// server's mapped headline; one sentence covers a pip resolution failure, a
	// missing lockfile and a step that ran out of memory, so on its own it
	// cannot tell a customer whether the problem was even theirs. Empty unless
	// the deployment failed in the build stage.
	BuildFailureDetail string `json:"build_failure_detail,omitempty"`
	// THE REACHABILITY CHECK of a service's release (server DeploymentResponse.reachability): null on a run, on a release
	// not yet live and on one from before the check. No omitempty: `--json` says null.
	Reachability *Reachability `json:"reachability"`
	CreatedAt    time.Time     `json:"created_at"`
	DeployedAt   *time.Time    `json:"deployed_at,omitempty"`
	// Set by the cancel route. For QUEUED the route returns state="failed"
	// and CancellationRequested=true (synchronous path). For
	// BUILDING/DEPLOYING the route returns the current in-flight state
	// with CancellationRequested=true — the worker will transition state
	// to failed at its next checkpoint. The CLI uses this to disambiguate
	// "cancelled" from "cancellation requested, worker cleaning up".
	CancellationRequested bool   `json:"cancellation_requested,omitempty"`
	CancellationReason    string `json:"cancellation_reason,omitempty"`
	// A RUN waiting in the account's line (state "waiting"): Position is its
	// 1-based place, 1 being next, and nil once it is not waiting. AdmittedAt is
	// when the line let it start. Both only ever describe a run, so a release
	// leaves them out (omitempty), as it leaves out ReleaseVersion's value.
	Position   *int       `json:"position,omitempty"`
	AdmittedAt *time.Time `json:"admitted_at,omitempty"`
	// Partial-deploy contract (server DeploymentResponse; REVIEW_FAQ §63). A
	// degraded deployment stays state=ACTIVE and converges in the background;
	// RegionsReady/RegionsTotal is the N/M progress. No omitempty on IsDegraded:
	// it must serialize explicitly for `--json` scripting. (is_serving exists
	// on the API but isn't modeled here — the State field already conveys
	// active; we only surface the degraded delta.)
	IsDegraded              bool   `json:"is_degraded"`
	RegionsTotal            int    `json:"regions_total"`
	RegionsReady            int    `json:"regions_ready"`
	PendingRegionAlertStage string `json:"pending_region_alert_stage,omitempty"`
	// Whether this version can be rebuilt from its stored source archive
	// (server Deployment.can_redeploy). Server-derived: the source is an
	// internal S3 URI the API never returns, and the archive is deleted when a
	// build fails and reaped past the 10 most recent successful deployments — so
	// this cannot be inferred from State. No omitempty: `false` must serialize
	// explicitly for `--json` scripting, same reason as IsDegraded.
	CanRedeploy bool `json:"can_redeploy"`
	// Whether `afy rollback` can target this version (server
	// Deployment.can_rollback): its image or its stored code archive still
	// exists. Server-derived for the same reason as CanRedeploy; no omitempty.
	CanRollback bool `json:"can_rollback"`
	// Warnings: what the server says to know about this release (server DeploymentResponse.warnings), empty
	// when there is nothing. A release read inside another answer (a move's redeploy) carries them too.
	Warnings []Warning `json:"warnings"`
	// The release's or run's attempt number (server DeploymentResponse.attempt): which try of the deployment this
	// is, 1 on the first. No omitempty: `--json` says the number, as IsDegraded says its value.
	Attempt int `json:"attempt"`
	// Messages sent to this run's mailbox that its code has not yet read (server DeploymentResponse.messages_unacked;
	// `afy messages list` reads the mailbox itself). No omitempty, for the reason Attempt has none.
	MessagesUnacked int `json:"messages_unacked"`
	// The run that spawned this deployment, by id; null on one that no run spawned. No omitempty: `--json` says
	// null rather than dropping the key, as ReleaseVersion does.
	SpawnedByDeploymentID *string `json:"spawned_by_deployment_id"`
	// Whether the run stored a result, why it was refused (null when it was not), and how many runs it spawned
	// (server DeploymentResponse). No omitempty: `afy cancel --run --json` prints a run as `afy runs --json` does
	// (AgentRun carries the same three), so the two views of one run agree.
	HasResult    bool    `json:"has_result"`
	ResultError  *string `json:"result_error"`
	SpawnedCount int     `json:"spawned_count"`
}

// DeployRequest is the request body for deploying
type DeployRequest struct {
	AgentID string `json:"agent_id"`
	Region  string `json:"region,omitempty"`
}

// DeployResponse is the response from a deploy request (maps to DeploymentResponse on the server).
type DeployResponse struct {
	DeploymentID  string `json:"id"`
	AgentID       string `json:"agent_id"`
	Version       int    `json:"version"`
	Status        string `json:"state"`
	QueuePosition *int   `json:"queue_position,omitempty"`
	// Warnings: what the server says to know about this release (server DeploymentResponse.warnings).
	// The request succeeded; the CLI prints each message (printWarnings) and `--json` carries them.
	Warnings []Warning `json:"warnings"`
	// Reachability: the platform's check of the address once the release is live (server DeploymentResponse.reachability).
	// A 202 answers before the release is live, so it reads null or pending here; `afy deploy` re-reads the deployment for it.
	Reachability *Reachability `json:"reachability"`
}

// Warning is one entry of `warnings` on an agent or a release (server AgentWarning). It is never an
// error. Message is the server's own sentence, with the dates and what to move to; the CLI prints it as
// sent and decides nothing from the other fields.
type Warning struct {
	Code          string  `json:"code"`
	Message       string  `json:"message"`
	Runtime       string  `json:"runtime,omitempty"`
	DeploysStopOn string  `json:"deploys_stop_on,omitempty"`
	Replacement   *string `json:"replacement"`
}

// RollbackResponse is the response from a rollback request (same shape as DeploymentResponse).
type RollbackResponse struct {
	ID           string    `json:"id"`
	AgentID      string    `json:"agent_id"`
	Version      int       `json:"version"`
	State        string    `json:"state"`
	ErrorMessage string    `json:"error_message,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	// Set when the target's image was gone and the version was rebuilt from its
	// stored source instead of re-deployed exactly. The server's own wording.
	RollbackNotice string `json:"rollback_notice,omitempty"`
	// Warnings: what the server says to know about this release (server DeploymentResponse.warnings).
	Warnings []Warning `json:"warnings"`
	// Reachability: the platform's check of the address once the release is live (server DeploymentResponse.reachability).
	Reachability *Reachability `json:"reachability"`
}

// Secret represents a secret (without the value)
type Secret struct {
	Key       string    `json:"key"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SecretSetRequest is the request body for setting a secret
type SecretSetRequest struct {
	AgentID string `json:"agent_id"`
	Key     string `json:"key"`
	Value   string `json:"value"`
}

// SpawnRequest is the request body for spawning a JOB agent
type SpawnRequest struct {
	ChildAgentID string                 `json:"child_agent_id"`
	Payload      map[string]interface{} `json:"payload,omitempty"`
}

// SpawnResponse is the 202 body of a spawn request, as the server sends it:
// SpawnID is the id of the RUN the spawn created (the id `afy runs <child>`
// lists), JobID the job that starts it (null while the run waits for a slot),
// Status "queued" (it is starting) or "waiting" (the account's runs in flight
// are at their limit, so it is in the line), and Position its 1-based place in
// that line (null unless it waits). This type used to decode deployment_id,
// machine_id and message, which the server does not send, so `afy spawn` printed
// an empty run id. No omitempty on the nullable two: `--json` says null.
type SpawnResponse struct {
	SpawnID        string  `json:"spawn_id"`
	JobID          *string `json:"job_id"`
	ChildAgentID   string  `json:"child_agent_id"`
	Workspace      string  `json:"workspace"`
	Region         string  `json:"region"`
	Status         string  `json:"status"`
	Position       *int    `json:"position"`
	EstimatedStart string  `json:"estimated_start"`
}

// RunAgentRequest is the optional body for POST /agents/{id}/run. Payload is
// passed to the ephemeral run the same way spawn's payload is (omitted when
// nil). Manual runs carry no client_operation_key — they are intentional
// repeats — mirroring spawn's request contract.
type RunAgentRequest struct {
	Payload map[string]interface{} `json:"payload,omitempty"`
}

// RunAgentResponse is the 202 body from POST /agents/{id}/run — the ephemeral
// (root) run's deployment id, version, and what became of it: Status is
// "queued" (it starts now) or "waiting" (the account's runs in flight are at
// their limit, so it is in the line), Position its 1-based place in that line
// (null unless it waits), and JobID the job that starts it (null while it waits:
// a waiting run has no job yet). No omitempty on the nullable two: `--json`
// says null rather than dropping the key.
type RunAgentResponse struct {
	DeploymentID string  `json:"deployment_id"`
	Version      int     `json:"version"`
	JobID        *string `json:"job_id"`
	Status       string  `json:"status"`
	Position     *int    `json:"position"`
}

// RunCancelResponse is the 200 body from POST /deployments/{run}/cancel. Run is
// the run as it stands after the call. Outcome says what the call did:
// "cancelled" (it is cancelled now: it was waiting or had not started),
// "stopping" (it was running and is being stopped; it ends cancelled), or
// "already_finished" (it had ended before, which is not an error). Message is
// the server's sentence for the outcome. CancelledCount is how many runs this
// call cancelled, the cascade included (the contract's words).
type RunCancelResponse struct {
	Run            Deployment `json:"run"`
	Outcome        string     `json:"outcome"`
	Message        string     `json:"message"`
	CancelledCount int        `json:"cancelled_count"`
}

// AgentRun is one row from GET /agents/{id}/runs — the cron/manual run history.
// State includes the terminal COMPLETED / FAILED outcomes (real results, not
// just "started"). DurationSeconds is computed by the server: for a task run,
// machine stopped minus started; for a service run, which holds no machine of
// its own and so has no machine timestamps, outcome reported minus dispatch
// accepted. Nil until both bounds exist.
type AgentRun struct {
	ID            string    `json:"id"`
	TriggerSource string    `json:"trigger_source"`
	State         string    `json:"state"`
	CreatedAt     time.Time `json:"created_at"`
	ErrorMessage  string    `json:"error_message,omitempty"`
	// The release the run executed. No omitempty: `afy runs --json` says
	// null for a run the server recorded none for, rather than dropping the key.
	ReleaseVersion   *int       `json:"release_version"`
	MachineStartedAt *time.Time `json:"machine_started_at,omitempty"`
	MachineStoppedAt *time.Time `json:"machine_stopped_at,omitempty"`
	DurationSeconds  *float64   `json:"duration_seconds,omitempty"`
	// The agent that spawned this run, on a spawned run (trigger_source "spawn"); null on a
	// scheduled or manual one. No omitempty, for the reason ReleaseVersion has none.
	SpawnedBy *RunSpawnedBy `json:"spawned_by"`
	// A run waiting in the account's line (state "waiting"): its 1-based place, 1
	// being next; null in every other state. And why a cancelled run was cancelled,
	// as the server's reason code; null on a run that was not. The sentence a person
	// reads is ErrorMessage. No omitempty on either, for the reason ReleaseVersion has none.
	Position           *int    `json:"position"`
	CancellationReason *string `json:"cancellation_reason"`
	// Why a failed run failed, as the server's code; null on a run that did not fail. No omitempty, for the reason
	// ReleaseVersion has none.
	FailureCode *string `json:"failure_code"`
	// The retry the platform is making of this run's attempt, null when none (see RetryState). No omitempty, for
	// the reason ReleaseVersion has none.
	Retry *RetryState `json:"retry"`
	// The opaque cursor of THIS row: the `before` of the request for the page after it, as the server sent it.
	Cursor string `json:"cursor"`
	// Whether the run recorded a result, and why it recorded an error instead, as the server says (null when it
	// recorded none). The result itself is read where the run is (GET /deployments/{run}); the row carries
	// only that there is one. No omitempty on either, for the reason ReleaseVersion has none.
	HasResult   bool    `json:"has_result"`
	ResultError *string `json:"result_error"`
	// How many runs this run spawned, and how many messages in its mailbox its code has not read (`afy messages
	// list` reads the mailbox). No omitempty, for the reason ReleaseVersion has none.
	SpawnedCount    int `json:"spawned_count"`
	MessagesUnacked int `json:"messages_unacked"`
}

// RunSpawnedBy names the agent that spawned a run. Name is null when that agent's row is gone.
type RunSpawnedBy struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
}

// RunsQuery bundles the GET /agents/{id}/runs query parameters. TriggerSource
// narrows to 'cron', 'manual' or 'spawn' (empty = all three); Before is the opaque `cursor`
// of the last run of the previous page, sent as it was received.
type RunsQuery struct {
	TriggerSource string
	Limit         int
	Before        string
}

// ScheduleStateResponse is the body from POST /agents/{id}/schedule/pause and
// /schedule/resume. NoOp is true when the schedule was already in the
// requested pause state (the one spelling of "nothing changed").
type ScheduleStateResponse struct {
	CronPaused    bool       `json:"cron_paused"`
	CronNextRunAt *time.Time `json:"cron_next_run_at,omitempty"`
	NoOp          bool       `json:"no_op"`
}

// UserInfo represents the authenticated user
type UserInfo struct {
	UserID string `json:"user_id"`
	Email  string `json:"email"`
	Tier   string `json:"tier"`
}

// LogEntry represents a log line
type LogEntry struct {
	ID        int64     `json:"id,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	Stream    string    `json:"stream,omitempty"`
	Level     string    `json:"level,omitempty"`
	Message   string    `json:"message"`
}

// Workspace represents a workspace namespace for multi-agent coordination
type Workspace struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Regions     []string `json:"regions"`
	AgentCount  int      `json:"agent_count"`
	// AgentAccessLevel is the level the agents living here hold in it unless
	// an agent is set otherwise: read, read_write or full.
	AgentAccessLevel string    `json:"agent_access_level"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// WorkspaceCreateRequest is the request body for creating a workspace
type WorkspaceCreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Regions are the regions the workspace owns, 1..plan.max_regions, chosen
	// at create.
	Regions []string `json:"regions"`
}

// WorkspaceUpdateRequest is the request body for PATCH /workspaces/{name}: a
// new name, a new description, or both. A nil field is left out and left
// unchanged; a pointer to "" clears the description. Every internal reference
// to a workspace is by id, so a rename moves nothing and redeploys no agent.
type WorkspaceUpdateRequest struct {
	Name             *string `json:"name,omitempty"`
	Description      *string `json:"description,omitempty"`
	AgentAccessLevel *string `json:"agent_access_level,omitempty"`
}

// WorkspaceDeleteResponse is the response from deleting a workspace
type WorkspaceDeleteResponse struct {
	Status         string `json:"status"`
	SecretsDeleted int    `json:"secrets_deleted"`
}

// GitHubInstallation is one GitHub account this Aetherfy account can deploy
// from.
//
// AccountLogin is the account the App is installed ON — an organization, or a
// person — and is NOT necessarily the account the user signs in with. AccountType
// is GitHub's own word for the kind, verbatim: "User" or "Organization".
// ManageURL is where the user changes which repositories Aetherfy can see on
// that account; it is read from GitHub server-side rather than assembled,
// because the path encodes the account type and the personal form 404s for an
// organization. It is empty when GitHub was unreachable.
type GitHubInstallation struct {
	InstallationID int64     `json:"installation_id"`
	AccountID      int64     `json:"account_id"`
	AccountLogin   string    `json:"account_login"`
	AccountType    string    `json:"account_type"`
	ConnectedAt    time.Time `json:"connected_at"`
	ManageURL      string    `json:"manage_url,omitempty"`
}

// GitHubStatus represents the GitHub connection status for the authenticated
// user.
//
// A LIST, because an Aetherfy account holds several GitHub installations — a
// personal one and one per organization. It held exactly one until the server
// stopped replacing them, and every field that described "the" installation
// lived here at the top level; they are on GitHubInstallation now, with no
// aliases left behind.
type GitHubStatus struct {
	Connected     bool                 `json:"connected"`
	Installations []GitHubInstallation `json:"installations"`
}

// GitHubRepoChoice is one repository one of the account's App installations can
// reach.
//
// FullName is what GitHubLinkAgent wants, so nothing composes it from parts.
// DefaultBranch travels because "main" as a fixed default is wrong for every
// repository whose default is something else, and wrong silently: the link
// succeeds and no push ever deploys. AccountLogin is WHOSE it is — an
// organization as often as a person, and not necessarily the caller's own —
// which is the half of `owner/repo` a user has no reliable way to know.
type GitHubRepoChoice struct {
	FullName       string `json:"full_name"`
	Private        bool   `json:"private"`
	DefaultBranch  string `json:"default_branch"`
	InstallationID int64  `json:"installation_id"`
	AccountLogin   string `json:"account_login"`
	AccountType    string `json:"account_type"`
}

// GitHubRepoList is the answer from GET /auth/github/repositories: a UNION
// across every installation the account holds, each repository carrying whose
// it is. There is no single account for the list — that is exactly the
// assumption an account with a personal AND an organization installation
// breaks.
type GitHubRepoList struct {
	Repositories []GitHubRepoChoice `json:"repositories"`
}

// GitHubConnectURL is the answer from GET /auth/github: where to send a browser
// to connect GitHub. The route is API-key authenticated, so the URL must be
// fetched with the key and only then opened — pointing a browser at the
// endpoint itself answers 401 MISSING_API_KEY.
//
// RENAMED FROM GitHubInstallURL, because the URL is no longer the App's install
// page: it is GitHub's authorize page, which always redirects back and can
// therefore attach an installation that already exists. The install page only
// called back when GitHub CREATED one.
type GitHubConnectURL struct {
	ConnectURL string `json:"connect_url"`
	// ExpiresAt is when ConnectURL stops being accepted. It comes from the
	// server rather than being assumed here on purpose: the callback rejects
	// the state token at exactly this instant, so a local copy of the
	// lifetime would drift from the only clock that decides the outcome.
	ExpiresAt time.Time `json:"expires_at"`
}

// GitHubLinkRequest is the request body for linking an agent to a GitHub repo.
// RootDir is the repo-relative folder holding this agent's code and
// aetherfy.yaml; omitted means the repository root.
type GitHubLinkRequest struct {
	Repo    string `json:"repo"`
	Branch  string `json:"branch,omitempty"`
	RootDir string `json:"root_dir,omitempty"`
}

// GitHubLinkResponse is the response from linking an agent to a GitHub repo.
// WebhookSecret is returned ONCE, at link time — there is no fetch endpoint,
// and `afy github link`'s help promises we print it, so it must be decoded.
type GitHubLinkResponse struct {
	Repo          string `json:"repo"`
	Branch        string `json:"branch"`
	RootDir       string `json:"root_dir"`
	WebhookID     string `json:"webhook_id"`
	WebhookSecret string `json:"webhook_secret"`
}

// GitHubLinkStatus is an agent's GitHub link — the `github` object on every agent
// response, which GET /agents/{id}/github also serves on its own: what the link
// points at, and whether it can still fire.
//
// LINKED IS NOT ENOUGH, which is the whole reason this type carries more than
// the four link fields. A link survives an account disconnect on purpose (the
// webhook is verified with the agent's own secret, so reconnecting restores
// auto-deploy with no relinking) and survives the deletion of the branch it
// tracks. In both states the repo, branch and webhook below are all still true
// and no push deploys, and the push path CANNOT say so for itself: announcing a
// skip means reporting a check on the commit, which needs the installation
// token that is gone — and a branch deletion has no commit to attach one to at
// all.
//
// NOTHING IS OMITEMPTY. `linked: false` and `account_connected: false` are the
// values a reader most needs to see, and omitempty is exactly the tag that
// would drop them from `afy status --json`. The nullable fields mirror the
// server's own nullability so a null stays a null rather than becoming "".
type GitHubLinkStatus struct {
	Linked    bool    `json:"linked"`
	Repo      *string `json:"repo"`
	Branch    *string `json:"branch"`
	RootDir   *string `json:"root_dir"`
	WebhookID *string `json:"webhook_id"`
	// False means reconnect the ACCOUNT (`afy github connect`). It does NOT
	// mean relink the agent: relinking fails for the same missing
	// installation, and the link is not what broke.
	AccountConnected bool `json:"account_connected"`
	// The GitHub account this agent deploys through. An Aetherfy account can
	// connect several, so without this a disconnect can only say "reconnect the
	// account" and leave the user to guess which. Null when the link predates
	// the field; the messages then fall back to not naming one.
	AccountLogin *string `json:"account_login"`
	// The GitHub App installation behind AccountLogin. Nothing here renders it
	// -- it is a numeric internal id -- but it is decoded because
	// `afy status --json` re-encodes this struct, and a field decoded nowhere
	// is a field that output silently drops.
	InstallationID *int64 `json:"installation_id"`
	// When the tracked branch was last seen deleted, or null. A TIMESTAMP
	// rather than a boolean because "when" is the question someone has when
	// they find their agent inert. Null covers both a branch that was never
	// lost and one that came back — the next push clears it.
	BranchDeletedAt *time.Time `json:"branch_deleted_at"`
	// When auto-deploy was paused on this link, or null: null means pushes
	// deploy. Set by `afy github pause`, cleared by `afy github resume` and by
	// unlinking, and kept across a re-link. A TIMESTAMP for the same reason as
	// BranchDeletedAt: "since when" is what someone asks of an agent that stopped
	// deploying. Unlike the two inert states above it is a choice, not a fault.
	AutoDeployPausedAt *time.Time `json:"auto_deploy_paused_at"`
	// The push WAITING for the deploy in progress, or null. An agent deploys
	// one push at a time; a push that arrives while a deployment of the agent
	// is in flight waits, and has no deployment row until it starts, so this
	// is the only place a terminal can see it. Where several wait, it is the
	// one that will deploy (the newest); the others end skipped.
	WaitingPush *WaitingPush `json:"waiting_push"`
	// The push IN ITS CLONE, or null: admitted to deploy, still being fetched
	// from GitHub and checked, with no deployment row until it has been (then
	// it is the agent's queued deployment and this is null). It is the other
	// half of what the agent is busy with that no deployment shows, and it can
	// be set together with WaitingPush: a newer push waits behind it. While it
	// is set a deploy, a rollback, a redeploy and a move answer 409
	// DEPLOYMENT_IN_PROGRESS, and a delete, pause or archive answers 409
	// AGENT_HAS_PENDING_DEPLOYMENTS.
	PushInClone *PushInClone `json:"push_in_clone"`
}

// GitHubAutoDeployResponse is the body from POST /agents/{id}/github/pause and
// /github/resume: the link as GET /agents/{id}/github serves it, plus NoOp,
// which is true when the link already had the requested state (an idempotent
// no-op). NoOp belongs to this answer, not to the link: the `github` object
// on an agent has no such field.
type GitHubAutoDeployResponse struct {
	GitHubLinkStatus
	NoOp bool `json:"no_op"`
}

// WaitingPush is a push waiting for the deploy of its agent in progress.
type WaitingPush struct {
	SHA        string    `json:"sha"`
	ReceivedAt time.Time `json:"received_at"`
}

// PushInClone is a push of an agent that is being fetched and checked before it
// becomes the agent's deployment. ID is the control plane's own id for the push
// (not GitHub's delivery header); Since is when it was admitted.
type PushInClone struct {
	ID    string    `json:"id"`
	SHA   string    `json:"sha"`
	Since time.Time `json:"since"`
}

// ResumeState is a start asked for while the agent's previous stop was still
// finishing (server ResumeStateResponse). State is "pending" (the stop is
// still being carried out), "queued" (the platform is starting the agent) or
// "dropped", when Reason -- one of the server's RESUME_DROP_REASONS -- says
// why it was not carried out.
//
// Cause is set when the start was accepted for a reason other than a stop
// still finishing: "host_full" -- the machine's host had no room to resume it,
// so the platform is starting the agent on a new machine (one of the server's
// RESUME_CAUSES). nil otherwise.
type ResumeState struct {
	State       string  `json:"state"`
	Reason      *string `json:"reason"`
	RequestedAt string  `json:"requested_at"`
	Cause       *string `json:"cause"`
}

// UnderWay: accepted, and neither carried out nor dropped.
func (r *ResumeState) UnderWay() bool {
	return r != nil && (r.State == "pending" || r.State == "queued")
}
