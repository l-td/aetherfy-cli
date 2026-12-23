package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/l-td/aetherfy-cli/internal/api"
	"github.com/l-td/aetherfy-cli/internal/archive"
	"github.com/l-td/aetherfy-cli/internal/link"
	"github.com/l-td/aetherfy-cli/internal/output"
	"github.com/l-td/aetherfy-cli/internal/yamldiff"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// --- LIST ---
var agentsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all agents",
	Long:  "List all agents in your account.",
	RunE:  runAgentsList,
}

func runAgentsList(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	return printAgentList(api.NewClient())
}

// printAgentList is `afy list` past the auth check. Takes the client so a test
// can point it at a server of its own, the same seam `afy status` has.
func printAgentList(client *api.Client) error {
	sp := output.NewSpinner("Fetching agents...")
	sp.Start()

	agents, err := client.ListAgents()
	sp.Stop()

	if err != nil {
		return printRefusal("Failed to list agents", err)
	}

	// Check output format first
	if output.IsJSON() {
		return output.JSON(agents)
	}

	if len(agents) == 0 {
		output.PrintInfo("No agents found. Create one with 'afy create <name>'")
		return nil
	}

	// The schedule columns only appear when at least one agent has a schedule —
	// accounts with no scheduled agents keep the original five-column layout.
	anyScheduled := false
	for i := range agents {
		if agents[i].CronSchedule != "" {
			anyScheduled = true
			break
		}
	}

	// The URL column appears only when at least one agent HAS a URL — an account
	// of drafts, or of scheduled tasks, keeps the narrower layout rather than
	// growing a column of dashes. The server decides which agents have one; this
	// only asks whether any do.
	anyURL := false
	for i := range agents {
		if agents[i].URL != "" {
			anyURL = true
			break
		}
	}

	// Table output. URL sits next to Status because "is it up" and "where do I
	// send the request" are the two questions this command exists to answer,
	// and the second had no answer anywhere in the CLI.
	headers := []string{"Name", "Type", "Status", "Regions", "ID"}
	if anyScheduled {
		headers = []string{"Name", "Type", "Status", "Regions", "Schedule", "Next Run", "Last Run", "ID"}
	}
	if anyURL {
		headers = append([]string{"Name", "Type", "Status", "URL"}, headers[3:]...)
	}
	table := output.Table(headers)
	for i := range agents {
		a := agents[i]
		status := formatStatus(a.Status)
		// Surface a degraded (partial multi-region) deploy inline on the list
		// view — health belongs on the primary surface, not a detail click
		// (control-plane REVIEW_FAQ §63). Separate trailing marker, not a
		// status value. Same DEGRADED term as the dashboard.
		if tag := formatDegradedTag(a.IsDegraded, a.RegionsReady, a.RegionsTotal); tag != "" {
			status += " " + tag
		}
		row := []string{a.Name, a.AgentType, status}
		if anyURL {
			row = append(row, formatAgentURL(a.URL))
		}
		row = append(row, formatRegions(a.Regions))
		if anyScheduled {
			schedCell, nextCell := "", ""
			if a.CronSchedule != "" {
				schedCell = a.CronSchedule
				if a.CronPaused {
					nextCell = "(paused)"
				} else {
					nextCell = formatUTCTime(a.CronNextRunAt)
				}
			}
			row = append(row, schedCell, nextCell, formatListLastRun(a))
		}
		row = append(row, a.ID)
		table.Append(row)
	}
	table.Render()

	output.Println("")
	output.Dim.Printf("Total: %d agent(s)\n", len(agents))
	printAgentListWarnings(agents)

	return nil
}

// --- CREATE ---
var agentsCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Create an agent in a workspace",
	Long: `Create an agent, with no code yet, in a workspace.

The agent lives in the workspace --workspace names. With one workspace in the
account, that one is used; with several, you are asked (without a terminal,
--workspace is required). How the agent runs comes from aetherfy.yaml at its
first deploy. Link a folder to it with 'afy init --agent <name>', then
'afy deploy' from that folder.

'afy init' creates an agent and links the folder in one step.`,
	Example: `  # Create an agent in the account's only workspace
  afy create invoice-parser

  # In a named workspace, with a description
  afy create invoice-parser --workspace acme -d "Parses inbound invoices"`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsCreate,
}

var (
	agentDescription string
	agentWorkspace   string
)

func init() {
	agentsCreateCmd.Flags().StringVarP(&agentDescription, "description", "d", "", "Agent description")
	agentsCreateCmd.Flags().StringVar(&agentWorkspace, "workspace", "", "Workspace the agent lives in (asked when the account has several)")
}

// createAgentRecord issues the POST /agents that creates an agent, in the
// workspace given by id. `afy create` and `afy init` both go through here, so
// the two cannot send different bodies.
func createAgentRecord(client *api.Client, name, description, workspaceID string) (*api.Agent, error) {
	return client.CreateAgent(&api.AgentCreateRequest{
		Name:        name,
		Description: description,
		WorkspaceID: workspaceID,
	})
}

func runAgentsCreate(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	name := args[0]
	client := api.NewClient()
	ws, err := pickWorkspace(client, agentWorkspace, cmd.Flags().Changed("workspace"), isInteractive(), newPrompter())
	if err != nil {
		return printRefusal("Failed to find the workspace", err)
	}

	sp := output.NewSpinner(fmt.Sprintf("Creating agent '%s' in workspace '%s'...", name, ws.Name))
	sp.Start()
	agent, err := createAgentRecord(client, name, agentDescription, ws.ID)
	sp.Stop()
	if err != nil {
		return printRefusal("Failed to create agent", err)
	}

	output.PrintSuccess("Agent '%s' created in workspace '%s'.", agent.Name, ws.Name)
	printWarnings(agent.Warnings)
	output.Println("")
	output.KeyValue("ID", agent.ID)
	output.KeyValue("Name", agent.Name)
	output.KeyValue("Workspace", ws.Name)

	output.Println("")
	output.Println("Next steps:")
	output.Println("  1. In your code's folder, link it: afy init --agent " + agent.Name)
	output.Println("  2. Deploy: afy deploy")
	return output.Result(agent)
}

// --- DELETE ---
var agentsDeleteCmd = &cobra.Command{
	Use:   "delete <name>",
	Short: "Delete an agent",
	Long: `Delete an agent and all its deployments.

Asks you to type the agent's name first. --yes skips the question; it is
required when stdin is not a terminal, so a script cannot delete by accident.
Declining the question exits 1: a cancelled delete is never a success.`,
	Example: `  # Delete, confirming by name
  afy delete scraper

  # Delete from a script
  afy delete scraper --yes`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsDelete,
}

var agentDeleteYes bool

func init() {
	agentsDeleteCmd.Flags().BoolVarP(&agentDeleteYes, "yes", "y", false, "Delete without asking")
}

func runAgentsDelete(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	idOrName := args[0]

	if err := confirmDestructive(agentDeleteYes, destructiveAsk{
		action:   fmt.Sprintf("deletes agent '%s' and all its deployments", idOrName),
		warn:     []string{fmt.Sprintf("This will permanently delete agent '%s' and all its deployments.", idOrName)},
		prompt:   "Type the agent name to confirm: ",
		accept:   typedName(idOrName),
		mismatch: "the name typed did not match",
	}); err != nil {
		return err
	}

	sp := output.NewSpinner(fmt.Sprintf("Deleting agent '%s'...", idOrName))
	sp.Start()

	client := api.NewClient()
	err := client.DeleteAgent(idOrName)
	sp.Stop()

	if err != nil {
		return printRefusal("Failed to delete agent", err)
	}

	output.PrintSuccess("Agent '%s' deleted successfully.", idOrName)
	return output.Result(map[string]interface{}{"agent": idOrName, "deleted": true})
}

// --- STOP / START (user-invoked pause) ---
var agentsStopCmd = &cobra.Command{
	Use:   "stop <name>",
	Short: "Pause an agent",
	Long: `Pause an agent: stop every machine and prevent the platform from
re-waking it on incoming traffic. Reversible via 'afy start <name>'.

Distinct from a billing-driven STOPPED state.`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsStop,
}

var agentsStartCmd = &cobra.Command{
	Use:   "start <name>",
	Short: "Resume a paused agent",
	Long: `Resume an agent that was paused with 'afy stop'.

If the agent's previous stop is still finishing, the start is accepted and
Aetherfy starts the agent as soon as that stop completes -- nothing needs
re-running. Use --wait to block until the agent is running, for as long as the
server says its start can take. --wait exits 1 if the start was dropped (with
the reason), and 4 if it is still pending when that time is up: Aetherfy is
still retrying, and 'afy status <name>' shows the result.`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsStart,
}

var startWait bool

func init() {
	agentsStartCmd.Flags().BoolVar(&startWait, "wait", false,
		"If the previous stop is still finishing, wait until the agent is running (exit 1 if the start is dropped)")
}

// --- ARCHIVE / RESTORE (destroy Fly app, preserve config; re-provision) ---
var agentsArchiveCmd = &cobra.Command{
	Use:   "archive <name>",
	Short: "Archive an agent, freeing its plan slot",
	Long: `Archive an agent: tear down its running app to free the plan quota slot,
while preserving all of its configuration and the stored code bundle.

Distinct from 'afy stop' (pause/resume), which keeps the app
provisioned. Archiving releases the slot so you can create or restore
another agent; the agent shows up as 'archiving' in 'afy list' while its app is
torn down, then as 'archived'. Until then it refuses 'afy start', 'afy stop' and
'afy deploy'.

Reversible via 'afy restore <name>', which re-provisions it from the
preserved bundle (subject to a plan-quota re-check).`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsArchive,
}

var agentsRestoreCmd = &cobra.Command{
	Use:   "restore <name>",
	Short: "Restore an archived agent",
	Long: `Restore an agent that was archived with 'afy archive': re-provision
its app from the preserved code bundle and redeploy it.

Restoring consumes a plan quota slot, so it is re-checked at restore time —
if you are at your plan limit the restore is rejected until you free a slot
(delete or archive another agent) or upgrade your plan. The deploy then runs
asynchronously; track progress with 'afy list'.`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsRestore,
}

