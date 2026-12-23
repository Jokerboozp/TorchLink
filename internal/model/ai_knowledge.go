package model

type AlarmCause struct {
	Reason       string   `json:"reason"`
	Category     string   `json:"category,omitempty"`
	Confidence   float64  `json:"confidence"`
	EvidenceKeys []string `json:"evidenceKeys,omitempty"`
}
type PluginResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Count  int    `json:"count"`
	Error  string `json:"error,omitempty"`
}

type AIAnalysis struct {
	DeviceAudience  string         `json:"deviceAudience,omitempty"`
	Causes          []AlarmCause   `json:"causes,omitempty"`
	FalseAlarmBasis string         `json:"falseAlarmBasis,omitempty"`
	Uncertainty     string         `json:"uncertainty,omitempty"`
	Providers       []PluginResult `json:"providers,omitempty"`
	Status          string         `json:"status,omitempty"`
	TenantID        string         `json:"tenantId,omitempty"`
	AlarmID         string         `json:"alarmId"`
	Summary         string         `json:"summary"`
	PossibleReasons []string       `json:"possibleReasons"`
	Suggestions     []string       `json:"suggestions"`
	RiskLevel       string         `json:"riskLevel"`
	Confidence      float64        `json:"confidence"`
	Model           string         `json:"model"`
	PromptVersion   string         `json:"promptVersion"`
	CreatedAt       int64          `json:"createdAt"`
	Error           string         `json:"error,omitempty"`
	// KnowledgeScope separates the analysis variants of one alarm: "" was produced
	// without knowledge and is visible to every alarm viewer; other values used
	// knowledge and are visible only to roles allowed to query the knowledge base.
	KnowledgeScope      string           `json:"knowledgeScope,omitempty"`
	KnowledgeDocuments  []string         `json:"knowledgeDocuments,omitempty"`
	SuspectedFalseAlarm *bool            `json:"suspectedFalseAlarm,omitempty"`
	Evidence            []map[string]any `json:"evidence,omitempty"`
}

const (
	// AlarmAnalysisWorkflowID is the built-in Agent whose documents and knowledge
	// binding define what alarm analysis may retrieve.
	AlarmAnalysisWorkflowID = "alarm-handler"
	// AIAnalysisScopeNone marks analysis produced without any knowledge.
	AIAnalysisScopeNone = ""
	// AIAnalysisScopeLegacyTenant marks results stored before scoped retrieval;
	// they may contain tenant-wide knowledge and stay restricted.
	AIAnalysisScopeLegacyTenant = "legacy-tenant-knowledge"
)

type KnowledgeDoc struct {
	ID           string         `json:"id"`
	TenantID     string         `json:"tenantId"`
	WorkflowID   string         `json:"workflowId"`
	ProductID    string         `json:"productId,omitempty"`
	Category     string         `json:"category,omitempty"`
	Tags         []string       `json:"tags,omitempty"`
	ObjectBucket string         `json:"objectBucket"`
	ObjectKey    string         `json:"objectKey"`
	Filename     string         `json:"filename"`
	Status       string         `json:"status"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	CreatedAt    int64          `json:"createdAt"`
}

// KnowledgeSummary totals one tenant's knowledge documents for the page header.
type KnowledgeSummary struct {
	Documents int   `json:"documents"`
	Indexed   int   `json:"indexed"`
	Failed    int   `json:"failed"`
	Chunks    int64 `json:"chunks"`
	Bytes     int64 `json:"bytes"`
}

// KnowledgeChunk is the extracted text slice that is sent to the vector
// index. Character offsets are Unicode-code-point offsets in the normalized
// extracted text, with StartChar inclusive and EndChar exclusive.
type KnowledgeChunk struct {
	DocumentID     string `json:"documentId"`
	ChunkID        string `json:"chunkId"`
	Index          int    `json:"index"`
	StartChar      int    `json:"startChar"`
	EndChar        int    `json:"endChar"`
	CharacterCount int    `json:"characterCount"`
	OverlapChars   int    `json:"overlapChars"`
	Content        string `json:"content"`
	Vectorized     bool   `json:"vectorized"`
}

// WorkflowKnowledgeBinding constrains knowledge retrieval for one tenant and
// one AI workflow.
type WorkflowKnowledgeBinding struct {
	TenantID      string   `json:"tenantId"`
	WorkflowID    string   `json:"workflowId"`
	ProductIDs    []string `json:"productIds,omitempty"`
	Categories    []string `json:"categories,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	RetrievalMode string   `json:"retrievalMode"`
	TopK          int      `json:"topK"`
	MinScore      float64  `json:"minScore"`
	NoMatchPolicy string   `json:"noMatchPolicy"`
	UpdatedAt     int64    `json:"updatedAt"`
}

type ReplayRequest struct {
	ID                string         `json:"id"`
	TenantID          string         `json:"tenantId"`
	ProductID         string         `json:"productId,omitempty"`
	DeviceID          string         `json:"deviceId,omitempty"`
	Start             int64          `json:"start"`
	End               int64          `json:"end"`
	ParserVersion     string         `json:"parserVersion,omitempty"`
	Mode              string         `json:"mode"`
	RatePerSecond     int            `json:"ratePerSecond"`
	Status            string         `json:"status"`
	Processed         int            `json:"processed"`
	Failed            int            `json:"failed"`
	CreatedBy         string         `json:"createdBy"`
	CreatedAt         int64          `json:"createdAt"`
	CompletedAt       int64          `json:"completedAt,omitempty"`
	Owner             string         `json:"owner,omitempty"`
	HeartbeatAt       int64          `json:"heartbeatAt,omitempty"`
	CancelRequested   bool           `json:"cancelRequested,omitempty"`
	CancelRequestedAt int64          `json:"cancelRequestedAt,omitempty"`
	DiffSummary       map[string]int `json:"diffSummary,omitempty"`
	Diffs             []ReplayDiff   `json:"diffs,omitempty"`
}

type ReplayDiff struct {
	RawMessageID string           `json:"rawMessageId"`
	Status       string           `json:"status"`
	Previous     *StandardMessage `json:"previous,omitempty"`
	Current      *StandardMessage `json:"current,omitempty"`
	Error        string           `json:"error,omitempty"`
}

type AIToolCallLog struct {
	ID        string         `json:"id"`
	TenantID  string         `json:"tenantId"`
	Actor     string         `json:"actor"`
	Tool      string         `json:"tool"`
	Input     map[string]any `json:"input,omitempty"`
	Output    any            `json:"output,omitempty"`
	Success   bool           `json:"success"`
	Error     string         `json:"error,omitempty"`
	CreatedAt int64          `json:"createdAt"`
}

type AuditLog struct {
	ID         string         `json:"id"`
	TenantID   string         `json:"tenantId"`
	Actor      string         `json:"actor"`
	Action     string         `json:"action"`
	TargetType string         `json:"targetType"`
	TargetID   string         `json:"targetId"`
	Details    map[string]any `json:"details,omitempty"`
	CreatedAt  int64          `json:"createdAt"`
}
