package model

type AIAnalysis struct {
	CapacityRunID   string   `json:"capacityRunId,omitempty"`
	Status          string   `json:"status,omitempty"`
	TenantID        string   `json:"tenantId,omitempty"`
	AlarmID         string   `json:"alarmId"`
	Summary         string   `json:"summary"`
	PossibleReasons []string `json:"possibleReasons"`
	Suggestions     []string `json:"suggestions"`
	RiskLevel       string   `json:"riskLevel"`
	Confidence      float64  `json:"confidence"`
	Model           string   `json:"model"`
	PromptVersion   string   `json:"promptVersion"`
	CreatedAt       int64    `json:"createdAt"`
	Error           string   `json:"error,omitempty"`
	// KnowledgeScope separates the analysis variants of one alarm: "" was produced
	// without knowledge and is visible to every alarm viewer; other values used
	// knowledge and are visible only to roles allowed to query the knowledge base.
	KnowledgeScope     string   `json:"knowledgeScope,omitempty"`
	KnowledgeDocuments []string `json:"knowledgeDocuments,omitempty"`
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
// one Harness workflow. The plugin manifest defines what the workflow can do;
// this record defines which tenant knowledge it may use.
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
	CapacityRunID string `json:"capacityRunId,omitempty"`
	ID            string `json:"id"`
	TenantID      string `json:"tenantId"`
	ProductID     string `json:"productId,omitempty"`
	DeviceID      string `json:"deviceId,omitempty"`
	Start         int64  `json:"start"`
	End           int64  `json:"end"`
	ParserVersion string `json:"parserVersion,omitempty"`
	Mode          string `json:"mode"`
	RatePerSecond int    `json:"ratePerSecond"`
	Status        string `json:"status"`
	Processed     int    `json:"processed"`
	Failed        int    `json:"failed"`
	CreatedBy     string `json:"createdBy"`
	CreatedAt     int64  `json:"createdAt"`
	CompletedAt   int64  `json:"completedAt,omitempty"`
	// Owner and HeartbeatAt identify the process running the replay; a
	// RUNNING task whose heartbeat stopped is reported INTERRUPTED.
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

type VideoCameraMapping struct {
	TenantID         string   `json:"tenantId"`
	CameraID         string   `json:"cameraId"`
	CameraName       string   `json:"cameraName"`
	Brand            string   `json:"brand,omitempty"`
	CameraPoint      string   `json:"cameraPoint,omitempty"`
	DeviceID         string   `json:"deviceId,omitempty"`
	IngestMode       string   `json:"ingestMode,omitempty"`
	ProjectID        string   `json:"projectId,omitempty"`
	CityCode         string   `json:"cityCode,omitempty"`
	DistrictCode     string   `json:"districtCode,omitempty"`
	Building         string   `json:"building,omitempty"`
	Floor            string   `json:"floor,omitempty"`
	Room             string   `json:"room,omitempty"`
	AreaID           string   `json:"areaId"`
	RelatedDeviceIDs []string `json:"relatedDeviceIds,omitempty"`
	RelatedFloorIDs  []string `json:"relatedFloorIds,omitempty"`
	RelatedRoomIDs   []string `json:"relatedRoomIds,omitempty"`
	VideoPlatformID  string   `json:"videoPlatformId,omitempty"`
	StreamURL        string   `json:"streamUrl,omitempty"`
	StreamType       string   `json:"streamType,omitempty"`
	SDKEndpoint      string   `json:"sdkEndpoint,omitempty"`
	SDKCameraID      string   `json:"sdkCameraId,omitempty"`
	SDKCredentialRef string   `json:"sdkCredentialRef,omitempty"`
	StreamConfigured bool     `json:"streamConfigured,omitempty"`
	PreviewEligible  bool     `json:"previewEligible,omitempty"`
	Enabled          bool     `json:"enabled"`
	UpdatedAt        int64    `json:"updatedAt"`
}

// ClearLegacyStreamFields drops the stream address and vendor SDK settings of
// the removed direct-stream scheme. Camera records keep only metadata and the
// device link; live viewing is configured in the live video module.
func (v *VideoCameraMapping) ClearLegacyStreamFields() {
	v.StreamURL, v.StreamType, v.SDKEndpoint, v.SDKCameraID, v.SDKCredentialRef = "", "", "", "", ""
}

// CameraSummary is the safe camera metadata attached to an alarm. It
// deliberately has no stream URL or vendor credential fields: live playback
// remains an external camera-platform concern.
type CameraSummary struct {
	CameraID    string `json:"cameraId"`
	Brand       string `json:"brand,omitempty"`
	CameraName  string `json:"cameraName"`
	CameraPoint string `json:"cameraPoint,omitempty"`
	DeviceID    string `json:"deviceId,omitempty"`
	Building    string `json:"building,omitempty"`
	Floor       string `json:"floor,omitempty"`
	Room        string `json:"room,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// VideoCameraRelation is the normalized camera-to-device edge. A device may
// have many cameras, while a camera has at most one device association.
type VideoCameraRelation struct {
	TenantID     string `json:"tenantId"`
	CameraID     string `json:"cameraId"`
	RelationType string `json:"relationType"`
	TargetID     string `json:"targetId"`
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
