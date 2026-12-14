// Package factory is the boundary between the core and plugins. Every value
// sent across it is plain, JSON-serialisable data so Stage 3 can run plugins
// as processes. Host and context are local call and cancellation mechanisms,
// not payloads.
package factory

import (
	"context"
	"encoding/json"
	"time"
)

// Plugin declares the routes, ordered independent run loops, and CLI commands a plugin provides.
type Plugin struct {
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Routes   []string `json:"routes"`
	Ticks    []string `json:"ticks"`
	Commands []string `json:"commands,omitempty"`
}

// CommandOutput is emitted synchronously in write order, before the command exits.
// The emitter returns the bytes written and any write error; each command decides how to treat a failed write.
type CommandOutput struct {
	Stdout []byte `json:"stdout,omitempty"`
	Stderr []byte `json:"stderr,omitempty"`
}

// FixedZone names a zone with a constant offset in seconds east of UTC.
type FixedZone struct {
	Name          string `json:"name"`
	OffsetSeconds int    `json:"offsetSeconds"`
}

// Alert contains the text and labelled link of an alert to raise.
type Alert struct {
	Title string `json:"title"`
	Cause string `json:"cause"`
	Link  string `json:"link"`
}

// MetricsQuery selects an instant query and the label used as the result key.
type MetricsQuery struct {
	Expression string `json:"expression"`
	Label      string `json:"label"`
}

// GitHubMergedPullRequest is one merged pull request returned by search.
type GitHubMergedPullRequest struct {
	Number   int
	Title    string
	URL      string
	MergedAt time.Time
}

// Effects provides the scoped message, task and approval operations available to opted-in plugins.
type Effects interface {
	RecipientExists(recipient string) bool
	MessageExists(ctx context.Context, id string) (bool, error)
	AppendMessage(ctx context.Context, message InboxMessage) error
	ReadApprovalStatement(ctx context.Context, id string) (json.RawMessage, error)
	TaskDone(ctx context.Context, id string, since time.Time) (exists, done bool, err error)
	SpendApproval(ctx context.Context, id, requestID string) (reused bool, err error)
	ReleaseApproval(ctx context.Context, id, requestID string) error
}

