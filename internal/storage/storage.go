// Package storage defines the durable routing and encrypted-content boundary.
package storage

import (
	"context"
	"errors"
	"time"

	"github.com/storm-software/mindctl/internal/domain"
	"github.com/storm-software/mindctl/internal/inference"
	"github.com/storm-software/mindctl/internal/router"
	"github.com/storm-software/mindctl/internal/savings"
)

var ErrNotFound = errors.New("storage: request not found")

// ErrContextQuota reports that a source does not fit its scope's live bytes.
var ErrContextQuota = errors.New("storage: context quota exceeded")

// Error adds a safe operation name without formatting its potentially sensitive
// cause. errors.Is/As can still inspect the original error.
type Error struct {
	Op  string
	Err error
}

func (e *Error) Error() string { return "storage: " + e.Op + " failed" }
func (e *Error) Unwrap() error { return e.Err }

// ReplaySnapshot freezes the complete policy input (including model prices and
// task-specific priors) and configuration used to produce a decision. Credential
// maps contain availability booleans, never credential values.
type ReplaySnapshot struct {
	Input  router.DecisionInput
	Policy router.PolicyConfig
}

// RequestRecord separates captured content from content-free routing telemetry.
// Put raw prompts, answers, rejected outputs and other captured data only in the
// four content fields. IDs, decision explanations, judgment and replay metadata
// must contain no captured content or credentials. CreatedAt defaults to the
// insertion time when zero; persisted timestamps are UTC.
//
// After retention, content fields are nil while telemetry remains readable.
type RequestRecord struct {
	ID              string
	CreatedAt       time.Time
	Prompt          []byte
	Answer          []byte
	RejectedOutputs [][]byte
	RawContent      []byte
	Decision        router.Decision
	Judgment        *domain.ClassifierJudgment
	Replay          ReplaySnapshot
}

// Tx is valid only during its WithTx callback. Any failed write prevents commit,
// including failures inadvertently ignored by the callback.
type Tx interface {
	InsertRequest(RequestRecord) error
}

// ConversationRecord contains durable, non-content conversation state.
// Pin and Floor deliberately remain outside encrypted payloads so routing can
// resume safely without decrypting captured content.
// SessionKey is the routing session the conversation was seeded from, if any.
type ConversationRecord struct {
	ID, ClientID string
	CreatedAt    time.Time
	Pin          *router.Pin
	Floor        domain.Tier
	SessionKey   string
}

// SessionUsage is the last committed turn's token usage in a routing session,
// split into disjoint classes as reported by Provider.
type SessionUsage struct {
	Provider                                     string
	UncachedInput, CacheRead, CacheWrite, Output int64
}

// ResponseRecord is a gateway-owned response identifier within a conversation.
// ExplicitModel records whether the client named a concrete model instead of
// asking the gateway to route.
type ResponseRecord struct {
	ID, ConversationID, Status string
	Sequence                   int
	CreatedAt                  time.Time
	ExplicitModel              bool
}

// TranscriptItem is canonical content plus the provider that is allowed to
// consume its opaque ProviderData. An empty Provider means portable input.
type TranscriptItem struct {
	ResponseID string
	Position   int
	Provider   string
	Item       inference.Item
}

// ConversationTurn is the complete portable transcript available at a response.
// SessionUsage is the bound routing session's last observed usage, if any.
type ConversationTurn struct {
	Conversation ConversationRecord
	Response     ResponseRecord
	Transcript   []TranscriptItem
	SessionUsage *SessionUsage
}

// RequestContext is the request-level content sent ahead of the transcript:
// instructions, which include Anthropic system text, and tool schemas.
type RequestContext struct {
	Instructions string
	Tools        []inference.Tool
}

// NewTurn creates a response in a conversation. A non-empty SessionKey binds a
// new conversation to that routing session and seeds its pin and floor unless
// the session has been idle longer than SessionIdleTTL; zero never expires.
// A nil Context records no request context.
type NewTurn struct {
	Conversation   ConversationRecord
	Response       ResponseRecord
	Input          []inference.Item
	Context        *RequestContext
	SessionKey     string
	SessionIdleTTL time.Duration
}

// ProviderAttempt is written before any provider I/O. Decision is telemetry;
// successful Result and failed Error bodies are encrypted by the repository.
type ProviderAttempt struct {
	ID, ClientID, ResponseID, Status, AccountID string
	// Billing is "api", "subscription" or empty when not known.
	Billing string
	// MaxCost is the most it can cost in US dollars, or zero when not known.
	MaxCost                float64
	Sequence               int
	Decision               router.Decision
	CreatedAt, CompletedAt time.Time
	Result                 *inference.Result
	Error                  []byte
}

