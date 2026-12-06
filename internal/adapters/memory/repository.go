package memory

import (
	"strings"
	"sync"

	"iot-platform/internal/externaldata"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

var ErrNotFound = model.ErrNotFound

type Repository struct {
	objectCleanups      []model.ObjectRef
	externalData        map[string]externaldata.Entry
	onboardingRecords   map[string]model.OnboardingRecord
	opsItems            map[string]model.OpsUserItem
	accessStates        map[string][]byte
	messageTopicConfigs map[string][]byte
	fireSafetyStates    map[string][]byte
	siteStates          map[string][]byte
	componentAlarms     map[string]model.ComponentAlarmState
	outbox              []model.OutboxEvent
	outboxSeq           int64
	rawReservations     map[string]rawReservation
	leases              map[string]model.ExecutionLease
	revocations         map[string]model.CredentialRevocation
	commands            map[string]model.DeviceCommand
	mu                  sync.RWMutex
	raw                 map[string]model.RawArchiveIndex
	rawMessages         map[string]model.RawMessage
	standard            map[string]model.StandardMessage
	standardProcessed   map[string]bool
	claims              map[string]memoryClaim
	rulePending         map[string]int64
	states              map[string]model.DeviceState
	stateEvents         []model.DeviceStateEvent
	rules               map[string]model.AlarmRule
	alarms              map[string]model.Alarm
	video               map[string]model.VideoAlarmEvent
	videoMappings       map[string]model.VideoCameraMapping
	videoRelations      map[string][]model.VideoCameraRelation
	ai                  map[string]model.AIAnalysis
	inspectionJobs      map[string][]model.HealthInspectionJob
	analysisJobs        map[string]model.AlarmAnalysisJob
	knowledge           map[string]model.KnowledgeDoc
	workflowKnowledge   map[string]model.WorkflowKnowledgeBinding
	replays             map[string]model.ReplayRequest
	audits              []model.AuditLog
	aiToolCalls         []model.AIToolCallLog
	aiRuns              []model.AIRunRecord
	aiConversations     map[string]*memoryConversation
	deviceSignals       map[string][]model.DeviceSignal
	aiProviderConfig    *ports.AIPluginConfig
	aiWorkflowManifests map[string]ports.StoredAIWorkflowManifest
	products            map[string]model.Product
	protocols           map[string]model.ProtocolPackage
	protocolDefinitions map[string]model.ProtocolDefinition
	protocolReleases    map[string]model.ProtocolRelease
	pointTables         map[string]model.PointTableRelease
	protocolBindings    map[string]model.ProductProtocolBinding
	accessProfiles      map[string]model.DeviceAccessProfile
	devices             map[string]model.ManagedDevice
	live                videoLiveState
}

func NewRepository() *Repository {
	return &Repository{raw: map[string]model.RawArchiveIndex{}, rawMessages: map[string]model.RawMessage{}, standard: map[string]model.StandardMessage{}, standardProcessed: map[string]bool{}, claims: map[string]memoryClaim{}, rulePending: map[string]int64{}, states: map[string]model.DeviceState{}, rules: map[string]model.AlarmRule{}, alarms: map[string]model.Alarm{}, video: map[string]model.VideoAlarmEvent{}, videoMappings: map[string]model.VideoCameraMapping{}, videoRelations: map[string][]model.VideoCameraRelation{}, ai: map[string]model.AIAnalysis{}, knowledge: map[string]model.KnowledgeDoc{}, workflowKnowledge: map[string]model.WorkflowKnowledgeBinding{}, replays: map[string]model.ReplayRequest{}, products: map[string]model.Product{}, protocols: map[string]model.ProtocolPackage{}, protocolDefinitions: map[string]model.ProtocolDefinition{}, protocolReleases: map[string]model.ProtocolRelease{}, pointTables: map[string]model.PointTableRelease{}, protocolBindings: map[string]model.ProductProtocolBinding{}, accessProfiles: map[string]model.DeviceAccessProfile{}, devices: map[string]model.ManagedDevice{}}
}

func key(parts ...string) string { return strings.Join(parts, "\x00") }