// Host provides effects owned by the core for a plugin. The boolean raises
// return true for a successful raise or intentional suppression, and false for
// a retryable failure.
type Host interface {
	// GitHubMergedPullRequests searches a configured repository (identifier at
	// most 255 bytes) over an ordered window of at most three days. It rejects
	// incomplete searches or more than 1,000 results and retains search spacing
	// and the existing 16 MiB response limit. Page is 1 through 10; the boolean indicates another page.
	GitHubMergedPullRequests(ctx context.Context, repo string, from, to time.Time, page int) ([]GitHubMergedPullRequest, bool, error)
	// GitHubPullRequestFiles reads up to 300 names from a configured repository
	// (identifier at most 255 bytes) and positive PR number, retaining the 16 MiB response limit.
	// Truncated is true when three full pages are returned.
	GitHubPullRequestFiles(ctx context.Context, repo string, number int) (names []string, truncated bool, err error)
	// GitHubTranscriptSessions lists up to 100 opaque transcript IDs for a session.
	// Session IDs are 1–249 ASCII letters, digits, underscores or hyphens; cursor
	// is empty or an ID from a prior page. Next is empty on the last page.
	GitHubTranscriptSessions(ctx context.Context, session, cursor string) (ids []string, next string, err error)
	// GitHubTranscriptChunk reads at most 1 MiB at a nonnegative offset from an
	// opaque ID returned for the session and reports the current file size.
	GitHubTranscriptChunk(ctx context.Context, session, id string, offset int64) (data []byte, size int64, err error)
	// GitHubRefreshCheckout requests the core-configured checkout refresh.
	GitHubRefreshCheckout(ctx context.Context) error
	// GitHubRequestReport returns and resets the core-configured bounded request counters.
	GitHubRequestReport(ctx context.Context) (string, error)
	// ReadState reads a named state file whole, or, beyond 64 MiB, its newest lines in the last 64 MiB.
	ReadState(ctx context.Context, name string) ([]byte, error)
	// ReadStateTail reads up to max trailing bytes, repairing a missing final newline.
	ReadStateTail(ctx context.Context, name string, max int64) ([]byte, error)
	// WriteState atomically replaces a named state file with at most 4 KiB.
	WriteState(ctx context.Context, name string, content []byte) error
	// AppendState appends a JSON line of at most 1 MiB.
	AppendState(ctx context.Context, name string, v any) error
	// RemoveState removes a named state file.
	RemoveState(ctx context.Context, name string) error
	// SessionName resolves an eight-digit lowercase hexadecimal job ID.
	SessionName(ctx context.Context, id string) (string, error)
	// Metrics returns finite values from an instant query.
	Metrics(ctx context.Context, query MetricsQuery) (map[string]float64, error)
	// RaiseQuietAlert uses the exact key, unless an alert with that key was closed.
	RaiseQuietAlert(ctx context.Context, key string, alert Alert) bool
	// ListOpenAlerts returns open alerts in store order.
	ListOpenAlerts(ctx context.Context) ([]OpenAlert, error)
	// ListAlertStates returns alert keys, raise times and current openness in store order.
	ListAlertStates(ctx context.Context) ([]AlertState, error)
	// RaiseCheckedAlert raises an alert with a recovery check, preserving the
	// alert command's handling of closed alerts and errors.
	RaiseCheckedAlert(ctx context.Context, alert CheckedAlert) error
	// RaiseInvestigationAlert raises or updates an alert assigned to an investigation.
	RaiseInvestigationAlert(ctx context.Context, alert InvestigationAlert) (AlertDisposition, error)
	// Report posts to the plugin's report task; the core decides where that is.
	Report(ctx context.Context, title, body, tag string) error
	// DeliverMessage passes an inbound message to its owner. The owner commits and
	// acknowledges it, or reports a failure. A deferred message is not acknowledged
	// but does not prevent later messages from being delivered on the same stream.
	DeliverMessage(ctx context.Context, message InboundMessage) (deferred bool, err error)
	// ReadRecords returns the caller's record stream, oldest first, with one JSON value per line.
	ReadRecords(ctx context.Context) ([][]byte, error)
	// AppendRecord appends one JSON value to the caller's record stream.
	AppendRecord(ctx context.Context, record []byte) error
	// MatchApprovals returns one approval match per query, in query order,
	// from a single ledger read. It never spends or writes to the ledger. The first
	// eligible, unexpired feature approval wins; revoked and used approvals never match.
	MatchApprovals(ctx context.Context, queries []ApprovalQuery) ([]ApprovalMatch, error)
	// ListApprovalEvidence returns approvals in ledger order, including historical evidence.
	ListApprovalEvidence(ctx context.Context) ([]ApprovalEvidence, error)
	// ReadApprovalStatement returns the original signed statement, if present,
	// even after a spend. A revoked approval is not available.
	ReadApprovalStatement(ctx context.Context, id string) (json.RawMessage, error)
	// SpendApproval checks and spends an approval in one operation under the
	// caller's configured policy. A permitted repeat returns reused without
	// appending another spend. Revoked, expired and standing approvals cannot be spent.
	SpendApproval(ctx context.Context, id, requestID string) (reused bool, err error)
	// ReleaseApproval undoes a fresh spend by this request.
	ReleaseApproval(ctx context.Context, id, requestID string) error
	// RecipientExists reports whether the recipient has a local inbox.
	RecipientExists(recipient string) bool
	// MessageExists checks for a previously saved message by id.
	MessageExists(ctx context.Context, id string) (bool, error)
	// AppendMessage saves a message before waking the recipient's deliverer.
	AppendMessage(ctx context.Context, message InboxMessage) error
	// PostCard runs the core card workflow with the caller's configured identity.
	PostCard(ctx context.Context, card CardPost) (CardResult, error)
	// AppendDeskReply records a reply as the desk, not as an incoming inbox message.
	AppendDeskReply(ctx context.Context, desk, text string, at time.Time) error
	// SendThreadMessage posts as the configured actor, returning a link to the message.
	SendThreadMessage(ctx context.Context, message ThreadMessage) (string, error)
	// ArtifactsHavePreviews reports whether every requested artifact has a visible preview.
	// An empty request or an unreadable preview returns false.
	ArtifactsHavePreviews(ctx context.Context, ids []string) bool
	// WorkerSessionNames maps known worker session IDs to display names.
	WorkerSessionNames(ctx context.Context) map[string]string
	// PermanentSessions returns the names of sessions that do not belong to tasks.
	PermanentSessions() (map[string]bool, error)
	// TaskNames maps IDs, sessions and aliases to their task IDs.
	TaskNames(ctx context.Context) (map[string]string, error)
	// ListMachines returns the worker inventory in inventory order.
	ListMachines(ctx context.Context) ([]Machine, error)
	// TaskHistory resolves a task name and projects its finish, review and issue state from one snapshot.
	TaskHistory(ctx context.Context, name string, now time.Time) (TaskHistory, error)
	// ListTasks returns the task inventory in snapshot order.
	ListTasks(ctx context.Context) ([]TaskSummary, error)
	// TaskExists checks a task by its exact ID.
	TaskExists(ctx context.Context, id string) (bool, error)
	// TaskDone reports whether id is a task, and whether it is done: closed now, or marked done or cancelled after since
	// (less five minutes of clock skew), even if reopened later.
	TaskDone(ctx context.Context, id string, since time.Time) (exists, done bool, err error)
	// OpenCardsByTask returns the newest unanswered card per task. Unavailable cards are omitted.
	OpenCardsByTask(ctx context.Context) map[string]OpenTaskCard
	// TaskForPR finds the task and session linked to a pull request.
	TaskForPR(ctx context.Context, repo string, number int) (id, session string, err error)
	// TaskHasPR checks a specific task's link, with case-insensitive repository matching.
	TaskHasPR(ctx context.Context, task string, pr PullRequest) (bool, error)
	// LinkWorkerPullRequest links a verified PR only if the task still belongs to the session, and schedules unfinished PRs.
	LinkWorkerPullRequest(ctx context.Context, task, session string, pr PullRequest) error
	// EnqueuePullRequest requests reconciliation of a known PR reference.
	EnqueuePullRequest(pr PullRequest)
	// SchedulePullRequestSweep hints that a repository's linked PRs may have changed, optionally at a specific revision.
	SchedulePullRequestSweep(repo, revision string)
	// PullRequestSnapshotCursor reads a repository's merge cursor, initializing it once if absent.
	PullRequestSnapshotCursor(ctx context.Context, repo string, initial time.Time) (time.Time, error)
	// SavePullRequestSnapshots upserts one window of merges and advances its cursor atomically.
	SavePullRequestSnapshots(ctx context.Context, repo string, through time.Time, snapshots []PullRequestSnapshot) error
	// ListPullRequestSnapshots returns recorded merges in merge-time, repository and PR order.
	ListPullRequestSnapshots(ctx context.Context, since time.Time) ([]PullRequestSnapshot, error)
	// ListMergedPullRequestTasks returns the task linked to each tracked, merged PR.
	ListMergedPullRequestTasks(ctx context.Context) ([]PullRequestTask, error)
	// ListTaskIssueIDs returns each linked task's primary issue ID.
	ListTaskIssueIDs(ctx context.Context) (map[string]string, error)
	// ListPullRequestProgress reports recorded staging and deployment evidence by PR.
	ListPullRequestProgress(ctx context.Context) ([]PullRequestProgress, error)
	// PullRequestDeployed checks whether the tracker marks this merged PR as deployed.
	PullRequestDeployed(ctx context.Context, pr PullRequest) (bool, error)
	// ListWorkers reads the current session inventory, propagating failed reads.
	ListWorkers(ctx context.Context) ([]WorkerSession, error)
	// SendSessionMessage sends text to the named worker session.
	SendSessionMessage(ctx context.Context, session, text string) error
	// StartBackgroundSession requests a named worker session with an initial prompt.
	StartBackgroundSession(ctx context.Context, session BackgroundSession) (SessionStart, error)
	// TaskAreas maps task IDs to their areas.
	TaskAreas(ctx context.Context) (map[string]string, error)
	// TaskSegments classifies tasks using the given areas and current pull requests.
	// The empty key is the classification for an unknown task.
	TaskSegments(ctx context.Context, areas map[string]string) (map[string]string, error)
}

