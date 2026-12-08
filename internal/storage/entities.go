package storage

// Project is a software project driven by ΦBelix, identified by its root
// path on disk.
type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	RootPath    string `json:"root_path"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// AgentRecord is a detected or configured external agent, kept for
// traceability of which tool executed what.
type AgentRecord struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Provider        string `json:"provider"`
	Executable      string `json:"executable"`
	Arguments       string `json:"arguments"` // JSON array of fixed arguments
	DetectedVersion string `json:"detected_version"`
	Status          string `json:"status"`
	// Config, Departments and Capabilities are JSON projections of the
	// declarative agent specification. No secret value is ever stored:
	// Env entries are variable names only.
	Config         string `json:"config"`
	Departments    string `json:"departments"`
	Capabilities   string `json:"capabilities"`
	Enabled        bool   `json:"enabled"`
	LastDetectedAt string `json:"last_detected_at"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// Workflow is a workflow definition attached to a project.
type Workflow struct {
	ID         string `json:"id"`
	ProjectID  string `json:"project_id"`
	Name       string `json:"name"`
	Definition string `json:"definition"` // JSON workflow definition
	CreatedAt  string `json:"created_at"`
}

// WorkflowRun is one execution of a workflow, tracking its current state.
type WorkflowRun struct {
	ID           string `json:"id"`
	WorkflowID   string `json:"workflow_id"`
	ProjectID    string `json:"project_id"`
	CurrentState string `json:"current_state"`
	Status       string `json:"status"` // pending | running | awaiting_approval | completed | failed | cancelled | interrupted
	StartedAt    string `json:"started_at"`
	UpdatedAt    string `json:"updated_at"`
	OwnerID      string `json:"owner_id"` // unique token of the executing process attempt
	PID          int    `json:"pid"`
	Error        string `json:"error"`
	Feedback     string `json:"feedback"` // revision instructions consumed once by the next attempt
	FinishedAt   string `json:"finished_at"`
	Options      string `json:"options"` // JSON object, e.g. {"no_skill":true}
}

// Run status values for workflow runs.
const (
	RunPending          = "pending"
	RunRunning          = "running"
	RunAwaitingApproval = "awaiting_approval"
	RunCompleted        = "completed"
	RunFailed           = "failed"
	RunCancelled        = "cancelled"
	RunInterrupted      = "interrupted"
)