func runAgentsStop(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	idOrName := args[0]

	sp := output.NewSpinner(fmt.Sprintf("Pausing agent '%s'...", idOrName))
	sp.Start()

	client := api.NewClient()
	err := client.StopAgent(idOrName)
	sp.Stop()

	if err != nil {
		return printRefusal("Failed to pause agent", err)
	}

	// Two facts, because two things are true on return. The pause IS applied —
	// the control plane commits status=paused and closes the billing interval
	// before answering — while the Fly machines take a few more seconds to wind
	// down, converged by a background job. Saying only "paused" would hide that;
	// saying the agent is "stopping" would contradict `afy status`, which
	// reports paused immediately.
	output.PrintSuccess("Agent '%s' paused; its machines are stopping. Resume with 'afy start %s'.", idOrName, idOrName)
	output.PrintInfo("Stopped agents keep billing at the base rate; archive to stop billing.")
	return output.Result(map[string]interface{}{"agent": idOrName, "status": "paused"})
}

func runAgentsStart(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	return startAgent(api.NewClient(), args[0], startWait)
}

// startAgent runs `afy start` against a given client, so a test can drive the
// whole path -- the server's answer decoded, and that answer (not a constant)
// deciding what is printed -- and not only the printer at the end of it.
//
// ONE START, RE-SENT ONLY WHERE NOTHING RAN. A resume sent while the agent's
// previous stop is still finishing is ACCEPTED by the control plane (202,
// `resume` pending): it keeps the request and starts the agent itself once that
// stop completes, so killing this command loses nothing. The client re-sends a
// start only on the answers that say nothing was started (api.StartAgent: a
// busy row, no database slot, 503 SERVICE_UNAVAILABLE after its Retry-After),
// and a re-sent start that finds the agent running is the resume done. With
// wait, the agent's STATUS is followed until it runs -- an accepted start is
// never asked for again.
func startAgent(client *api.Client, idOrName string, wait bool) error {
	sp := output.NewSpinner(fmt.Sprintf("Starting agent '%s'...", idOrName))
	sp.Start()
	result, err := client.StartAgent(idOrName, func(w api.StartWait) {
		sp.Stop()
		output.PrintNote("%s", startRetryLine(idOrName, w))
		sp.Start()
	})
	sp.Stop()

	if err != nil {
		return printRefusal("Failed to start agent", err)
	}

	if result != nil && result.Resume.UnderWay() {
		within := ""
		if result.WaitBoundSeconds != nil && *result.WaitBoundSeconds > 0 {
			within = fmt.Sprintf(" (at most %ds)", *result.WaitBoundSeconds)
		}
		if words, ok := resumeCauses[resumeCause(result.Resume)]; ok {
			output.PrintSuccess(words.accepted, idOrName, within)
		} else if resumeCause(result.Resume) != "" {
			output.PrintSuccess("Agent '%s' will be started by Aetherfy%s.", idOrName, within)
		} else {
			output.PrintSuccess("Agent '%s' will start once its previous stop finishes%s.", idOrName, within)
		}
		if !wait {
			output.PrintInfo("Nothing more to do. Follow it with 'afy status %s', or use --wait.", idOrName)
			return output.Result(map[string]interface{}{
				"agent": idOrName, "status": "start_accepted",
				"resume": result.Resume, "wait_bound_seconds": result.WaitBoundSeconds,
			})
		}
		if result.WaitBoundSeconds == nil {
			// The server states how long its start can take; a guess here would
			// be a second bound to drift from the platform's own.
			output.PrintError("The control plane did not say how long the start can take, so --wait has "+
				"nothing to wait by. Follow it with 'afy status %s'.", idOrName)
			return shown(fmt.Errorf("no wait_bound_seconds in the accepted start"))
		}
		return waitForAcceptedStart(client, idOrName, *result.WaitBoundSeconds)
	}

	var readiness *string
	if result != nil {
		readiness = result.Readiness
	}
	printStartOutcome(idOrName, readiness)
	return output.Result(map[string]interface{}{"agent": idOrName, "status": "started", "readiness": readiness})
}

// startRetryLine is the sentence `afy start` writes to stderr before each wait of
// the start's retry, so a pause is never a silent one. The wait is whole
// seconds: a Retry-After, or the retry's doubling wait.
func startRetryLine(name string, w api.StartWait) string {
	return fmt.Sprintf("Aetherfy could not start agent '%s' yet, and nothing was started; trying again in %ds (attempt %d of %d).",
		name, int(w.Wait/time.Second), w.Attempt, w.Of)
}

// resumeCauses: the words for an accepted start that is not waiting on a stop,
// by the server's `resume.cause` (its RESUME_CAUSES;
// TestStartDescribesExactlyTheControlPlanesDropReasons pins the keys).
// `accepted` is what `afy start` says, given the agent's name and the
// " (at most Ns)" of the server's bound; `pending` is `afy status`'s Pending
// line while it is under way.
type resumeCauseWords struct{ accepted, pending string }

var resumeCauses = map[string]resumeCauseWords{
	"host_full": {
		accepted: "Agent '%s' is being started on a new machine: its machine's host " +
			"has no room to resume it, so Aetherfy recreates it from the current release%s.",
		pending: "starting on a new machine (its host was full)",
	},
	"machines_slow": {
		accepted: "Agent '%s' is being started by Aetherfy: the machines had not finished " +
			"starting when the request gave up, so Aetherfy finishes the start%s.",
		pending: "starting (the machines were slow to start)",
	},
}

// resumePendingLine is `afy status`'s Pending line for a start under way:
// its cause's wording, or -- a start accepted during a stop -- the stop's.
func resumePendingLine(r *api.ResumeState) string {
	if words, ok := resumeCauses[resumeCause(r)]; ok {
		return words.pending
	}
	if resumeCause(r) != "" {
		return "starting"
	}
	return "starting once its stop finishes"
}

func resumeCause(r *api.ResumeState) string {
	if r == nil || r.Cause == nil {
		return ""
	}
	return *r.Cause
}

// printColdStart names a resume that could not wake a machine where it was.
// The control plane replaces a machine whose host has no room left with a new
// one from the agent's current release, so the agent came up from a cold
// start: said here, so a slower first request or a fresh process is not a
// mystery.
func printColdStart(recreated int) {
	switch {
	case recreated == 1:
		output.PrintInfo("Its machine's host had no room to resume it, so it was started on a new machine from its current release: a cold start.")
	case recreated > 1:
		output.PrintInfo("%d of its machines' hosts had no room to resume them, so they were started on new machines from its current release: a cold start.", recreated)
	}
}

// How `afy start --wait` follows an accepted start: one read of the agent per
// poll, for the wait_bound_seconds the server answered -- the stop still to
// come plus the longest its start can take, from the control plane's own
// constants. The CLI holds no bound of its own. Vars only so a test can record
// the waits instead of spending them.
var (
	startWaitSleep = time.Sleep
	startWaitPoll  = 5 * time.Second
)

// exitStillPending: a wait reached its bound with the thing it waits for still
// going: `afy start --wait` at the server's bound with the start neither carried
// out nor dropped, `afy run --wait` at its own with the run neither ended nor
// cancelled. Non-zero, so a script that gates on the command does not read it as
// success, but not 1, which every waiting command uses for "it failed": Aetherfy is
// still retrying the start, the run goes on, and giving up the wait stops neither.
// The next code after the CLI's 1 (failed), 2 (input refused) and 3 (not logged in).
const exitStillPending = 4

// stillPendingError is what startAgent returns for exitStillPending.
type stillPendingError struct{ msg string }

func (e *stillPendingError) Error() string { return e.msg }

// resumeDropSentences: what each published drop reason means, as the end of
// "was not started: ...". The KEYS are the control plane's RESUME_DROP_REASONS
// (workers/lifecycle_decisions.py) -- TestStartDescribesExactlyTheControlPlanes
// DropReasons pins them wherever that checkout exists. A reason this binary
// does not know still gets a sentence, never a raw code. A start cancelled by
// the owner's own pause reads as no resume at all, so it has no sentence.
var resumeDropSentences = map[string]string{
	"archived":      "it was archived",
	"deleted":       "it was deleted",
	"billing_hold":  "a spend-limit pause or an account suspension took it",
	"agent_failed":  "the agent failed (its app or image was lost)",
	"stop_failed":   "its stop never finished, so it was not started",
	"start_failed":  "its start never finished",
	"state_changed": "it left paused another way",
}

// resumeDropSentence is the sentence for a drop reason, known or not.
func resumeDropSentence(reason *string) string {
	if reason != nil {
		if s, ok := resumeDropSentences[*reason]; ok {
			return s
		}
	}
	return "the platform could not carry it out"
}

// waitForAcceptedStart polls the agent until it runs (success), until its
// start reads dropped (exit 1, with the reason's sentence), or until the
// server's bound passes (exit 4: the start is still the platform's to carry
// out, and it says so and where the result will show).
func waitForAcceptedStart(client *api.Client, name string, waitBoundSeconds int) error {
	sp := output.NewSpinner(fmt.Sprintf("Waiting for agent '%s' to start...", name))
	sp.Start()
	deadline := time.Duration(waitBoundSeconds) * time.Second
	var waited time.Duration
	for {
		startWaitSleep(startWaitPoll)
		waited += startWaitPoll
		agent, err := client.GetAgent(name)
		if err != nil {
			sp.Stop()
			output.PrintError("Could not read agent '%s' while waiting for it to start: %v", name, err)
			return shown(err)
		}
		if agent.Status == api.AgentStatusRunning {
			sp.Stop()
			output.PrintSuccess("Agent '%s' resumed.", name)
			// ONCE, AT THE END: whether the start recreated a machine is
			// known only once it is carried out, and the agent read keeps it.
			printColdStart(agent.MachinesRecreated)
			return output.Result(map[string]interface{}{"agent": name, "status": api.AgentStatusRunning})
		}
		if !agent.Resume.UnderWay() {
			sp.Stop()
			why := "its start is no longer pending"
			if agent.Resume != nil && agent.Resume.State == "dropped" {
				why = resumeDropSentence(agent.Resume.Reason)
			}
			output.PrintError("Agent '%s' was not started: %s. It is %s; run 'afy start %s' to start it now.",
				name, why, agent.Status, name)
			return shown(fmt.Errorf("agent '%s' was not started: %s", name, why))
		}
		if waited >= deadline {
			sp.Stop()
			output.PrintWarning("Agent '%s' has not started within %.0fs. Aetherfy is still retrying the "+
				"start; 'afy status %s' shows the result.", name, waited.Seconds(), name)
			return &stillPendingError{msg: fmt.Sprintf(
				"agent '%s' has not started within %.0fs; Aetherfy is still retrying", name, waited.Seconds())}
		}
	}
}