// Machine is a worker inventory entry. An empty host means the local machine.
type Machine struct {
	Name      string `json:"name"`
	Comment   string `json:"comment"`
	Host      string `json:"host"`
	Permanent bool   `json:"permanent"`
}

// TaskHistory is a task snapshot, including the revision used to resolve issues.
// A successful lookup with Found false means no task matched the name.
type TaskHistory struct {
	Found         bool       `json:"found"`
	Task          string     `json:"task"`
	Session       string     `json:"session"`
	Closed        bool       `json:"closed"`
	MergedPRs     int        `json:"merged_prs"`
	OpenIssues    int        `json:"open_issues"`
	IssuesVersion int64      `json:"issues_version"`
	FinishedAt    *time.Time `json:"finished_at"`
	Holds         []TaskHold `json:"holds"`
}

// TaskHoldKind identifies what is blocking a task.
type TaskHoldKind string

const (
	HoldOpenPRs        TaskHoldKind = "open_prs"
	HoldUnansweredCard TaskHoldKind = "unanswered_card"
	HoldDeclaredWait   TaskHoldKind = "declared_wait"
	HoldOpenIssue      TaskHoldKind = "open_issue"
	HoldNotFinished    TaskHoldKind = "not_finished"
	HoldNoFinishTime   TaskHoldKind = "no_finish_time"
	HoldLaterEvent     TaskHoldKind = "later_event"
	HoldNewWork        TaskHoldKind = "new_work"
	HoldLaterStage     TaskHoldKind = "later_stage"
)