// HistoryFilter selects response history. Attempt filters must all match the
// same provider attempt. Zero times and a zero limit leave those bounds open.
// A non-nil ExplicitModel matches only requests with that recorded selection,
// so it excludes requests recorded before selection was tracked.
// ConversationID matches that conversation and every other conversation in its
// routing session, since stateless clients start one conversation per request.
// WithContext also reads each record's Context and Prior content.
type HistoryFilter struct {
	Provider, ModelID, Status  string
	ResponseID, ConversationID string
	ExplicitModel              *bool
	Since, Until               time.Time
	Limit                      int
	WithContext                bool
}

// HistoryAttempt contains one model selection and its retained outcome.
// ContentRetained is false when the attempt is still running or retention has
// removed its encrypted result or error body.
type HistoryAttempt struct {
	ID, Provider, ModelID, Status, ProviderRequestID string
	Tier                                             domain.Tier
	CreatedAt                                        time.Time
	CompletedAt                                      *time.Time
	Result                                           *inference.Result
	Error                                            []byte
	ContentRetained                                  bool
}

// HistoryRecord is one client request and every model attempt made for it.
// ExplicitModel is nil for requests recorded before selection was tracked.
// Context and Prior are read only with HistoryFilter.WithContext: Context is
// nil when none was recorded or retained, and Prior is the transcript of
// earlier responses in the conversation that a continuation resends.
type HistoryRecord struct {
	ResponseID, ConversationID, Status string
	CreatedAt                          time.Time
	ExplicitModel                      *bool
	Request                            []inference.Item
	RequestContentRetained             bool
	Context                            *RequestContext
	Prior                              []inference.Item
	Attempts                           []HistoryAttempt
}

// SavingsFilter selects recorded savings by the model that served each attempt.
// A non-nil ExplicitModel matches only requests with that recorded selection.
// Zero times leave those bounds open.
type SavingsFilter struct {
	Provider, ModelID string
	ExplicitModel     *bool
	Since, Until      time.Time
}

// SavingsTotals aggregates savings records. Costs are USD.
type SavingsTotals struct {
	Attempts, AutomaticAttempts                     int64
	InputTokens, CachedInputTokens, OutputTokens    int64
	CacheWriteInputTokens                           int64
	ActualCost, BaselineCost                        float64
	CompressionTokensBefore, CompressionTokensSaved int64
	CompressionSavings                              float64
	ToolTokensBefore, ToolTokensSaved               int64
	ToolSavings                                     float64
}

// RoutingSavings is negative when served models cost more than baselines.
func (t SavingsTotals) RoutingSavings() float64 { return t.BaselineCost - t.ActualCost }

// TotalSavings adds routing, tool context and compression savings.
func (t SavingsTotals) TotalSavings() float64 {
	return t.RoutingSavings() + t.ToolSavings + t.CompressionSavings
}

// Add accumulates other into t.
func (t *SavingsTotals) Add(other SavingsTotals) {
	t.Attempts += other.Attempts
	t.AutomaticAttempts += other.AutomaticAttempts
	t.InputTokens += other.InputTokens
	t.CachedInputTokens += other.CachedInputTokens
	t.CacheWriteInputTokens += other.CacheWriteInputTokens
	t.OutputTokens += other.OutputTokens
	t.ActualCost += other.ActualCost
	t.BaselineCost += other.BaselineCost
	t.CompressionTokensBefore += other.CompressionTokensBefore
	t.CompressionTokensSaved += other.CompressionTokensSaved
	t.CompressionSavings += other.CompressionSavings
	t.ToolTokensBefore += other.ToolTokensBefore
	t.ToolTokensSaved += other.ToolTokensSaved
	t.ToolSavings += other.ToolSavings
}

// ModelSavings is the savings total for one serving model.
type ModelSavings struct {
	Provider, ModelID string
	SavingsTotals
}

// SavingsSummary is the overall total and its per-model breakdown, ordered by
// total savings, largest first.
type SavingsSummary struct {
	Total  SavingsTotals
	Models []ModelSavings
}

// UsageFilter selects provider attempts created at or after Since. Rows group
// them into Bucket-wide windows aligned to the viewer's UTC Offset, and Recent
// bounds each provider's newest attempts returned individually, so a busy
// provider doesn't crowd out the others.
type UsageFilter struct {
	Since          time.Time
	Bucket, Offset time.Duration
	Recent         int
}