// printStartOutcome says what the control plane OBSERVED, and nothing more.
//
// A machine the provider calls started is a booted VM, not an agent answering,
// so "running" is claimed only when the agent's own /health said so before the
// server replied. Every other value says what was seen instead, and a missing
// value -- a task agent, or a control plane older than the field -- claims
// nothing beyond the resume itself. The exit code stays 0 throughout: the
// resume did happen, and these describe the agent's code, not the command.
func printStartOutcome(name string, readiness *string) {
	if readiness == nil {
		output.PrintSuccess("Agent '%s' resumed.", name)
		return
	}
	if say, ok := startReadinessMessages[*readiness]; ok {
		say(name)
		return
	}
	// A value this binary has no message for. It is not "did not confirm" --
	// that is a claim about the agent, and this is only a gap in the CLI.
	output.PrintSuccess("Agent '%s' resumed.", name)
	output.PrintInfo("The platform reported readiness '%s', which this CLI does not describe — 'afy upgrade' may.", *readiness)
}

// startReadinessMessages holds one entry per readiness value the control plane
// answers. The KEYS are a contract: TestStartDescribesExactlyTheControlPlanesReadinessValues
// compares them with the control plane's READINESS_* constants wherever that
// checkout exists, so a value renamed there reds here instead of silently
// falling into the catch-all above.
var startReadinessMessages = map[string]func(name string){
	"serving": func(name string) {
		output.PrintSuccess("Agent '%s' resumed and is serving requests.", name)
	},
	"starting": func(name string) {
		output.PrintSuccess("Agent '%s' resumed.", name)
		output.PrintInfo("Its code is still starting. Requests sent now are held until it is listening.")
	},
	"load_failed": func(name string) {
		output.PrintWarning("Agent '%s' resumed, but its code failed to load, so its requests will fail. Run 'afy logs %s' for the error.", name, name)
	},
	// The two slow cases are different problems with different owners, so they
	// must never read alike. unconfirmed: the machines started in time and the
	// customer's code did not answer -- their startup. slow_start: starting the
	// machines took the whole time, so the code was never asked -- ours.
	"unconfirmed": func(name string) {
		output.PrintWarning("Agent '%s' resumed and its machines started, but your code did not answer in the time allowed. Run 'afy logs %s' to see where it is.", name, name)
	},
	"slow_start": func(name string) {
		output.PrintWarning("Agent '%s' resumed, but starting its machines took longer than it should, so whether your code is answering was not checked. The delay was on Aetherfy's side, not in your code.", name)
	},
}

func runAgentsArchive(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	idOrName := args[0]

	sp := output.NewSpinner(fmt.Sprintf("Archiving agent '%s'...", idOrName))
	sp.Start()

	client := api.NewClient()
	err := client.ArchiveAgent(idOrName)
	sp.Stop()

	if err != nil {
		// AGENT_ALREADY_ARCHIVED (and the other archive 409s) carry a clear
		// server message — pass it straight through.
		return printRefusal("Failed to archive agent", err)
	}

	// The server answers 202 with the agent already `archiving`: the teardown runs after the answer, so
	// "archived" would say something that is not yet true, and a `start` or `deploy` sent now is refused.
	output.PrintSuccess("Agent '%s' is being archived. Its config is preserved; once 'afy list' shows it as 'archived', run 'afy restore %s' to redeploy it.", idOrName, idOrName)
	return output.Result(map[string]interface{}{"agent": idOrName, "status": "archiving"})
}

func runAgentsRestore(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	idOrName := args[0]

	sp := output.NewSpinner(fmt.Sprintf("Restoring agent '%s'...", idOrName))
	sp.Start()

	client := api.NewClient()
	err := client.RestoreAgent(idOrName)
	sp.Stop()

	if err != nil {
		_ = printRefusal("Failed to restore agent", err)
		// Quota is re-checked on restore. When the plan is full the server
		// returns PLAN_LIMIT_EXCEEDED — add an actionable hint on top of the
		// server message. AGENT_NOT_ARCHIVED and other 409s pass through
		// unchanged (their server message is already self-explanatory).
		if apiErr, ok := err.(*api.APIError); ok && apiErr.Code == "PLAN_LIMIT_EXCEEDED" && !output.IsJSON() {
			output.Println("")
			output.PrintInfo("Delete or archive another agent to free a slot before restoring, or upgrade your plan.")
		}
		return shown(err)
	}

	// 'afy status', NOT 'afy list': the restore is checked again when it runs,
	// and a refused one leaves the agent `archived` with the reason on the
	// record. The list shows the status alone, which reads the same for a
	// restore still under way and one that was refused.
	output.PrintSuccess("Agent '%s' restore initiated. This may take a few minutes while the deploy runs. Run 'afy status %s' to follow it: if the restore is refused, it says why.", idOrName, idOrName)
	return output.Result(map[string]interface{}{"agent": idOrName, "status": "restoring"})
}

// --- CANCEL (abandon an in-flight deployment, or cancel a run) ---
var agentsCancelCmd = &cobra.Command{
	Use:   "cancel <name>",
	Short: "Cancel a pending deployment, or a run (--run)",
	Long: `Cancel an agent's pending deployment, or one of its runs.

Without --run, the agent's pending deployment (a release being built or
deployed) is cancelled. Useful when you notice a build will fail (bad
Dockerfile, wrong deps) and want to abandon it without deleting the agent
itself — fix the issue and redeploy. A deployment still queued is cancelled at
once; one that is building or deploying is asked to stop and ends at its next
checkpoint.

With --run <run-id>, the run of that id is cancelled instead (the ids are in
'afy runs <name>'). A run waiting in the line is cancelled at once, a run in
progress is stopped and ends cancelled, and a run that had already ended is left
as it is (exit 0). The runs the cancelled run started are cancelled with it. The
run must be one of the agent's.`,
	Example: `  # Cancel the agent's pending deployment
  afy cancel my-agent

  # Cancel one of its runs (the id is in the Run ID column of afy runs)
  afy cancel my-agent --run <run-id>`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsCancel,
}

func runAgentsCancel(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	idOrName := args[0]

	// --run names a RUN: a different route, and a different answer. Given with
	// nothing after it, it is refused, not read as "no --run".
	if cmd.Flags().Changed("run") {
		if err := cancelRunFlagRefusal(cancelRun); err != nil {
			return err
		}
		return cancelAgentRun(api.NewClient(), idOrName, cancelRun)
	}

	sp := output.NewSpinner(fmt.Sprintf("Finding pending deployment for '%s'...", idOrName))
	sp.Start()

	client := api.NewClient()

	// The deployment list is releases, newest first (runs and spawn invocations are
	// not on it), so every row is a user-initiated deploy and a cancellable one if it
	// is pending.
	deployments, err := client.ListDeployments(idOrName)
	if err != nil {
		sp.Stop()
		return printRefusal("Failed to list deployments", err)
	}

	var pending *api.Deployment
	for i := range deployments {
		s := deployments[i].Status
		if s == "queued" || s == "building" || s == "deploying" {
			pending = &deployments[i]
			break
		}
	}
	if pending == nil {
		sp.Stop()
		output.PrintInfo("No pending deployment to cancel for '%s'.", idOrName)
		return output.Result(map[string]interface{}{"agent": idOrName, "cancelled": false})
	}

	sp.UpdateMessage(fmt.Sprintf("Cancelling deployment v%d (state: %s)...", pending.Version, pending.Status))

	result, err := client.CancelDeployment(idOrName, pending.Version)
	sp.Stop()
	if err != nil {
		return printRefusal("Failed to cancel deployment", err)
	}

	// Two response shapes from the route:
	//   - QUEUED path: state="failed" already (route handled synchronously).
	//   - In-flight path (BUILDING/DEPLOYING): state unchanged, but
	//     CancellationRequested=true; the worker will transition to FAILED
	//     at its next checkpoint (within seconds for build start, up to
	//     a few minutes if mid-Docker-build subprocess).
	// Distinguish in the user-facing message so the user knows whether
	// to expect immediate vs eventual completion.
	printWarnings(result.Warnings)
	if result.Status == "failed" {
		output.PrintSuccess("Deployment v%d cancelled.", result.Version)
	} else {
		output.PrintInfo(
			"Cancellation requested for deployment v%d (state: %s). "+
				"Worker will clean up at its next checkpoint. "+
				"Run 'afy status %s' to confirm completion.",
			result.Version, result.Status, idOrName,
		)
	}
	return output.Result(result)
}

// --- STATUS ---
var agentsStatusCmd = &cobra.Command{
	Use:   "status <name>",
	Short: "Show agent status",
	Long:  "Show detailed status information for an agent.",
	Args:  cobra.ExactArgs(1),
	RunE:  runAgentsStatus,
}

func runAgentsStatus(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}
	return showAgentStatus(api.NewClient(), args[0])
}