// TaskHold carries the fields used by its kind: Count for open PRs, Until for
// declared waits, Text for issues and events, and Stage for a later stage.
// Until is the stored RFC3339 timestamp, including its original offset and precision.
type TaskHold struct {
	Kind  TaskHoldKind `json:"kind"`
	Count int          `json:"count,omitempty"`
	Until string       `json:"until,omitempty"`
	Text  string       `json:"text,omitempty"`
	Stage string       `json:"stage,omitempty"`
}

// TaskSummary identifies a task and its session in the current snapshot.
type TaskSummary struct {
	ID              string    `json:"id"`
	Session         string    `json:"session"`
	Area            string    `json:"area"`
	Closed          bool      `json:"closed"`
	Running         bool      `json:"running"`
	Blocked         bool      `json:"blocked"`
	WaitingForReply bool      `json:"waitingForReply"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// OpenTaskCard identifies an unanswered card and the content shown for it.
type OpenTaskCard struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Note  string `json:"note"`
}

// WorkerSession is an observed worker process or persisted session record.
type WorkerSession struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	State     string `json:"state"`
	Cwd       string `json:"cwd"`
	SessionID string `json:"session_id"`
	PID       int    `json:"pid"`
	StartedAt int64  `json:"started_at"`
}

// InboxMessage is a durable message for a local recipient. ReplyAgent and
// ReplyTo identify the external message being answered, when there is one.
type InboxMessage struct {
	Recipient  string    `json:"recipient"`
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Sender     string    `json:"sender"`
	Text       string    `json:"text"`
	ReplyAgent string    `json:"reply_agent,omitempty"`
	ReplyTo    string    `json:"reply_to,omitempty"`
}

// ChannelMessage is a message observed in a channel feed. A nil Shared means
// the source did not report whether the channel is shared across workspaces.
type ChannelMessage struct {
	Channel   string `json:"channel"`
	ChannelID string `json:"channel_id"`
	ID        string `json:"id"`
	ThreadID  string `json:"thread_id"`
	User      string `json:"user"`
	UserID    string `json:"user_id"`
	Text      string `json:"text"`
	Link      string `json:"link"`
	Shared    *bool  `json:"shared,omitempty"`
}

// ApprovalQuery identifies an exact feature and optionally a specific card.
// Without Proof, a nonempty Card uses the lookup's existing scoped-card rules.
type ApprovalQuery struct {
	Feature string `json:"feature"`
	Card    string `json:"card,omitempty"`
	// ID selects the last eligible matching entry for a specific approval ID, with shared grants restricted to their card.
	ID string `json:"id,omitempty"`
	// Proof requires a nonempty ID and selects the first eligible, unshared entry matching all proof constraints.
	// In this mode Card is compared exactly with the Slack timestamp, not the scoped card.
	Proof *ApprovalProof `json:"proof,omitempty"`
	// ExactScope selects the first eligible, unshared entry matching the scope,
	// optional ID, and optional exact card. Only the listed actors can match.
	ExactScope *ApprovalScope `json:"exactScope,omitempty"`
}

type ApprovalScope struct {
	Kind        string   `json:"kind"`
	Choice      string   `json:"choice,omitempty"`
	Project     string   `json:"project,omitempty"`
	Standing    bool     `json:"standing"`
	Annotations []string `json:"annotations,omitempty"`
	Actors      []string `json:"actors"`
}

type ApprovalProof struct {
	Choice string   `json:"choice"`
	Actors []string `json:"actors"`
}

// ApprovalMatch identifies the selected approval, if any. Exact ID lookups also return its provenance.
type ApprovalMatch struct {
	ID       string `json:"id"`
	Found    bool   `json:"found"`
	Actor    string `json:"actor,omitempty"`
	Card     string `json:"card,omitempty"`
	Choice   string `json:"choice,omitempty"`
	Standing bool   `json:"standing,omitempty"`
}

// ApprovalEvidence preserves provenance and separates historical evidence from an available grant.
// Available excludes revoked, spent and card-restricted grants; check ExpiresAt separately.
// Conditions contains caller-defined scope constraints.
type ApprovalEvidence struct {
	ID             string                     `json:"id"`
	Actor          string                     `json:"actor"`
	Card           string                     `json:"card"`
	Kind           string                     `json:"kind"`
	Feature        string                     `json:"feature"`
	ScopedStanding bool                       `json:"scoped_standing"`
	Standing       bool                       `json:"standing,omitempty"` // a standing line in either form, never a card press
	ExpiresAt      *time.Time                 `json:"expires_at,omitempty"`
	Available      bool                       `json:"available"`
	Conditions     map[string]json.RawMessage `json:"conditions,omitempty"`
}

// PullRequest identifies a PR independently of a task.
type PullRequest struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

type PullRequestTask struct {
	PR   PullRequest `json:"pr"`
	Task string      `json:"task"`
}

type PullRequestMilestone struct {
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"`
	URL  string    `json:"url"`
}