// Evidence is one recorded proof for an exit criterion of a run state.
// Deterministic checks produce passed/failed rows; criteria verified by a
// human produce pending_human_review rows that the approval decision
// promotes to passed. A failed check is never promoted by an approval.
type Evidence struct {
	ID        string `json:"id"`
	RunID     string `json:"run_id"`
	State     string `json:"state"`
	Criterion string `json:"criterion"`
	Mechanism string `json:"mechanism"` // artifact_exists | file_contains | human
	Status    string `json:"status"`    // passed | failed | pending_human_review
	Detail    string `json:"detail"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Task status values.
const (
	TaskPending     = "pending"
	TaskInProgress  = "in_progress"
	TaskDone        = "done"
	TaskBlocked     = "blocked"
	TaskFailed      = "failed"
	TaskInterrupted = "interrupted"
)

// Execution attempt status values. They mirror agentruntime outcomes
// without importing the runtime package into storage.
const (
	AttemptSucceeded   = "succeeded"
	AttemptFailed      = "failed"
	AttemptTimeout     = "timeout"
	AttemptCancelled   = "cancelled"
	AttemptUnavailable = "unavailable"
	AttemptError       = "error"
)

// Evidence status values.
const (
	EvidencePassed             = "passed"
	EvidenceFailed             = "failed"
	EvidencePendingHumanReview = "pending_human_review"
)

// Task is a unit of work inside a workflow run.
type Task struct {
	ID           string `json:"id"`
	RunID        string `json:"run_id"`
	Step         string `json:"step"`
	DepartmentID string `json:"department_id"`
	SkillRef     string `json:"skill_ref"`
	AgentID      string `json:"agent_id"`
	Title        string `json:"title"`
	Status       string `json:"status"` // pending | in_progress | done | blocked | failed
	OutputRef    string `json:"output_ref"`
	AttemptID    string `json:"attempt_id"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// ExecutionAttempt is one persisted agent execution. The captured output
// itself stays on disk in 0600 files; the row keeps metadata only.
type ExecutionAttempt struct {
	ID         string `json:"id"`
	ProjectID  string `json:"project_id"`
	RunID      string `json:"run_id"`
	TaskID     string `json:"task_id"`
	Step       string `json:"step"`
	Attempt    int    `json:"attempt"`
	AgentID    string `json:"agent_id"`
	Provider   string `json:"provider"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out"`
	Cancelled  bool   `json:"cancelled"`
	DurationMS int64  `json:"duration_ms"`
	StdoutPath string `json:"stdout_path"`
	StderrPath string `json:"stderr_path"`
	Error      string `json:"error"`
	Route      string `json:"route"`     // JSON route decision
	Detection  string `json:"detection"` // JSON detection result
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
	CreatedAt  string `json:"created_at"`
}

// Change-set file statuses.
const (
	ChangeCreated  = "created"
	ChangeModified = "modified"
	ChangeDeleted  = "deleted"
	ChangeRenamed  = "renamed"
)

// Change-set statuses.
const (
	ChangeSetCaptured = "captured"
	ChangeSetVerified = "verified"
	ChangeSetFailed   = "failed"
)

// Workspace snapshot lifecycle states.
const (
	WorkspaceStatePreparing   = "preparing"
	WorkspaceStatePrepared    = "prepared"
	WorkspaceStateCaptured    = "captured"
	WorkspaceStateFailed      = "failed"
	WorkspaceStateInterrupted = "interrupted"
)

// WorkspaceSnapshot is the persisted baseline of one isolated attempt.
type WorkspaceSnapshot struct {
	ID            string `json:"id"`
	ProjectID     string `json:"project_id"`
	RunID         string `json:"run_id"`
	TaskID        string `json:"task_id"`
	AttemptID     string `json:"attempt_id"`
	Step          string `json:"step"`
	Mode          string `json:"mode"`
	Path          string `json:"path"`
	BaseRef       string `json:"base_ref"`
	Branch        string `json:"branch"`
	Status        string `json:"status"`
	Files         int    `json:"files"`
	Bytes         int64  `json:"bytes"`
	InventoryHash string `json:"inventory_hash"`
	State         string `json:"state"`
	CreatedAt     string `json:"created_at"`
}

// ChangeSet is the persisted description of what one attempt changed. The
// patch is bounded text; file content never leaves the workspace except on
// an explicit export.
type ChangeSet struct {
	ID             string `json:"id"`
	ProjectID      string `json:"project_id"`
	RunID          string `json:"run_id"`
	TaskID         string `json:"task_id"`
	AttemptID      string `json:"attempt_id"`
	Step           string `json:"step"`
	WorkspaceID    string `json:"workspace_id"`
	AgentID        string `json:"agent_id"`
	Status         string `json:"status"`
	FilesAdded     int    `json:"files_added"`
	FilesModified  int    `json:"files_modified"`
	FilesDeleted   int    `json:"files_deleted"`
	FilesRenamed   int    `json:"files_renamed"`
	PatchSHA256    string `json:"patch_sha256"`
	PatchTruncated bool   `json:"patch_truncated"`
	AfterHash      string `json:"after_hash"`
	Patch          string `json:"patch"`
	Findings       string `json:"findings"`
	CreatedAt      string `json:"created_at"`
}

// ChangedFile is one row of a change set.
type ChangedFile struct {
	ID             string `json:"id"`
	ChangeSetID    string `json:"change_set_id"`
	Path           string `json:"path"`
	PreviousPath   string `json:"previous_path"`
	Status         string `json:"status"`
	Binary         bool   `json:"binary"`
	Mode           string `json:"mode"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	PreviousSHA256 string `json:"previous_sha256"`
	Patch          string `json:"patch"`
	Note           string `json:"note"`
	CreatedAt      string `json:"created_at"`
}

// Approval is a recorded human decision. Sensitive categories always go
// through the pending state; the decision trail is append-only in spirit:
// once decided, an approval cannot be re-decided.
type Approval struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	RunID     string `json:"run_id"`
	Kind      string `json:"kind"` // architecture | scope_changes | deployment | publishing | destructive_operations | workflow_step | ...
	Step      string `json:"step"` // workflow step validated by a step approval (empty for policy approvals)
	Subject   string `json:"subject"`
	Reason    string `json:"reason"`
	Status    string `json:"status"` // pending | approved | rejected | auto
	DecidedBy string `json:"decided_by"`
	DecidedAt string `json:"decided_at"`
	Note      string `json:"note"`
	CreatedAt string `json:"created_at"`
}

// Artifact references a file produced during a workflow. The file content
// lives on disk inside the project; only metadata is stored here.
type Artifact struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	RunID       string `json:"run_id"`
	TaskID      string `json:"task_id"`
	Step        string `json:"step,omitempty"`
	AttemptID   string `json:"attempt_id,omitempty"`
	ChangeSetID string `json:"change_set_id,omitempty"`
	Kind        string `json:"kind"`
	Path        string `json:"path"` // path relative to the project root
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Format      string `json:"format,omitempty"`
	MIME        string `json:"mime,omitempty"`
	Provenance  string `json:"provenance,omitempty"` // JSON object
	Validation  string `json:"validation,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// ArtifactManifest describes a multi-file artifact: a directory whose
// files are listed with their hashes, formats and sizes.
type ArtifactManifest struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	RunID     string `json:"run_id"`
	Name      string `json:"name"`
	Path      string `json:"path"` // path relative to the project root
	SHA256    string `json:"sha256"`
	FileCount int    `json:"file_count"`
	SizeBytes int64  `json:"size_bytes"`
	CreatedAt string `json:"created_at"`
}

// ArtifactManifestFile is one file of a manifest.
type ArtifactManifestFile struct {
	ID         string `json:"id"`
	ManifestID string `json:"manifest_id"`
	Path       string `json:"path"` // relative to the manifest directory
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Format     string `json:"format,omitempty"`
	MIME       string `json:"mime,omitempty"`
}

// Event is an append-only record of a significant operation. The event log
// allows reconstructing the history of a project.
type Event struct {
	ID         int64  `json:"id"`
	OccurredAt string `json:"occurred_at"`
	ProjectID  string `json:"project_id"`
	Actor      string `json:"actor"` // obelix | agent:<name> | human:<name> | policy
	Kind       string `json:"kind"`
	Subject    string `json:"subject"`
	Payload    string `json:"payload"` // JSON object
}