// printLastDeployFailure says, in full, why the agent's newest release deploy
// failed, when it did. The agent's own failure_message covers only a lost app
// or a refused restore; an ordinary failed deploy -- a push without
// aetherfy.yaml, a frozen account's refused deploy -- is explained only on the
// deployment (error_message), and the agent may still be serving its previous
// release, so nothing else on this screen says it. The deployment list holds
// releases only: `Last run` speaks for the runs. A deployments read that fails is said,
// and the rest of the status still prints.
func printLastDeployFailure(client *api.Client, agent *api.Agent) {
	deployments, err := client.ListDeployments(agent.ID)
	if err != nil {
		output.Dim.Printf("  (could not read the deployment history: %v)\n", err)
		return
	}
	// The list is releases only, newest first: the newest one is the agent's last deploy.
	if len(deployments) == 0 {
		return
	}
	latest := deployments[0]
	if !strings.EqualFold(latest.Status, "failed") {
		return
	}
	output.KeyValue("Last deploy", fmt.Sprintf("v%d failed", latest.Version))
	if latest.ErrorMessage != "" {
		output.KeyValue("Deploy error", latest.ErrorMessage)
	}
	if latest.FailureCode != "" {
		output.KeyValue("Failure code", latest.FailureCode)
	}
}

// showAgentStatus is `afy status` past the auth check. Split out so a test can
// hand it a client pointed at a server it controls and count what the command
// asks that server for.
func showAgentStatus(client *api.Client, name string) error {
	sp := output.NewSpinner(fmt.Sprintf("Fetching status for '%s'...", name))
	sp.Start()

	agent, err := client.GetAgent(name)
	sp.Stop()

	if err != nil {
		return printRefusal("Failed to get agent", err)
	}

	// Check output format. The GitHub link travels inside the agent, under
	// "github", so the agent is the whole payload.
	if output.IsJSON() {
		return output.JSON(agent)
	}

	output.Header(fmt.Sprintf("Agent: %s", agent.Name))
	output.Println("")
	output.KeyValue("ID", agent.ID)
	output.KeyValue("Name", agent.Name)
	output.KeyValue("Type", agent.AgentType)
	output.KeyValue("Status", formatStatus(agent.Status))
	// A start asked for while its previous stop was finishing: the status stays
	// paused until the platform starts it, and this says one is on its way --
	// or, when it was dropped, why.
	if agent.Resume.UnderWay() {
		output.KeyValue("Pending", resumePendingLine(agent.Resume))
	} else if agent.Resume != nil && agent.Resume.State == "dropped" {
		output.KeyValue("Start dropped", resumeDropSentence(agent.Resume.Reason))
	}
	// WHY it is not where it was asked to be, when the server recorded a
	// reason -- on any status, not only `failed`: a restore the platform
	// refused leaves the agent `archived`, and this line is the only place the
	// terminal says why. Until this line, an agent whose image the registry had
	// lost read `failed` and nothing else: the explanation existed on the API
	// and in the dashboard and reached nobody at a command line. A code this
	// binary is too old to have a message for still prints, with the one
	// action that gets the wording.
	if agent.FailureMessage != "" {
		output.KeyValue("Reason", agent.FailureMessage)
	} else if agent.FailureCode != "" {
		output.KeyValue("Reason", fmt.Sprintf(
			"%s (this CLI has no description for it — 'afy upgrade' may)", agent.FailureCode))
	}
	printLastDeployFailure(client, agent)
	// Where to send a request, when the server says there is one.
	if agent.URL != "" {
		output.KeyValue("URL", agent.URL)
	}
	// What the server says to know about this agent (its runtime past its end of life, today): its own
	// sentence, one line each.
	for _, w := range agent.Warnings {
		output.KeyValue("Warning", w.Message)
	}
	// Degraded = a partial multi-region deploy still converging (derived from
	// the current deployment, control-plane REVIEW_FAQ §63). Shown only when
	// degraded — a status command that hides this is a contract violation by
	// name. Same DEGRADED term as the dashboard + `afy list`.
	if agent.IsDegraded {
		output.KeyValue("Health", output.Warning.Sprintf("DEGRADED (%d/%d regions ready)", agent.RegionsReady, agent.RegionsTotal))
		if agent.DegradedReason != "" {
			output.KeyValue("Degraded reason", agent.DegradedReason)
		}
	}
	output.KeyValue("Regions", formatRegions(agent.Regions))
	output.KeyValue("Spawn Enabled", fmt.Sprintf("%v", agent.SpawnEnabled))
	if agent.WorkspaceName != "" {
		output.KeyValue("Workspace", agent.WorkspaceName)
	}
	// Cron schedule block — only for agents that actually have a schedule, so
	// schedule-less agents keep the same status layout as before.
	if agent.CronSchedule != "" {
		output.KeyValue("Schedule", agent.CronSchedule+" (UTC)")
		if agent.CronDeadlineMinutes != nil {
			output.KeyValue("Deadline", fmt.Sprintf("%d min", *agent.CronDeadlineMinutes))
		}
		if agent.CronPaused {
			output.KeyValue("Next run", "(paused)")
		} else {
			output.KeyValue("Next run", formatUTCTime(agent.CronNextRunAt))
		}
		// WHAT THE SCHEDULE LAST DID, on its own line and only when it did not
		// fire. "fired" says a run was started, not how it went -- the run's
		// outcome is the Last run line below -- so printing it read as success
		// about a run that had failed (benchmark run 4, N1). A skipped or missed
		// tick is news, with the reason the server recorded, as it sent it: the
		// CLI keeps no list of reasons that could fall behind the server's
		// (benchmark, 2026-09-16: every tick skipped behind a hung run, and
		// `afy status` looked healthy).
		if agent.CronLastStatus != "" && !strings.EqualFold(agent.CronLastStatus, "fired") {
			lastTick := formatLastTick(*agent)
			if agent.CronLastReason != "" {
				lastTick = fmt.Sprintf("%s — %s", lastTick, agent.CronLastReason)
			}
			output.KeyValue("Last tick", lastTick)
		}
	}
	// THE MOST RECENT RUN'S OUTCOME, and when it failed, why -- whatever
	// started it. Printed for any agent that has run or has a schedule to run
	// it; a service nobody has ever run has nothing to say here.
	if agent.LastRun != nil || agent.CronSchedule != "" {
		output.KeyValue("Last run", formatAgentLastRun(agent.LastRun))
	}
	output.KeyValue("Created", agent.CreatedAt.Format("2006-01-02 15:04:05"))
	output.KeyValue("Updated", agent.UpdatedAt.Format("2006-01-02 15:04:05"))

	if agent.Description != "" {
		output.Println("")
		output.KeyValue("Description", agent.Description)
	}

	// Spawn relationships. SERVICE: which JOBs it may spawn. JOB: which
	// SERVICEs could spawn it (reverse view, computed client-side) and,
	// if this instance was spawned, the SERVICE that spawned it.
	printSpawnRelationships(client, agent)

	// Where the agent's code comes from, and whether pushes to it still land.
	printAgentGitHubLink(agent.Name, agent.GitHub)

	return nil
}

// printSpawnRelationships renders the field-level spawn relationships for an
// agent. For JOBs it fetches the full agent list ONCE to compute the reverse
// "spawnable by" view — no new endpoint.
func printSpawnRelationships(client *api.Client, agent *api.Agent) {
	output.Println("")
	switch strings.ToLower(agent.AgentType) {
	case "service":
		if len(agent.AllowedWorkers) == 1 && agent.AllowedWorkers[0] == api.AnyWorker {
			output.KeyValue("Allowed workers", "any of your agents")
		} else if len(agent.AllowedWorkers) > 0 {
			output.KeyValue("Allowed workers", "["+strings.Join(agent.AllowedWorkers, ", ")+"]")
		} else {
			output.KeyValue("Allowed workers", "(none)")
		}
	case "job":
		all, err := client.ListAgents()
		if err != nil {
			// Non-fatal: the core status output already rendered. Surface
			// the relationships as unknown rather than failing the command.
			output.KeyValue("Spawnable by", "(unavailable)")
			return
		}
		spawnableBy := api.SpawnableBy(agent.Name, all)
		if len(spawnableBy) > 0 {
			output.KeyValue("Spawnable by", "["+strings.Join(spawnableBy, ", ")+"]")
		} else {
			output.KeyValue("Spawnable by", "(none)")
		}
	}
}

