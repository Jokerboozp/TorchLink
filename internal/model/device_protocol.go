package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// turn its raw payloads into standard platform messages.
type Product struct {
	VerificationRules *VerificationRules `json:"verificationRules,omitempty"`
	PreparationStatus string             `json:"preparationStatus,omitempty"`
	Reusable          bool               `json:"reusable"`
	ThingModel        *ThingModel        `json:"thingModel,omitempty"`
	ID                string             `json:"id"`
	TenantID          string             `json:"tenantId"`
	Name              string             `json:"name"`
	Category          string             `json:"category"`
	ProtocolPackageID string             `json:"protocolPackageId"`
	Transport         string             `json:"transport"`
	PayloadFormat     string             `json:"payloadFormat"`
	Status            string             `json:"status"`
	Description       string             `json:"description,omitempty"`
	Metadata          map[string]any     `json:"metadata,omitempty"`
	// ReportIntervalSec is how often devices of this template report and
	// OfflineToleranceSec how much later they may be before being marked
	// offline; zero uses DefaultReportIntervalSec / DefaultOfflineToleranceSec.
	ReportIntervalSec   int64                  `json:"reportIntervalSec,omitempty"`
	OfflineToleranceSec int64                  `json:"offlineToleranceSec,omitempty"`
	OfflineAlarmEnabled bool                   `json:"offlineAlarmEnabled,omitempty"`
	OfflineAlarmLevel   string                 `json:"offlineAlarmLevel,omitempty"`
	Listener            *ProductListenerConfig `json:"listener,omitempty"`
	CreatedAt           int64                  `json:"createdAt"`
	UpdatedAt           int64                  `json:"updatedAt"`
}

// ProductListenerConfig configures a product-scoped TCP/UDP listener directly
// on the product without creating a separate DeviceAccessProfile.
type ProductListenerConfig struct {
	Enabled        bool   `json:"enabled"`
	Network        string `json:"network,omitempty"` // "tcp" or "udp"
	Host           string `json:"host,omitempty"`
	Port           int    `json:"port,omitempty"`
	IdleTimeoutSec int    `json:"idleTimeoutSec,omitempty"`
	FrameMaxBytes  int    `json:"frameMaxBytes,omitempty"`
}

// Default reporting timing of devices whose template and registration set none.
const (
	DefaultReportIntervalSec   = 300
	DefaultOfflineToleranceSec = 60
)

// ValidateDeviceTiming checks configured reporting timing; zero means unset.
func ValidateDeviceTiming(interval, tolerance int64) error {
	if interval != 0 && (interval < 10 || interval > 7*24*3600) {
		return fmt.Errorf("上报周期须在 10 秒到 7 天之间")
	}
	if tolerance < 0 || tolerance > 24*3600 {
		return fmt.Errorf("离线容差须在 0 到 1 天之间")
	}
	return nil
}

// ProtocolPackage is a declarative protocol-package release. ParserType points
// at a reviewed parser registered in the Go process. The sandbox JavaScript
// parser stores a pure transformation source in Config; go_protocol_parser
// stores a checksum-verified, compiled worker artifact in Config and invokes it
// through the external JSON-lines contract.
type ProtocolPackage struct {
	ID            string         `json:"id"`
	TenantID      string         `json:"tenantId"`
	Name          string         `json:"name"`
	Version       string         `json:"version"`
	Protocol      string         `json:"protocol"`
	Transport     string         `json:"transport"`
	PayloadFormat string         `json:"payloadFormat"`
	ParserType    string         `json:"parserType"`
	Status        string         `json:"status"`
	Description   string         `json:"description,omitempty"`
	Config        map[string]any `json:"config,omitempty"`
	CreatedAt     int64          `json:"createdAt"`
	UpdatedAt     int64          `json:"updatedAt"`
}