type PullRequestProgress struct {
	PR         PullRequest           `json:"pr"`
	Staging    *PullRequestMilestone `json:"staging,omitempty"`
	Deployment *PullRequestMilestone `json:"deployment,omitempty"`
}

// PullRequestSnapshot is the recorded state of a merged pull request, with optional classification keys.
type PullRequestSnapshot struct {
	PR       PullRequest `json:"pr"`
	Title    string      `json:"title"`
	URL      string      `json:"url"`
	MergedAt time.Time   `json:"merged_at"`
	Groups   []string    `json:"groups,omitempty"`
}

// Card is what a posted card showed, with choices in their displayed order.
type Card struct {
	Recommend    string       `json:"recommend"`
	Choices      []CardChoice `json:"choices"`
	ApproveLabel string       `json:"approve_label"`
	Quote        string       `json:"quote"`
}

type CardChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// CardPost describes a card or informational notice and its optional quoted message.
type CardPost struct {
	Task           string `json:"task"`
	Feature        string `json:"feature"`
	Title          string `json:"title"`
	Note           string `json:"note"`
	Quote          string `json:"quote"`
	Reason         string `json:"reason"`
	Recommendation string `json:"recommendation"`
	Rationale      string `json:"rationale"`
	NeedsAnswer    bool   `json:"needs_answer"`
	Critical       bool   `json:"critical,omitempty"`
	Keep           bool   `json:"keep"`
	// Passkey makes Admin answer the card with a passkey.
	Passkey bool `json:"passkey,omitempty"`
}