// printAgentGitHubLink renders the GitHub section of `afy status`: what the
// agent's link points at, and the three states in which that link is intact and
// deploying nothing (an account disconnected, a branch deleted, auto-deploy paused).
//
// SILENT FOR AN UNLINKED AGENT. Most agents have no link, and a permanent
// "GitHub: not linked" line would be a fact about nothing on every status
// anyone ever runs.
//
// THE FAULT WARNINGS (disconnected, branch deleted) SAY WHAT THE DASHBOARD SAYS, deliberately: they describe one
// server-side fact each, and two surfaces wording it differently is two surfaces
// that can be read as disagreeing about what is wrong. The CLI names a command
// where the dashboard names a settings page — that is the one difference, and
// it is the remedy being spelled for the surface the reader is on.
func printAgentGitHubLink(agentName string, link api.GitHubLinkStatus) {
	if !link.Linked {
		return
	}

	output.Println("")
	output.KeyValue("Repo", derefString(link.Repo))
	if login := derefString(link.AccountLogin); login != "" {
		output.KeyValue("GitHub account", login)
	}
	output.KeyValue("Branch", derefString(link.Branch))
	// An empty root_dir is not missing information: it is the repository root,
	// which is where the build context starts. The server normalises '' and
	// '.' to null, so both spellings arrive here as the same nothing.
	if dir := derefString(link.RootDir); dir != "" {
		output.KeyValue("Directory", dir)
	} else {
		output.KeyValue("Directory", "repository root")
	}
	output.KeyValue("Webhook id", derefString(link.WebhookID))
	// The push in its clone comes first: it is ahead of the one waiting behind it.
	if link.PushInClone != nil {
		output.KeyValue("Push preparing", formatPushInClone(link.PushInClone))
	}
	if link.WaitingPush != nil {
		output.KeyValue("Push waiting", formatWaitingPush(link.WaitingPush))
	}

	// LINKED, BUT INERT. Nothing on GitHub reports either of these — a skip is
	// announced as a check on the commit, which needs the installation token
	// that is gone, and a deleted branch has no commit to attach one to. If it is not
	// said here it is not said anywhere a terminal can see.
	if !link.AccountConnected {
		output.Println("")
		output.PrintWarning("GitHub disconnected — pushes are not deploying.")
		// NAME THE ACCOUNT. Several GitHub accounts can be connected at once and
		// only one of them is gone, so "reconnect" alone leaves the user to
		// guess which -- and `afy github connect` attaches whatever the signed-in
		// GitHub user can reach, so the one thing they must get right is who
		// they are signed in as.
		if login := derefString(link.AccountLogin); login != "" {
			output.Printf("This agent is still linked, but it deploys through the GitHub account '%s', which is no longer connected.\n", login)
			output.Printf("Reconnect with 'afy github connect', signed in to GitHub with access to '%s'. The link is kept, so deploys resume with nothing to set up again.\n", login)
		} else {
			output.Println("This agent is still linked, but the GitHub account it deploys through is no longer connected.")
			output.Println("Reconnect with 'afy github connect'. The link is kept, so deploys resume with nothing to set up again.")
		}
	}
	// Named separately from the disconnect, and NOT offering a relink: relinking
	// to a branch that does not exist succeeds and changes nothing, which is the
	// wrong remedy pointed at the wrong thing.
	if link.BranchDeletedAt != nil {
		output.Println("")
		output.PrintWarning("Branch deleted — pushes are not deploying.")
		output.Printf("The %s branch was deleted on %s %s.\n",
			derefString(link.Branch), derefString(link.Repo), formatUTCTime(link.BranchDeletedAt))
		output.Println("This agent is still linked, and pushes will not deploy until that branch exists again.")
		output.Println("Recreate it and push — the link is kept, so deploys resume with nothing to set up again.")
	}
	// A third way a link deploys nothing, and the one that is a choice rather
	// than a fault: independent of the two above, so it prints beside them. Its
	// remedy names the agent, because a pause is turned off per agent.
	if link.AutoDeployPausedAt != nil {
		output.Println("")
		output.PrintWarning("Auto-deploy paused since %s — pushes are not deploying.", formatUTCTime(link.AutoDeployPausedAt))
		output.Printf("Run 'afy github resume %s' to turn it back on. The link is kept, and 'afy deploy' still deploys your code.\n", agentName)
	}
}

// formatWaitingPush is one line for a push waiting for the deploy in progress,
// the same words on `afy status` and `afy deployments`, and as the dashboard's
// PUSH WAITING badge says them.
func formatWaitingPush(w *api.WaitingPush) string {
	return fmt.Sprintf("%s, received %s — deploys when the deploy in progress ends",
		shortSHA(w.SHA), formatUTCTime(&w.ReceivedAt))
}

// formatPushInClone is one line for a push that is being fetched and checked
// before it becomes the agent's deployment, the same words on `afy status` and
// `afy deployments`, and as the dashboard's PUSH PREPARING badge says them. The
// control plane calls the state `push_in_clone`; a person is told what is
// happening to the push, not where.
func formatPushInClone(p *api.PushInClone) string {
	return fmt.Sprintf("%s, since %s — becomes the next deployment when it is ready",
		shortSHA(p.SHA), formatUTCTime(&p.Since))
}

// shortSHA is the seven-character form of a commit, as the dashboard shows it.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// derefString reads a nullable server string. The API's link fields are null
// rather than "" when unset, and the difference matters for root_dir.
func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// --- RUN (manual "run now" of an agent) ---
var agentsRunCmd = &cobra.Command{
	Use:   "run <name>",
	Short: "Run an agent now",
	Long: `Trigger a one-off run of a deployed agent immediately, independent of any
cron schedule. A 'type: job' agent runs its entrypoint once; a 'type: service'
agent is sent one request to its own POST /aetherfy/run route.

When the account already has as many runs in flight as its plan allows, the run
is not refused: it is accepted and waits its turn in a line (its state is
"waiting", shown with its place in the line).

Pass input with --payload (inline JSON) or --payload-file. Use --wait to follow
the run until it ends, through the line and to the end of the run: the command
then exits 0 if the run completed and 1 if it failed or was cancelled (the reason
is printed). If the 30 minutes of the wait pass with the run still going, the
command exits 4: giving up the wait does not stop the run, and the message says
how to follow it.`,
	Example: `  # Run an agent and return immediately
  afy run nightly-report

  # Run with a JSON payload and wait for the result
  afy run nightly-report --payload '{"date":"2026-07-17"}' --wait`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsRun,
}

var (
	runPayload     string
	runPayloadFile string
	runWait        bool
)

func init() {
	agentsRunCmd.Flags().StringVarP(&runPayload, "payload", "p", "", "JSON payload to pass to the run")
	agentsRunCmd.Flags().StringVarP(&runPayloadFile, "payload-file", "f", "", "Read the JSON payload from a file")
	agentsRunCmd.Flags().BoolVar(&runWait, "wait", false, "Follow the run until it ends (exit 0 completed, 1 failed or cancelled, 4 still going when the wait gave up)")
}

// parseRunPayload resolves the run payload from --payload / --payload-file
// (mutually exclusive). Returns nil when neither is set — the run body's
// payload field is then omitted.
func parseRunPayload() (map[string]interface{}, error) {
	if runPayload != "" && runPayloadFile != "" {
		return nil, fmt.Errorf("specify only one of --payload or --payload-file")
	}
	var raw []byte
	switch {
	case runPayload != "":
		raw = []byte(runPayload)
	case runPayloadFile != "":
		data, err := os.ReadFile(runPayloadFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read payload file: %w", err)
		}
		raw = data
	default:
		return nil, nil
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("invalid JSON payload: %w", err)
	}
	return payload, nil
}

func runAgentsRun(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}
	name := args[0]

	payload, err := parseRunPayload()
	if err != nil {
		return refuse("%v", err)
	}

	sp := output.NewSpinner(fmt.Sprintf("Starting run of '%s'...", name))
	sp.Start()
	client := api.NewClient()
	resp, err := client.RunAgent(name, payload)
	sp.Stop()
	if err != nil {
		return printAgentActionError("Failed to run agent", err)
	}

	// --json: the run that was started is the result; with --wait the run is
	// still followed (on stderr) and the exit code carries how it ended.
	if err := output.Result(resp); err != nil {
		return err
	}

	printRunAccepted(resp)
	output.KeyValue("Run ID", resp.DeploymentID)
	output.KeyValue("Version", fmt.Sprintf("v%d", resp.Version))
	output.Println("")

	if runWait {
		return followRun(client, name, resp.DeploymentID, newRunWatchClock())
	}
	output.Printf("Follow it with: afy logs %s --run %s\n", name, resp.DeploymentID)
	return nil
}

// printRunAccepted says what became of the run the control plane accepted: it
// started, or the account's runs in flight are at their limit and it waits in the
// line, at the place the answer gives ("✓ Run accepted; waiting for a slot (#3 in
// line)."). The status is the server's; "waiting" is the one value that changes
// the sentence.
func printRunAccepted(resp *api.RunAgentResponse) {
	if strings.EqualFold(resp.Status, "waiting") {
		output.PrintSuccess("Run accepted; waiting for a slot%s.", inLine(resp.Position))
		return
	}
	output.PrintSuccess("Run started.")
}

// --- RUNS (scheduled + manual run history) ---
var agentsRunsCmd = &cobra.Command{
	Use:   "runs <name>",
	Short: "Show run history for an agent",
	Long: `List recent runs of an agent, newest first: the ones its schedule started, the
ones started by hand, and the ones another agent spawned on it. The Trigger column says
which, and a spawned run names the agent that spawned it.`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsRuns,
}

var runsLimit int

func init() {
	agentsRunsCmd.Flags().IntVar(&runsLimit, "limit", 20, "Maximum number of runs to show (max 100)")
}

func runAgentsRuns(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}
	return printAgentRuns(api.NewClient(), args[0])
}

// printAgentRuns renders one agent's run history. Takes the client so a test
// can point it at a server of its own, the same seam `afy status` has.
func printAgentRuns(client *api.Client, name string) error {
	sp := output.NewSpinner("Fetching run history...")
	sp.Start()
	runs, err := client.ListAgentRuns(name, api.RunsQuery{Limit: runsLimit})
	sp.Stop()
	if err != nil {
		return printAgentActionError("Failed to list runs", err)
	}

	if output.IsJSON() {
		return output.JSON(runs)
	}
	if len(runs) == 0 {
		output.PrintInfo("No runs found for '%s'.", name)
		return nil
	}

	table := output.Table([]string{"When", "Trigger", "State", "Release", "Duration", "Run ID"})
	for i := range runs {
		r := runs[i]
		table.Append([]string{
			// UTC, MARKED, the instant `--json` prints. The table used to print
			// local time with no zone next to a JSON that says UTC, so the same
			// run read two hours apart (benchmark runs 3 and 4).
			formatUTCTime(&r.CreatedAt),
			formatRunTrigger(r),
			formatRunState(r.State, r.Position),
			formatReleaseVersion(r.ReleaseVersion),
			formatRunDuration(r.DurationSeconds),
			r.ID,
		})
	}
	table.Render()

	output.Println("")
	output.Dim.Printf("Total: %d run(s)\n", len(runs))
	return nil
}

// formatRunTrigger is the Trigger cell: the run's trigger, and for a spawned run the agent
// that spawned it ("spawn (by reporter)"; by its id when that agent's row is gone).
func formatRunTrigger(r api.AgentRun) string {
	if r.TriggerSource != "spawn" || r.SpawnedBy == nil {
		return r.TriggerSource
	}
	if r.SpawnedBy.Name != nil && *r.SpawnedBy.Name != "" {
		return fmt.Sprintf("spawn (by %s)", *r.SpawnedBy.Name)
	}
	return fmt.Sprintf("spawn (by %s)", r.SpawnedBy.ID)
}

// --- SCHEDULE (pause / resume a cron schedule) ---
var agentsScheduleCmd = &cobra.Command{
	Use:   "schedule",
	Short: "Manage an agent's cron schedule",
	Long:  "Pause or resume the cron schedule of an agent.",
}