// ProtocolDefinition is the stable identity of a protocol family. Executable
// and mapping content lives in immutable ProtocolRelease records.
type ProtocolDefinition struct {
	ID          string `json:"id"`
	TenantID    string `json:"tenantId"`
	Name        string `json:"name"`
	Vendor      string `json:"vendor,omitempty"`
	Description string `json:"description,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// ModbusPoint is a normalized point-table row. Address is always the zero
// based PDU address; AddressNotation records how the uploaded value was
// interpreted so that conversions remain auditable.
type ModbusPoint struct {
	Identifier      string         `json:"identifier"`
	Name            string         `json:"name"`
	FunctionCode    int            `json:"functionCode"`
	Address         int            `json:"address"`
	AddressNotation string         `json:"addressNotation"`
	DataType        string         `json:"dataType"`
	RegisterCount   int            `json:"registerCount,omitempty"`
	ByteOrder       string         `json:"byteOrder,omitempty"`
	WordOrder       string         `json:"wordOrder,omitempty"`
	Bit             *int           `json:"bit,omitempty"`
	Scale           float64        `json:"scale,omitempty"`
	Offset          float64        `json:"offset,omitempty"`
	Unit            string         `json:"unit,omitempty"`
	Access          string         `json:"access,omitempty"`
	PollIntervalSec int            `json:"pollIntervalSec,omitempty"`
	Deadband        float64        `json:"deadband,omitempty"`
	AlarmMapping    map[string]any `json:"alarmMapping,omitempty"`
	Description     string         `json:"description,omitempty"`
}

type ModbusReadBlock struct {
	ID              string `json:"id"`
	FunctionCode    int    `json:"functionCode"`
	StartAddress    int    `json:"startAddress"`
	Quantity        int    `json:"quantity"`
	PollIntervalSec int    `json:"pollIntervalSec"`
}

type PointTableRelease struct {
	TenantID     string        `json:"tenantId"`
	ProtocolID   string        `json:"protocolId"`
	Version      string        `json:"version"`
	SourceName   string        `json:"sourceName,omitempty"`
	SourceSHA256 string        `json:"sourceSha256,omitempty"`
	Points       []ModbusPoint `json:"points"`
	CreatedAt    int64         `json:"createdAt"`
}

type ProtocolRelease struct {
	TenantID          string         `json:"tenantId"`
	ProtocolID        string         `json:"protocolId"`
	Version           string         `json:"version"`
	Transport         string         `json:"transport"`
	PayloadFormat     string         `json:"payloadFormat"`
	ParserType        string         `json:"parserType"`
	Status            string         `json:"status"`
	PointTableVersion string         `json:"pointTableVersion,omitempty"`
	Capabilities      []string       `json:"capabilities,omitempty"`
	Config            map[string]any `json:"config,omitempty"`
	Artifact          map[string]any `json:"artifact,omitempty"`
	CreatedAt         int64          `json:"createdAt"`
	PublishedAt       int64          `json:"publishedAt,omitempty"`
}

type ProductProtocolBinding struct {
	TenantID           string `json:"tenantId"`
	ProductID          string `json:"productId"`
	ProtocolID         string `json:"protocolId"`
	Version            string `json:"version"`
	PreviousVersion    string `json:"previousVersion,omitempty"`
	PreviousProtocolID string `json:"previousProtocolId,omitempty"`
	UpdatedAt          int64  `json:"updatedAt"`
}

type DeviceAccessProfile struct {
	ConnectionMode string                `json:"connectionMode,omitempty"` // listen (default) or dial
	WireFormat     string                `json:"wireFormat,omitempty"`     // modbus_tcp (default) or rtu_over_tcp
	Queries        []ProtocolQuery       `json:"queries,omitempty"`
	ChildProducts  []ChildProductBinding `json:"childProducts,omitempty"`

	CredentialRef string `json:"credentialRef,omitempty"`
	EndpointPath  string `json:"endpointPath,omitempty"`
	SerialPort    string `json:"serialPort,omitempty"`
	BaudRate      int    `json:"baudRate,omitempty"`
	Parity        string `json:"parity,omitempty"`
	StopBits      int    `json:"stopBits,omitempty"`
	// EdgeNodeID is retained only to reject legacy remote assignments.
	EdgeNodeID        string `json:"edgeNodeId,omitempty"`
	Mode              string `json:"mode,omitempty"`
	Network           string `json:"network,omitempty"`
	AutoRegister      bool   `json:"autoRegister,omitempty"`
	ID                string `json:"id"`
	TenantID          string `json:"tenantId"`
	DeviceID          string `json:"deviceId"`
	ProductID         string `json:"productId"`
	ProtocolID        string `json:"protocolId"`
	ProtocolVersion   string `json:"protocolVersion"`
	PointTableVersion string `json:"pointTableVersion"`
	CollectorID       string `json:"collectorId,omitempty"`
	Host              string `json:"host"`
	PublicHost        string `json:"publicHost,omitempty"` // Address configured on field devices for listener profiles.
	Port              int    `json:"port"`
	UnitID            int    `json:"unitId"`
	TimeoutMs         int    `json:"timeoutMs"`
	IdleTimeoutSec    int    `json:"idleTimeoutSec,omitempty"`
	Retries           int    `json:"retries"`
	Enabled           bool   `json:"enabled"`
	RuntimeStatus     string `json:"runtimeStatus"`
	LastSuccessAt     int64  `json:"lastSuccessAt,omitempty"`
	LastErrorAt       int64  `json:"lastErrorAt,omitempty"`
	LastError         string `json:"lastError,omitempty"`
	CreatedAt         int64  `json:"createdAt"`
	UpdatedAt         int64  `json:"updatedAt"`
}

// AccessProfileSaveOptions applies management-API guards atomically with a
// connection edit; internal snapshot restoration uses its own transaction.
type AccessProfileSaveOptions struct{ GuardTemplate bool }

// AccessProfileDisable is an operational stop, not an untested configuration
// rollout. Only the enabled flag and runtime/configuration timestamps may differ.
func AccessProfileDisable(current, next DeviceAccessProfile) bool {
	if !current.Enabled || next.Enabled {
		return false
	}
	next.Enabled, next.UpdatedAt = current.Enabled, current.UpdatedAt
	return current.Configuration() == next.Configuration()
}

// Configuration clears only runtime observations; UpdatedAt remains the configuration revision.
func (p DeviceAccessProfile) Configuration() string {
	p.RuntimeStatus, p.LastError = "", ""
	p.LastSuccessAt, p.LastErrorAt = 0, 0
	b, err := json.Marshal(p)
	if err != nil {
		return "invalid"
	}
	return string(b)
}

// ConfigurationFingerprint identifies the exact connection snapshot used by
// the gateway. Runtime observations never change this archival identifier.
func (p DeviceAccessProfile) ConfigurationFingerprint() string {
	sum := sha256.Sum256([]byte(p.Configuration()))
	return hex.EncodeToString(sum[:])
}

// ProtocolAssistantField is the editable address/mapping contract between the
// protocol assistant and the form-based protocol designer. Expression remains
// optional for backwards-compatible drafts, but the assistant no longer
// generates or executes JavaScript.
type ProtocolAssistantField struct {
	Name          string `json:"name"`
	Label         string `json:"label,omitempty"`
	Type          string `json:"type,omitempty"`
	Expression    string `json:"expression,omitempty"`
	Address       string `json:"address,omitempty"`
	CoilAddress   int    `json:"coilAddress"`
	ModbusAddress int    `json:"modbusAddress"`
	DataType      string `json:"dataType,omitempty"`
	NormalValue   string `json:"normalValue,omitempty"`
	ReportValue   string `json:"reportValue,omitempty"`
	Description   string `json:"description,omitempty"`
}

type ProtocolAssistantDraft struct {
	Name           string                   `json:"name"`
	Description    string                   `json:"description,omitempty"`
	Protocol       string                   `json:"protocol"`
	Transport      string                   `json:"transport"`
	PayloadFormat  string                   `json:"payloadFormat"`
	ParserType     string                   `json:"parserType"`
	MessageType    MessageType              `json:"messageType"`
	Setup          string                   `json:"setup,omitempty"`
	Source         string                   `json:"source,omitempty"`
	Config         map[string]any           `json:"config,omitempty"`
	Fields         []ProtocolAssistantField `json:"fields"`
	TagExpressions map[string]string        `json:"tagExpressions,omitempty"`
	SamplePayload  any                      `json:"samplePayload,omitempty"`
	Warnings       []string                 `json:"warnings,omitempty"`
	Preview        *StandardMessage         `json:"preview,omitempty"`
}

type InspectionScope struct {
	SiteID         string   `json:"siteId,omitempty"`
	BuildingID     string   `json:"buildingId,omitempty"`
	DeviceCategory string   `json:"deviceCategory,omitempty"`
	Checkers       []string `json:"checkers,omitempty"`
}
type InspectionSamples struct {
	Messages []StandardMessage
	Switches int
}
type InspectionAction struct {
	Status string `json:"status"`
	Note   string `json:"note"`
	Actor  string `json:"actor"`
	At     int64  `json:"at"`
}
type DeviceHealthItem struct {
	RepeatedFindings []string           `json:"repeatedFindings,omitempty"`
	BuildingID       string             `json:"buildingId,omitempty"`
	DeviceCategory   string             `json:"deviceCategory,omitempty"`
	Evidence         []map[string]any   `json:"evidence,omitempty"`
	Actions          []InspectionAction `json:"actions,omitempty"`
	DeviceID         string             `json:"deviceId"`
	DeviceName       string             `json:"deviceName,omitempty"`
	ProductID        string             `json:"productId"`
	BusinessStatus   string             `json:"businessStatus"`
	DataStatus       string             `json:"dataStatus"`
	LastSeenAt       int64              `json:"lastSeenAt,omitempty"`
	ActiveAlarmCount int                `json:"activeAlarmCount"`
	Severity         string             `json:"severity"`
	Findings         []string           `json:"findings"`
}

type DeviceHealthReport struct {
	Scope       InspectionScope    `json:"scope"`
	Checks      []PluginResult     `json:"checks,omitempty"`
	ReportID    string             `json:"reportId,omitempty"`
	TotalItems  int                `json:"totalItems"`
	TenantID    string             `json:"tenantId,omitempty"`
	GeneratedAt int64              `json:"generatedAt"`
	Summary     string             `json:"summary"`
	AIAdvice    string             `json:"aiAdvice,omitempty"`
	Counts      map[string]int     `json:"counts"`
	Items       []DeviceHealthItem `json:"items"`
	Warnings    []string           `json:"warnings,omitempty"`
}

// HealthInspectionJob is the durable progress and result of one inspection run.
// It is stored so progress and the latest report survive restarts and are
// visible from every API replica.
type HealthInspectionJob struct {
	Scope   InspectionScope `json:"scope"`
	Attempt int             `json:"attempt,omitempty"`

	ID                   string             `json:"jobId"`
	TenantID             string             `json:"tenantId"`
	Actor                string             `json:"actor,omitempty"`
	Status               string             `json:"status"`
	Stage                string             `json:"stage"`
	Message              string             `json:"message"`
	Progress             int                `json:"progress"`
	EstimatedRemainingMs int64              `json:"estimatedRemainingMs"`
	StartedAt            int64              `json:"startedAt"`
	UpdatedAt            int64              `json:"updatedAt"`
	FinishedAt           int64              `json:"finishedAt"`
	Report               DeviceHealthReport `json:"report"`
	Error                string             `json:"error,omitempty"`
}

// AlarmAnalysisJob is the durable progress and result of one manual alarm
// analysis. One job per alarm and knowledge scope may run at a time; storing it
// keeps progress readable after a restart and from every API replica.
type AlarmAnalysisJob struct {
	DeviceAudience       string     `json:"deviceAudience,omitempty"`
	ID                   string     `json:"jobId"`
	TenantID             string     `json:"tenantId"`
	AlarmID              string     `json:"alarmId"`
	KnowledgeScope       string     `json:"knowledgeScope,omitempty"`
	Actor                string     `json:"actor,omitempty"`
	Status               string     `json:"status"`
	Stage                string     `json:"stage"`
	Message              string     `json:"message"`
	Progress             int        `json:"progress"`
	EstimatedRemainingMs int64      `json:"estimatedRemainingMs"`
	StartedAt            int64      `json:"startedAt"`
	UpdatedAt            int64      `json:"updatedAt"`
	FinishedAt           int64      `json:"finishedAt"`
	Analysis             AIAnalysis `json:"analysis"`
	Error                string     `json:"error,omitempty"`
}

// ManagedDevice is the inventory/control-plane record. Runtime connectivity is
// kept separately in DeviceState and joined by the API.
type ManagedDevice struct {
	ID                 string            `json:"id"`
	TenantID           string            `json:"tenantId"`
	ProductID          string            `json:"productId"`
	Name               string            `json:"name"`
	Status             string            `json:"status"`
	DeviceRole         string            `json:"deviceRole"`
	GatewayID          string            `json:"gatewayId,omitempty"`
	RegistrationSource string            `json:"registrationSource,omitempty"`
	AutoRegistered     bool              `json:"autoRegistered,omitempty"`
	AccessKey          string            `json:"accessKey,omitempty"`
	SecretHash         string            `json:"-"`
	SecretHint         string            `json:"secretHint,omitempty"`
	Description        string            `json:"description,omitempty"`
	Tags               map[string]string `json:"tags,omitempty"`
	CreatedAt          int64             `json:"createdAt"`
	UpdatedAt          int64             `json:"updatedAt"`

	// Platform-maintained connection fields; user labels stay in Tags.
	Connector             string `json:"connector,omitempty"`
	ConnectorProfileID    string `json:"connectorProfileId,omitempty"`
	ChildAddress          string `json:"childAddress,omitempty"`
	ChildType             string `json:"childType,omitempty"`
	OnboardingRequestHash string `json:"onboardingRequestHash,omitempty"`
	// ReportIntervalSec and OfflineToleranceSec, when set, override the
	// template's reporting timing for this device.
	ReportIntervalSec   int64 `json:"reportIntervalSec,omitempty"`
	OfflineToleranceSec int64 `json:"offlineToleranceSec,omitempty"`
	// MaintenanceUntil silences new rule and offline alarms until this Unix-ms timestamp.
	MaintenanceUntil  int64  `json:"maintenanceUntil,omitempty"`
	MaintenanceReason string `json:"maintenanceReason,omitempty"`
}

type DeviceCredential struct {
	AccessKey string `json:"accessKey"`
	Secret    string `json:"secret"`
}

const productListenerPrefix = "product-listener-"

func ProductListenerID(product string) string { return productListenerPrefix + product }

func IsProductListenerID(id string) bool {
	return strings.HasPrefix(id, productListenerPrefix) && len(id) > len(productListenerPrefix)
}

func ProductListenerProductID(id string) (string, bool) {
	if !IsProductListenerID(id) {
		return "", false
	}
	return strings.TrimPrefix(id, productListenerPrefix), true
}

func (p Product) ListenerProfile() (DeviceAccessProfile, bool) {
	l := p.Listener
	if p.Status != "ENABLED" || l == nil || !l.Enabled || l.Port < 1 || l.Port > 65535 {
		return DeviceAccessProfile{}, false
	}
	network := strings.ToLower(strings.TrimSpace(l.Network))
	if network == "" {
		network = "tcp"
		if strings.EqualFold(p.Transport, "udp") {
			network = "udp"
		}
	}
	host := strings.TrimSpace(l.Host)
	if host == "" {
		host = "0.0.0.0"
	}
	return DeviceAccessProfile{
		ID:             ProductListenerID(p.ID),
		TenantID:       p.TenantID,
		ProductID:      p.ID,
		Mode:           "listener",
		Network:        network,
		Host:           host,
		Port:           l.Port,
		TimeoutMs:      5000,
		IdleTimeoutSec: l.IdleTimeoutSec,
		Enabled:        true,
	}, true
}