// UsageTokens sums token counts as each provider reported them; TotalTokens is
// their disjoint sum by savings.TokenClasses. Only succeeded attempts carry
// tokens. Costs are USD.
type UsageTokens struct {
	InputTokens, CachedInputTokens, CacheWriteInputTokens, OutputTokens, TotalTokens int64
	ActualCost, BaselineCost, CompressionSavings, ToolSavings                        float64
}

// UsageRow aggregates one bucket's attempts that share a serving model,
// account, and status. LatencyMillis sums the Completed attempts' durations.
type UsageRow struct {
	Bucket                               time.Time
	Provider, ModelID, AccountID, Status string
	Attempts, AutoAttempts, Completed    int64
	LatencyMillis                        int64
	UsageTokens
}

// UsageAttempt is one provider attempt's content-free telemetry.
type UsageAttempt struct {
	ID                                         string
	CreatedAt                                  time.Time
	Provider, ModelID, AccountID, Status, Tier string
	Auto                                       bool
	LatencyMillis                              int64
	UsageTokens
}

// UsageReport is the aggregate and recent attempt telemetry in a window.
type UsageReport struct {
	Rows   []UsageRow
	Recent []UsageAttempt
}

// SubscriptionLimit is the latest a provider reported of one allowance window.
// ResetsAt is nil when the provider didn't say.
type SubscriptionLimit struct {
	Provider, AccountID, Name string
	UsedPercent               float64
	ResetsAt                  *time.Time
	ObservedAt                time.Time
	// Period identifies the period that ends at ResetsAt, however that drifts.
	Period int64
}

// AccountQuery names one billing account by the credentials that reach it.
type AccountQuery struct {
	Provider string
	IDs      []string
}

// AccountSpend is an estimate from configured prices. Uncovered says why it
// is not complete, if it is not.
type AccountSpend struct {
	MicroUSD int64
	// CutOffMicroUSD is the part that responses without a reported cost may
	// have cost at most.
	CutOffMicroUSD int64
	Uncovered      string
}

// ContextScope owns stored tool results. Every field must match to read,
// replace or delete one; a handle alone grants nothing.
type ContextScope struct{ ClientID, Workspace, Session string }

// ContextChunk is a contiguous piece of a source and the 1-based lines it
// covers. A line too long for one chunk spans several with the same number.
type ContextChunk struct {
	StartLine, EndLine int
	Text               string
}

// ContextSource is one tool result to store. Chunks concatenate to Text.
type ContextSource struct {
	CallID, Text string
	Chunks       []ContextChunk
}

// StoredContextSource is a decrypted source and its handle.
type StoredContextSource struct {
	Handle string
	Chunks []ContextChunk
}

// ConversationRepository adds the transactional persistence needed by the
// gateway-owned conversation service.
type ConversationRepository interface {
	CreateTurn(context.Context, NewTurn) error
	GetConversationTurn(context.Context, string, string) (ConversationTurn, error)
	BeginProviderAttempt(context.Context, ProviderAttempt) error
	CommitConversationResult(context.Context, string, string, router.Pin, inference.Result) error
	FailProviderAttempt(ctx context.Context, clientID, responseID, attemptID, providerRequestID string, body []byte, unbilled bool, maxCost float64) error
	RaiseConversationFloor(context.Context, string, string, domain.Tier) error
	// RecordAttemptSavings stores telemetry for a succeeded attempt.
	RecordAttemptSavings(context.Context, string, string, string, savings.Record) error
}

type Repository interface {
	WithTx(context.Context, func(Tx) error) error
	GetRequest(context.Context, string) (RequestRecord, error)
	ListHistory(context.Context, HistoryFilter) ([]HistoryRecord, error)
	SummarizeSavings(context.Context, SavingsFilter) (SavingsSummary, error)
	// DeleteExpiredContent deletes blobs strictly older than now-retention and
	// returns the blob count. Zero retention is unlimited and performs no work.
	DeleteExpiredContent(context.Context, time.Duration, time.Time) (int64, error)
	// DeleteExpiredSessions deletes routing sessions idle strictly longer than
	// idleTTL at now and returns the count. Zero idleTTL performs no work.
	DeleteExpiredSessions(context.Context, time.Duration, time.Time) (int64, error)
	Ready(context.Context) error
}

// ScheduleClaim is one automation started for one occurrence of a task.
type ScheduleClaim struct {
	ScheduleID, Scope, Occurrence, EntryID string
	At                                     time.Time
}

// ControlDocument is one project, thread or transcript item of the harness
// control plane. A nil Body deletes it.
type ControlDocument struct {
	Kind, Parent, ID string
	Seq              int64
	UpdatedAt        time.Time
	Body             []byte
}