var agentsSchedulePauseCmd = &cobra.Command{
	Use:   "pause <name>",
	Short: "Pause an agent's cron schedule",
	Long: `Pause an agent's cron schedule: no scheduled runs fire until you resume.
Manual runs ('afy run') are unaffected. Idempotent.`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsSchedulePause,
}

var agentsScheduleResumeCmd = &cobra.Command{
	Use:   "resume <name>",
	Short: "Resume a paused cron schedule",
	Long: `Resume a paused cron schedule. The next run is recomputed from now —
occurrences that elapsed while paused are skipped, never backfilled. Idempotent.`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsScheduleResume,
}

func runAgentsSchedulePause(cmd *cobra.Command, args []string) error {
	return runScheduleToggle(args[0], true)
}

func runAgentsScheduleResume(cmd *cobra.Command, args []string) error {
	return runScheduleToggle(args[0], false)
}

// runScheduleToggle drives both schedule pause and resume — they share the same
// auth, spinner, response shape ({cron_paused, cron_next_run_at, changed}), and
// idempotent "already paused/live" messaging.
func runScheduleToggle(name string, pause bool) error {
	if err := checkAuth(); err != nil {
		return err
	}

	verb := "Resuming"
	if pause {
		verb = "Pausing"
	}
	sp := output.NewSpinner(fmt.Sprintf("%s schedule for '%s'...", verb, name))
	sp.Start()

	client := api.NewClient()
	var resp *api.ScheduleStateResponse
	var err error
	if pause {
		resp, err = client.PauseSchedule(name)
	} else {
		resp, err = client.ResumeSchedule(name)
	}
	sp.Stop()

	if err != nil {
		return printAgentActionError("Failed to update schedule", err)
	}

	if output.IsJSON() {
		return output.JSON(resp)
	}

	switch {
	case resp.NoOp:
		state := "live"
		if resp.CronPaused {
			state = "paused"
		}
		output.PrintInfo("Schedule for '%s' is already %s.", name, state)
	case resp.CronPaused:
		output.PrintSuccess("Schedule for '%s' paused.", name)
	default:
		output.PrintSuccess("Schedule for '%s' resumed.", name)
	}

	output.KeyValue("Paused", fmt.Sprintf("%v", resp.CronPaused))
	if resp.CronPaused {
		output.KeyValue("Next run", "(paused)")
	} else {
		output.KeyValue("Next run", formatUTCTime(resp.CronNextRunAt))
	}
	return nil
}

func init() {
	// AGENTS ARE THE DEFAULT NOUN — these register at the ROOT, not under an
	// `agents` group. See the note above the registrations in cmd/root.go.
	//
	// Grouped only for `afy --help`: with ~twenty top-level verbs an ungrouped
	// list is a wall. GroupID is presentation and nothing branches on it.
	for _, c := range []*cobra.Command{
		agentsCreateCmd, agentsDeleteCmd, agentsStopCmd, agentsStartCmd,
		agentsArchiveCmd, agentsRestoreCmd, agentsCancelCmd,
		agentsUpdateCmd, agentsAccessCmd,
	} {
		c.GroupID = groupAgentLifecycle
	}
	for _, c := range []*cobra.Command{
		agentsListCmd, agentsStatusCmd, agentsDiffCmd,
		agentsRunCmd, agentsRunsCmd, agentsScheduleCmd,
	} {
		c.GroupID = groupAgentOps
	}

	// ONE AddCommand PER LINE, AND DO NOT "TIDY" THESE INTO THE LOOPS ABOVE.
	// aetherfy-dashboard/docs-site parses this file STATICALLY to extract the
	// published CLI surface (scripts/lib/cli-surface.mjs matches
	// `x.AddCommand(y)` and follows the variable y). Registered from a loop the
	// call passes the loop VARIABLE rather than a named command, the extractor
	// cannot follow it, and the command becomes invisible to the docs guard —
	// measured at 2 extracted command paths instead of 48, with no error from
	// the extractor. The grouping loops are fine because GroupID is not parsed.
	//
	// The loop form is deliberately not spelled out here. This package's own
	// guard counts literal registration calls, and a comment quoting one would
	// be counted as a registration; it cost a red run to find that out.
	rootCmd.AddCommand(agentsListCmd)
	rootCmd.AddCommand(agentsCreateCmd)
	rootCmd.AddCommand(agentsDeleteCmd)
	rootCmd.AddCommand(agentsStopCmd)
	rootCmd.AddCommand(agentsStartCmd)
	rootCmd.AddCommand(agentsArchiveCmd)
	rootCmd.AddCommand(agentsRestoreCmd)
	rootCmd.AddCommand(agentsCancelCmd)
	rootCmd.AddCommand(agentsStatusCmd)
	rootCmd.AddCommand(agentsUpdateCmd)
	rootCmd.AddCommand(agentsDiffCmd)
	rootCmd.AddCommand(agentsRunCmd)
	rootCmd.AddCommand(agentsRunsCmd)
	rootCmd.AddCommand(agentsScheduleCmd)
	rootCmd.AddCommand(agentsAccessCmd)

	// `schedule` KEEPS ITS SUBCOMMANDS. Flattening removes the group around the
	// DEFAULT noun; it does not flatten every group. pause/resume are two verbs
	// on one object and `afy pause` would mean the agent, not its schedule.
	agentsScheduleCmd.AddCommand(agentsSchedulePauseCmd)
	agentsScheduleCmd.AddCommand(agentsScheduleResumeCmd)
}

// --- UPDATE ---
var agentsUpdateCmd = &cobra.Command{
	Use:   "update <name>",
	Short: "Rename an agent, move it to another workspace, or set its description",
	Long: `Change what the platform owns about an agent: its name, the workspace it
lives in, and its description. How it runs (runtime, memory, regions, ...) is
aetherfy.yaml's, and only a deploy changes that.

--name renames the agent. Its address does not change, and the folders linked
to it keep deploying to it: a link names the agent by id. Code that calls the
agent by its old name stops finding it.

--workspace moves the agent to another workspace. A MOVE REDEPLOYS the agent,
so its key reaches the new workspace at once (for a task, from its next run); if
it cannot be redeployed, the move is refused and says why. Its conversation history stays in the old
workspace. A move asks first, and lists what it changes: the agent's own level
in the old workspace is cleared, its secrets switch is turned off, a grant to the
new home is dropped, and its other grants are kept (named with their levels); it
no longer reaches the old workspace unless it is granted there. --yes skips the
question, not the list (it goes to stderr), and is required when stdin is not a
terminal (an agent already in that workspace has nothing to confirm).

At least one flag is required; flags not given are left unchanged.`,
	Example: `  # Rename the agent
  afy update my-agent --name invoice-parser

  # Move it to another workspace (it is redeployed there)
  afy update my-agent --workspace invoice-pipeline

  # Set the description
  afy update my-agent --description "Parses inbound invoices"`,
	Args: cobra.ExactArgs(1),
	RunE: runAgentsUpdate,
}

var (
	agentUpdateName        string
	agentUpdateWorkspace   string
	agentUpdateDescription string
	agentUpdateYes         bool
)

func init() {
	agentsUpdateCmd.Flags().StringVar(&agentUpdateName, "name", "", "Rename the agent")
	agentsUpdateCmd.Flags().StringVar(&agentUpdateWorkspace, "workspace", "", "Move the agent to this workspace (redeploys it)")
	agentsUpdateCmd.Flags().StringVarP(&agentUpdateDescription, "description", "d", "", "Set the agent's description")
	agentsUpdateCmd.Flags().BoolVarP(&agentUpdateYes, "yes", "y", false, "Move without asking (the list of what the move changes is still shown)")
}

func runAgentsUpdate(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	name := args[0]
	nameChanged := cmd.Flags().Changed("name")
	wsChanged := cmd.Flags().Changed("workspace")
	descChanged := cmd.Flags().Changed("description")

	if !nameChanged && !wsChanged && !descChanged {
		return refuse("Specify at least one of --name <new>, --workspace <name> or --description <text>")
	}
	if nameChanged && agentUpdateName == "" {
		return refuse("--name needs the agent's new name")
	}
	if wsChanged && agentUpdateWorkspace == "" {
		return refuse("--workspace needs the name of the workspace to move the agent to")
	}

	client := api.NewClient()

	// A move asks first (confirmMove), unless the agent already lives there.
	var moveAsk destructiveAsk
	if wsChanged {
		moveAsk = destructiveAsk{
			action: fmt.Sprintf("moves agent '%s' to workspace '%s'", name, agentUpdateWorkspace),
			prompt: "Move the agent? [y/N]: ",
			accept: yesAnswer,
		}
	}

	// THE MOVE FIRST: it is the step most likely to be refused (a frozen
	// account, a paused agent, regions outside the new workspace), and a
	// refused move then leaves everything as it was. The rename and the
	// description follow, addressing the agent by the id the move answered
	// with, so the order of the two cannot lose track of it.
	target := name
	var moved *api.AgentMove
	if wsChanged {
		deps := moveConfirmDeps{
			client: client, yes: agentUpdateYes, interactive: stdinIsTerminal(),
			ask: moveAsk, prompter: newPrompter(), errOut: os.Stderr,
		}
		if err := confirmMove(deps, name, agentUpdateWorkspace); err != nil {
			return err
		}
		sp := output.NewSpinner(fmt.Sprintf("Moving agent '%s' to workspace '%s'...", name, agentUpdateWorkspace))
		sp.Start()
		move, err := client.MoveAgent(name, agentUpdateWorkspace)
		sp.Stop()
		if err != nil {
			return printRefusal("Failed to move agent", err)
		}
		printAgentMove(move)
		moved, target = move, move.AgentID
	}
	var updated *api.Agent

	if nameChanged || descChanged {
		if moved != nil {
			output.Println("")
		}
		req := &api.AgentUpdateRequest{}
		if nameChanged {
			req.Name = &agentUpdateName
		}
		if descChanged {
			req.Description = &agentUpdateDescription
		}
		agent, err := client.UpdateAgent(target, req)
		if err != nil {
			var apiErr *api.APIError
			if moved != nil && errors.As(err, &apiErr) && apiErr.Message != "" {
				// Exactly what happened: the move stands, the rest does not.
				output.PrintAPIError(apiErr.StatusCode, apiErr.Code, fmt.Sprintf("Agent '%s' moved to workspace '%s'; %s refused: %s",
					moved.Agent, moved.Workspace.Name, updatedWhat(nameChanged, descChanged), apiErr.Message))
				return &printedError{err}
			}
			return printRefusal("Failed to update agent", err)
		}
		updated = agent
		output.PrintSuccess("Agent '%s' updated.", agent.Name)
		output.KeyValue("Name", agent.Name)
		if agent.Description != "" {
			output.KeyValue("Description", agent.Description)
		}
		printWarnings(agent.Warnings)
		if nameChanged {
			printRenameNote(agent)
		}
	}
	return output.Result(map[string]interface{}{"move": moved, "agent": updated})
}