// CardResult includes the posted timestamp and diagnostics from the card workflow.
type CardResult struct {
	TS string `json:"ts"`
	// Diagnostics is the card workflow's exact diagnostic output, kept as bytes for CLI compatibility.
	Diagnostics []byte `json:"diagnostics"`
}

// ThreadMessage identifies a recipient's thread, a fallback destination, and the text to post.
type ThreadMessage struct {
	Recipient   string    `json:"recipient"`
	User        string    `json:"user"`
	Destination string    `json:"destination"`
	Text        string    `json:"text"`
	At          time.Time `json:"at"`
}

// InboundMessage is the content and correlation information passed to a delivery owner.
type InboundMessage struct {
	ID        string    `json:"id"`
	From      string    `json:"from"`
	ReplyTo   string    `json:"reply_to"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// OpenAlert describes an open alert, in the store's list order.
type OpenAlert struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	Source    string `json:"source"`
	Title     string `json:"title,omitempty"`
	HasResult bool   `json:"hasResult,omitempty"`
}

// AlertState describes an alert's lifecycle for duplicate suppression.
type AlertState struct {
	Key      string    `json:"key"`
	RaisedAt time.Time `json:"raised_at"`
	Open     bool      `json:"open"`
	// InvestigationWithFinding identifies the task of an uncleared alert with a recorded finding.
	InvestigationWithFinding string `json:"investigationWithFinding,omitempty"`
	// ClearedAt, Finding and Cause describe a cleared alert with a recorded finding.
	ClearedAt *time.Time `json:"clearedAt,omitempty"`
	Finding   string     `json:"finding,omitempty"`
	Cause     string     `json:"cause,omitempty"`
}

type AlertLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type InvestigationAlert struct {
	Key       string      `json:"key"`
	Title     string      `json:"title"`
	Cause     string      `json:"cause"`
	Links     []AlertLink `json:"links"`
	CheckArgs []string    `json:"checkArgs,omitempty"`
	Task      string      `json:"task"`
	BriefPath string      `json:"briefPath"`
}

type AlertDisposition string

const (
	AlertAccepted      AlertDisposition = "accepted"
	AlertSuppressed    AlertDisposition = "suppressed"
	InvestigationEnded AlertDisposition = "investigationEnded"
)

type BackgroundSession struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
}

type SessionStart struct {
	Held bool `json:"held"`
}

// CheckedAlert is an alert with ordered labelled links and alert-check arguments.
type CheckedAlert struct {
	Key       string   `json:"key"`
	Title     string   `json:"title"`
	Cause     string   `json:"cause"`
	Links     []string `json:"links"`
	CheckArgs []string `json:"checkArgs"`
	// LogFile is a path on the core's machine (including when plugins run separately in Stage 3).
	LogFile string `json:"logFile,omitempty"`
}