// moveConfirmDeps is everything confirmMove touches outside itself, passed whole and never
// defaulted: the API client, whether --yes was given, whether a person can answer, the
// question, the prompter that reads the answer, and where the list goes.
type moveConfirmDeps struct {
	client      *api.Client
	yes         bool
	interactive bool
	ask         destructiveAsk
	prompter    *prompter
	errOut      io.Writer
}

// confirmMove shows what the move changes and asks. The list is a warning, never a
// refusal: a lookup that fails is said and the question is still asked. An agent
// already in the target workspace has nothing to confirm (the move answers
// "nothing changed"), so that is checked FIRST, before nobody-can-answer refuses.
// --yes skips the question, not the list (stderr). With no terminal and no --yes
// the move is refused (exit 2) before anything is changed: the one read above it
// sends nothing.
func confirmMove(d moveConfirmDeps, agent, to string) error {
	var lines []string
	access, err := d.client.GetAgentAccess(agent)
	switch {
	case err != nil:
		lines = []string{fmt.Sprintf("Could not read what the move changes: %v", err)}
	case access.OwnWorkspace == to:
		return nil
	default:
		lines = moveConsequences(access, to)
	}
	if err := refuseUnconfirmable(d.yes, d.interactive, d.ask.action, d.ask.skip()); err != nil {
		return err
	}
	if d.yes {
		for _, l := range lines {
			output.Warning.Fprintln(d.errOut, l)
		}
		return nil
	}
	d.ask.warn = lines
	return askToConfirm(d.ask, d.prompter)
}

func updatedWhat(name, description bool) string {
	switch {
	case name && description:
		return "rename and description"
	case name:
		return "rename"
	default:
		return "description"
	}
}

// printAgentMove says where the agent lives now and what the move redeployed.
func printAgentMove(m *api.AgentMove) {
	if m.NoOp {
		output.PrintInfo("Agent '%s' already lives in workspace '%s'. Nothing changed.", m.Agent, m.Workspace.Name)
		return
	}
	output.PrintSuccess("Agent '%s' moved from workspace '%s' to '%s'.", m.Agent, m.PreviousWorkspace.Name, m.Workspace.Name)
	if m.Redeployed && m.Deployment != nil {
		output.KeyValue("Redeploy", fmt.Sprintf("version %d (deployment %s)", m.Deployment.Version, m.Deployment.ID))
		// The move's warnings sit INSIDE the answer, on the redeploy it started.
		printWarnings(m.Deployment.Warnings)
		output.Println("Run 'afy logs " + m.Agent + "' to follow it.")
	} else {
		output.Dim.Println("  It had no release serving, so nothing was redeployed; its next deploy runs in the new workspace.")
	}
	output.Dim.Printf("  Its conversation history stays in workspace '%s'.\n", m.PreviousWorkspace.Name)
}

// --- DIFF (preview what `afy deploy` would change) ---
var agentsDiffCmd = &cobra.Command{
	Use:   "diff",
	Short: "Preview what `afy deploy` would change",
	Long: `Compare the local aetherfy.yaml with the configuration of the agent this
folder is linked to (.aetherfy/agent.json), and print what 'afy deploy' would
change:

  ~ field: old → new   would change
  + field: value       would set (currently unset)
  - field              would unset (declared null)
  = field: value       no change

A deploy applies the whole file: a field the file leaves out takes its
DEFAULT, shown with "(default)", never the value the agent had before.

--target picks among the folder's linked agents (default: "default").
Exits non-zero when there are changes, so it's usable as a CI gate.`,
	Args: cobra.NoArgs,
	RunE: runAgentsDiff,
}

var (
	diffPath   string
	diffTarget string
)

func init() {
	agentsDiffCmd.Flags().StringVarP(&diffPath, "path", "p", ".", "Project directory containing aetherfy.yaml")
	agentsDiffCmd.Flags().StringVar(&diffTarget, "target", link.DefaultTarget, "Which of the folder's linked agents to compare with")
}

func runAgentsDiff(cmd *cobra.Command, args []string) error {
	if err := checkAuth(); err != nil {
		return err
	}

	// Parse the local aetherfy.yaml into a map (NOT the typed struct) so the
	// declared / omitted / explicit-null distinction survives.
	absPath, err := filepath.Abs(diffPath)
	if err != nil {
		return err
	}
	localPath := filepath.Join(absPath, "aetherfy.yaml")
	data, err := os.ReadFile(localPath)
	if err != nil {
		output.PrintError("Could not read %s: %v", localPath, err)
		return shown(err)
	}
	var local map[string]interface{}
	if err := yaml.Unmarshal(data, &local); err != nil {
		output.PrintError("Invalid aetherfy.yaml: %v", err)
		return shown(err)
	}
	// A key `afy deploy` would refuse is not a change to preview: shown as
	// "+ schedul: ..." it would read as a field the deploy is about to set.
	// Nor is a key the platform owns (name:, description:, workspace:).
	if err := archive.CheckConfigKeys(data); err != nil {
		output.PrintError("%v", err)
		return shown(err)
	}

	client := api.NewClient()
	agent, err := resolveLinkedAgent(client, absPath, diffTarget, false)
	if err != nil {
		return printRefusal("", err)
	}
	serverYAML, err := client.GetAgentYAML(agent.ID)
	if err != nil {
		if isNotDeployed(err) {
			// Nothing released yet, so nothing to compare with: said plainly,
			// not as a 404.
			output.PrintError("%s", noReleaseYet(agent.Name))
			os.Exit(1)
		}
		return printRefusal("Failed to fetch the configuration of '"+agent.Name+"'", err)
	}
	var server map[string]interface{}
	if err := yaml.Unmarshal(serverYAML, &server); err != nil {
		output.PrintError("Control plane returned invalid YAML: %v", err)
		return shown(err)
	}

	diffs := yamldiff.Diff(local, server)
	printAgentDiff(agent.Name, diffs)
	if err := output.Result(diffJSON(agent.Name, diffs)); err != nil {
		return err
	}

	// CI-friendly: non-zero exit when a deploy would change something.
	if yamldiff.HasChanges(diffs) {
		os.Exit(1)
	}
	return nil
}

// diffJSON is `afy diff --json`: every field the deploy would touch or leave,
// and whether any would change (the exit code says the same).
func diffJSON(agent string, diffs []yamldiff.FieldDiff) map[string]interface{} {
	kinds := map[yamldiff.Kind]string{yamldiff.NoOp: "unchanged", yamldiff.Change: "change", yamldiff.Add: "add", yamldiff.Clear: "clear"}
	fields := make([]map[string]interface{}, 0, len(diffs))
	for _, d := range diffs {
		fields = append(fields, map[string]interface{}{
			"key": d.Key, "kind": kinds[d.Kind], "current": d.Current, "declared": d.Declared, "defaulted": d.Defaulted,
		})
	}
	return map[string]interface{}{"agent": agent, "changes": yamldiff.HasChanges(diffs), "fields": fields}
}

// printAgentDiff renders the diff with the project's color scheme.
func printAgentDiff(name string, diffs []yamldiff.FieldDiff) {
	output.Header(fmt.Sprintf("Diff for agent: %s", name))
	output.Println("")
	for _, d := range diffs {
		declared := d.Declared
		if d.Defaulted {
			declared += " (default)"
		}
		switch d.Kind {
		case yamldiff.Change:
			line := fmt.Sprintf("~ %s: %s → %s", d.Key, d.Current, declared)
			// runtime is immutable post-create (the deploy rejects a change
			// with RUNTIME_IMMUTABLE) — flag it so the preview isn't misleading.
			if d.Key == "runtime" {
				output.Red.Printf("%s  (immutable — deploy will reject)\n", line)
			} else {
				output.Yellow.Println(line)
			}
		case yamldiff.Add:
			output.Green.Printf("+ %s: %s\n", d.Key, declared)
		case yamldiff.Clear:
			output.Red.Printf("- %s  (clear; currently %s)\n", d.Key, d.Current)
		case yamldiff.NoOp:
			output.Dim.Printf("= %s: %s\n", d.Key, declared)
		}
	}
	output.Println("")
	if yamldiff.HasChanges(diffs) {
		output.PrintInfo("Run 'afy deploy' to apply these changes.")
	} else {
		output.PrintSuccess("No changes — local aetherfy.yaml matches the agent's current state.")
	}
}

// formatDegradedTag renders the inline DEGRADED health marker shared by the
// agents-list and deployments tables (REVIEW_FAQ §63). Empty string when not
// degraded. Health is a SEPARATE trailing marker — it never replaces the
// status/state value, which keeps its enum (running/active); DEGRADED is not a
// status. Single source so the dashboard and both CLI tables stay identical.
func formatDegradedTag(isDegraded bool, regionsReady, regionsTotal int) string {
	if !isDegraded {
		return ""
	}
	return output.Warning.Sprintf("⚠ DEGRADED %d/%d", regionsReady, regionsTotal)
}

// formatRegions renders an agent's region footprint for the list table and the
// status view. ONE formatter so the two surfaces cannot drift, the same reason
// formatDegradedTag is shared.
//
// An agent with no ACTIVE deployment has no footprint yet, and the server sends
// an empty list for it. That renders as "—" rather than "": a blank cell is
// what the old phantom `Region` field produced for EVERY agent, and it read as
// a broken column instead of as "nothing deployed".
func formatRegions(regions []string) string {
	if len(regions) == 0 {
		return "—"
	}
	return strings.Join(regions, ", ")
}

// printRenameNote says what a rename did to the address, and says nothing
// when there is no address.
//
// CONDITIONAL, and that is the point. The note printed on EVERY rename,
// including agents that have never deployed and so have no address to
// preserve. Telling someone their URL is unchanged when they have no URL is
// noise at best; at worst it implies one exists and they go looking.
//
// The label is minted at FIRST DEPLOY from the name as it stands then, so
// there is a rule to teach rather than a caveat to bury: rename before the
// first deploy and the address follows; rename after and it is frozen.
// Printing the actual address makes the drift visible in the same breath as
// the rename, instead of leaving it to be discovered later.
//
// THE DASHBOARD ADDRESS DOES NOT MOVE EITHER. From 2026-09-03 the dashboard
// addressed each agent by NAME (/dashboard/agents/{name}), so a rename moved
// that address and "links keep working" was a broader promise than this note
// could keep. Since 2026-10-10 the dashboard addresses each agent by its ID
// (/dashboard/agents/{id}; the owner's rule: ids for every internal reference,
// names only for people and the public API), and a rename changes no id. So
// the sentence below holds for every address an agent has, and an agent with
// no public URL (a draft, a scheduled task) has no address a rename could
// move, which is why it is right for this note to print nothing for it.
func printRenameNote(a *api.Agent) {
	if a == nil || a.URL == "" {
		return
	}
	output.Println("")
	output.Info.Printf("ℹ This agent stays at %s\n", a.URL)
	output.Dim.Printf("  Renaming does not move it. The address was fixed at first deploy,\n")
	output.Dim.Printf("  so existing integrations, links and webhooks keep working.\n")
}

// formatAgentURL renders the URL column: the bare host, since every agent URL
// is https and the scheme costs eight characters of a table that is already
// wide. `afy status` prints the full URL — that is the one to copy.
//
// "—" means the server gave no address: a draft, a scheduled task (which serves
// nothing), or any agent before the edge is live. The rule lives there, not
// here.
func formatAgentURL(url string) string {
	if url == "" {
		return "—"
	}
	return strings.TrimPrefix(url, "https://")
}

// formatDeploymentState renders the State column value for the rollback
// deployment-history table. It appends "(current)" to the live-serving
// deployment (state == "active") so the user can see which version they'd be
// rolling back FROM — surface parity with the dashboard's "→ CURRENT" marker
// (lowercase to match CLI tone). Non-active states pass through unchanged.
func formatDeploymentState(state string) string {
	if state == "active" {
		return state + " (current)"
	}
	return state
}

// printAgentActionError prints the server error for a run/schedule action plus
// an actionable hint for the CP-4 cron/run-now error codes. Unknown codes fall
// through to the plain server message (already actionable). Never special-cases
// HTTP 502 — a bare 502 is edge infra, handled generically like the rest of the
// CLI.
func printAgentActionError(prefix string, err error) error {
	shownErr := printRefusal(prefix, err)
	apiErr, ok := err.(*api.APIError)
	if !ok || output.IsJSON() {
		return shownErr
	}
	switch apiErr.Code {
	case "AGENT_NOT_DEPLOYED":
		output.PrintInfo("Deploy it first: afy deploy")
	case "AGENT_SCHEDULE_NOT_SET":
		output.PrintInfo("Add `schedule:` to aetherfy.yaml and push (afy deploy).")
	}
	return shownErr
}

// formatRunState colorizes a run's deployment state for the runs table:
// COMPLETED green, FAILED red, in-flight (queued/building/deploying/active/
// running) yellow — matching the deployments colorizer's intent.
//
// A run WAITING in the account's line is yellow too, and says its place when the
// answer carries one: "waiting (#3 in line)". A CANCELLED run is dim, not red: it
// was stopped from outside, which is how a superseded or an archived release ends
// (formatDeployState dims those), where a failed run is the one that broke. The
// sentence saying why it was cancelled is the run's error_message, printed where a
// run's message is (formatAgentLastRun, `afy run --wait`).
func formatRunState(state string, position *int) string {
	switch strings.ToLower(state) {
	case "completed":
		return output.Success.Sprint("completed")
	case "failed", "error":
		return output.Error.Sprint("failed")
	case "waiting":
		return output.Warning.Sprint("waiting" + inLine(position))
	case "cancelled":
		return output.Dim.Sprint("cancelled")
	case "queued", "building", "deploying", "active", "running", "awaiting_message":
		// awaiting_message: the run is alive and waiting for a message (its
		// receive()); 'afy messages send' sends it one.
		return output.Warning.Sprint(state)
	default:
		return state
	}
}

// inLine is " (#3 in line)" for a run's place in the line, "" when the answer
// carries none.
func inLine(position *int) string {
	if position == nil {
		return ""
	}
	return fmt.Sprintf(" (#%d in line)", *position)
}

// formatReleaseVersion renders the release a run executed as `afy deployments`
// numbers it; a dash when the server recorded none.
func formatReleaseVersion(v *int) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("v%d", *v)
}

// formatRunDuration renders a run's duration; nil (a run still in flight, or one
// with no machine timing yet) shows a dash.
func formatRunDuration(seconds *float64) string {
	if seconds == nil {
		return "-"
	}
	return output.FormatDuration(int(*seconds))
}

// formatUTCTime renders a timestamp in UTC with an explicit label — schedules
// are evaluated in UTC, so next/last-run times are shown in UTC to match. "-"
// for a nil time.
func formatUTCTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04") + " UTC"
}

// formatLastTick renders what a schedule last DID -- a colored
// fired/skipped/missed badge plus a relative timestamp -- which is not how a run
// went (formatAgentLastRun). Reads as "never" when the schedule has not fired.
func formatLastTick(a api.Agent) string {
	if a.CronLastStatus == "" && a.CronLastRunAt == nil {
		return "never"
	}
	badge := formatCronStatusBadge(a.CronLastStatus)
	if a.CronLastRunAt != nil {
		return fmt.Sprintf("%s (%s)", badge, relativeTime(*a.CronLastRunAt))
	}
	return badge
}

// formatListLastRun renders the Last Run cell of `afy list`: the last run's
// outcome and how long ago it started ("failed, 2m ago"), and the schedule's
// decision only when it did not start a run, labelled as a tick on a second
// line of the cell ("tick skipped (5m ago)"). The column used to hold that
// decision alone, so a failed run read "fired" under a header that says run
// (benchmark run 4, N1). The reason a run failed is `afy status`'s to print;
// a table cell is not the place for a traceback's last line. Empty for an
// agent with neither a run nor a schedule.
func formatListLastRun(a api.Agent) string {
	if a.LastRun == nil && a.CronSchedule == "" {
		return ""
	}
	cell := "never"
	if a.LastRun != nil {
		// The agent's last_run carries no place in the line (the contract gives
		// `position` to the run rows and the run itself), so a waiting last run
		// reads "waiting" here; `afy runs` has its place.
		cell = fmt.Sprintf("%s, %s", formatRunState(a.LastRun.State, nil), relativeTime(a.LastRun.CreatedAt))
	}
	if a.CronLastStatus != "" && !strings.EqualFold(a.CronLastStatus, "fired") {
		cell = fmt.Sprintf("%s\ntick %s", cell, formatLastTick(a))
	}
	return cell
}

// formatAgentLastRun renders an agent's most recent run for `afy status`:
// its state, the server's reason when it failed or was cancelled, and how long
// ago it started -- "failed (run exited with code 1), 2m ago", "cancelled (<the
// server's sentence>), 2m ago". "never" when it has not run.
func formatAgentLastRun(r *api.LastRun) string {
	if r == nil {
		return "never"
	}
	state := formatRunState(r.State, nil)
	if (strings.EqualFold(r.State, "failed") || strings.EqualFold(r.State, "cancelled")) && r.ErrorMessage != "" {
		state = fmt.Sprintf("%s (%s)", state, r.ErrorMessage)
	}
	// A failed run's code after its sentence: the contract a script switches on.
	if strings.EqualFold(r.State, "failed") && r.FailureCode != "" {
		state = fmt.Sprintf("%s [%s]", state, r.FailureCode)
	}
	return fmt.Sprintf("%s, %s", state, relativeTime(r.CreatedAt))
}

// formatCronStatusBadge colorizes a cron_last_status value:
// fired green, skipped yellow, missed red.
func formatCronStatusBadge(status string) string {
	switch strings.ToLower(status) {
	case "fired":
		return output.Success.Sprint("fired")
	case "skipped":
		return output.Warning.Sprint("skipped")
	case "missed":
		return output.Error.Sprint("missed")
	case "":
		return "-"
	default:
		return status
	}
}

// relativeTime renders a coarse "Nx ago" for the last-run column.
func relativeTime(t time.Time) string {
	d := time.Since(t)
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// formatStatus adds color to status strings
func formatStatus(status string) string {
	switch strings.ToLower(status) {
	case "running", "active", "healthy":
		return output.Green.Sprint(status)
	case "pending", "deploying", "building", "archiving":
		return output.Yellow.Sprint(status)
	case "stopped", "inactive", "archived":
		// Archived agents have no Fly app provisioned (slot freed) — render in
		// the same neutral/dim tone as other non-running lifecycle states so
		// the list clearly signals "not live" without an alarming color.
		return output.Gray.Sprint(status)
	case "usage_paused":
		// D2 spend-cap pause — a friendlier label than the raw enum value, in an
		// attention color (the account hit its spend limit).
		return output.Yellow.Sprint("paused (usage limit)")
	case "error", "failed", "unhealthy":
		return output.Red.Sprint(status)
	default:
		return status
	}
}
