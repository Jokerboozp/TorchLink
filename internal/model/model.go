package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	TopicRaw             = "iot.raw.message"
	TopicParseFailed     = "iot.parse.failed"
	TopicPropertyReport  = "iot.property.report"
	TopicDeviceState     = "iot.device.state"
	TopicAlarmReported   = "iot.alarm.reported" // Every accepted alarm report, including repeated active alarms.
	TopicAlarmRaised     = "iot.alarm.raised"
	TopicAlarmRecovered  = "iot.alarm.recovered"
	TopicAlarmConfirmed  = "iot.alarm.confirmed"
	TopicAlarmAIAnalysis = "iot.alarm.ai-analysis"
	TopicUIAction        = "iot.ui-action"
	// TopicDeviceBusiness is the internal, device-partitioned stream of parsed
	// messages. One processor handles a device's messages in stream order.
	TopicDeviceBusiness = "iot.device.business"
)

// DeviceKey is the partition key of device-ordered topics. The tenant length
// prefix keeps ("a","bc") and ("ab","c") distinct.
func DeviceKey(tenant, device string) string {
	return strconv.Itoa(len(tenant)) + ":" + tenant + device
}

// DLQTopic is the dead-letter topic of a consumer group.
func DLQTopic(group string) string { return "iot.dlq." + group }

// Platform consumer group names (event bus groups are prefixed with "iot-platform-").
const (
	GroupParser                     = "parser"
	GroupProcessor                  = "processor"
	GroupState                      = "state"
	GroupAlarmNotifications         = "alarm-notifications"
	GroupAlarmRecoveryNotifications = "alarm-recovery-notifications"
)

// ConsumerGroupSpec defines one platform event bus consumer group, its source
// topic, and its dead-letter topic. DeadLetterGroups derives from
// ConsumerGroupSpecs so they cannot drift.
type ConsumerGroupSpec struct {
	Group       string
	SourceTopic string
}

// ConsumerGroupSpecs is the single authoritative inventory of platform
// consumer groups.
var ConsumerGroupSpecs = []ConsumerGroupSpec{
	{Group: GroupParser, SourceTopic: TopicRaw},
	{Group: GroupProcessor, SourceTopic: TopicDeviceBusiness},
	{Group: GroupState, SourceTopic: TopicDeviceState},
	{Group: GroupAlarmNotifications, SourceTopic: TopicAlarmReported},
	{Group: GroupAlarmRecoveryNotifications, SourceTopic: TopicAlarmRecovered},
}

// DeadLetterGroups are the consumer groups whose dead letters can be viewed
// and replayed, with the only topic each may be replayed to.
var DeadLetterGroups = func() map[string]string {
	groups := make(map[string]string, len(ConsumerGroupSpecs))
	for _, spec := range ConsumerGroupSpecs {
		groups[spec.Group] = spec.SourceTopic
	}
	return groups
}()

// ErrRawConflict indicates reuse of a message identity with different content.
var ErrRawConflict error = Conflict("message id already exists with different content")

type RawMessage struct {
	MessageID         string            `json:"messageId"`
	Source            string            `json:"source"`
	TenantID          string            `json:"tenantId"`
	ProductID         string            `json:"productId"`
	DeviceID          string            `json:"deviceId"`
	DeviceName        string            `json:"deviceName,omitempty"`
	GatewayID         string            `json:"gatewayId,omitempty"`
	Protocol          string            `json:"protocol"`
	Transport         string            `json:"transport"`
	ReceivedAt        int64             `json:"receivedAt"`
	PayloadFormat     string            `json:"payloadFormat"`
	Payload           json.RawMessage   `json:"payload"`
	ClientID          string            `json:"clientId,omitempty"`
	RemoteAddress     string            `json:"remoteAddress,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	ParserVersion     string            `json:"parserVersion,omitempty"`
	ProtocolID        string            `json:"protocolId,omitempty"`
	ProtocolVersion   string            `json:"protocolVersion,omitempty"`
	PointTableVersion string            `json:"pointTableVersion,omitempty"`
	CollectorID       string            `json:"collectorId,omitempty"`
	Metadata          map[string]any    `json:"metadata,omitempty"`
}

func (m *RawMessage) Normalize(now time.Time) {
	if m.MessageID == "" {
		h := sha256.Sum256(fmt.Appendf(nil, "%s:%s:%d:%s", m.TenantID, m.DeviceID, now.UnixNano(), m.Payload))
		m.MessageID = "raw_" + hex.EncodeToString(h[:12])
	}
	if m.Source == "" {
		m.Source = "external-ingest"
	}
	if m.ReceivedAt == 0 {
		m.ReceivedAt = now.UnixMilli()
	}
	if m.PayloadFormat == "" {
		m.PayloadFormat = "json"
	}
}

func (m RawMessage) Validate() error {
	var missing []string
	if strings.TrimSpace(m.MessageID) == "" {
		missing = append(missing, "messageId")
	}
	if strings.TrimSpace(m.TenantID) == "" {
		missing = append(missing, "tenantId")
	}
	if strings.TrimSpace(m.ProductID) == "" {
		missing = append(missing, "productId")
	}
	if strings.TrimSpace(m.DeviceID) == "" {
		missing = append(missing, "deviceId")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required fields: %s", strings.Join(missing, ", "))
	}
	if len(m.Payload) == 0 {
		return errors.New("payload is required")
	}
	return nil
}

func (m RawMessage) PayloadHash() string {
	h := sha256.Sum256(m.Payload)
	return hex.EncodeToString(h[:])
}

// MaxRawPublishAttempts bounds the automatic queue retries of one archived
// message. Retries back off exponentially from 30 seconds, so the last one
// happens about a day after archiving; afterwards the message stays archived
// and counted as stalled (raw_publish_stalled) until replayed.
const MaxRawPublishAttempts = 12

type RawArchiveIndex struct {
	MessageID        string `json:"messageId"`
	TenantID         string `json:"tenantId"`
	ProductID        string `json:"productId"`
	DeviceID         string `json:"deviceId"`
	Protocol         string `json:"protocol"`
	PayloadFormat    string `json:"payloadFormat"`
	ObjectBucket     string `json:"objectBucket"`
	ObjectKey        string `json:"objectKey"`
	ObjectOffset     int64  `json:"objectOffset"`
	PayloadHash      string `json:"payloadHash"`
	PayloadSize      int    `json:"payloadSize"`
	ReceivedAt       int64  `json:"receivedAt"`
	ArchivedAt       int64  `json:"archivedAt"`
	PublishedAt      int64  `json:"publishedAt,omitempty"`
	PublishAttempts  int    `json:"publishAttempts,omitempty"`
	LastPublishError string `json:"lastPublishError,omitempty"`
	ParseAttemptedAt int64  `json:"parseAttemptedAt,omitempty"`
	ParseError       string `json:"parseError,omitempty"`
	// Parsed and parsedMessageType are response metadata populated by the API;
	// they are not persisted in the archive index table.
	Parsed            bool   `json:"parsed,omitempty"`
	ParsedMessageType string `json:"parsedMessageType,omitempty"`
	Parser            string `json:"parser,omitempty"`
}

type MessageType string

const (
	PropertyReport MessageType = "PROPERTY_REPORT"
	EventReport    MessageType = "EVENT_REPORT"
	StateChange    MessageType = "STATE_CHANGE"
	AlarmReport    MessageType = "ALARM_REPORT"
	CommandReply   MessageType = "COMMAND_REPLY"
	LogReport      MessageType = "LOG_REPORT"
)

type StandardMessage struct {
	MessageID     string            `json:"messageId"`
	RawMessageID  string            `json:"rawMessageId"`
	TenantID      string            `json:"tenantId"`
	ProductID     string            `json:"productId"`
	DeviceID      string            `json:"deviceId"`
	MessageType   MessageType       `json:"messageType"`
	Timestamp     int64             `json:"timestamp"`
	Properties    map[string]any    `json:"properties,omitempty"`
	Event         map[string]any    `json:"event,omitempty"`
	Tags          map[string]string `json:"tags,omitempty"`
	Raw           map[string]any    `json:"raw,omitempty"`
	Parser        string            `json:"parser"`
	ParserVersion string            `json:"parserVersion"`
}

type DeviceState struct {
	// Version is the optimistic-concurrency version of the stored row; it is
	// not part of the API or cached JSON (repositories read it from storage).
	Version             int64  `json:"-"`
	TenantID            string `json:"tenantId"`
	ProductID           string `json:"productId"`
	DeviceID            string `json:"deviceId"`
	ConnectionStatus    string `json:"connectionStatus"`
	DataStatus          string `json:"dataStatus"`
	BusinessStatus      string `json:"businessStatus"`
	LastConnectAt       int64  `json:"lastConnectAt,omitempty"`
	LastDisconnectAt    int64  `json:"lastDisconnectAt,omitempty"`
	LastSeenAt          int64  `json:"lastSeenAt,omitempty"`
	LastMessageID       string `json:"lastMessageId,omitempty"`
	ReportIntervalSec   int64  `json:"reportIntervalSec"`
	OfflineToleranceSec int64  `json:"offlineToleranceSec"`
	OfflineAt           int64  `json:"offlineAt,omitempty"`
	OfflineRetryAt      int64  `json:"offlineRetryAt,omitempty"`
	OfflineDetectedAt   int64  `json:"offlineDetectedAt,omitempty"`
	StatusSource        string `json:"statusSource"`
	Reason              string `json:"reason,omitempty"`
}

// OfflineDeadline is when a device that keeps silent becomes offline.
func (s DeviceState) OfflineDeadline() int64 {
	return s.LastSeenAt + (s.ReportIntervalSec+s.OfflineToleranceSec)*1000
}

// OfflineStatus is the business status of a silent device: a still-open
// connection is only suspected offline.
func (s DeviceState) OfflineStatus() string {
	if s.ConnectionStatus == "CONNECTED" {
		return "SUSPECTED_OFFLINE"
	}
	return "OFFLINE"
}

// OfflineCheckAt is when the offline scan must look at this state, or 0
// when nothing would change: never seen, or already marked offline for the
// current deadline and connection status. Stores index it so the scan reads
// only the devices that are due.
func (s DeviceState) OfflineCheckAt() int64 {
	if s.LastSeenAt == 0 {
		return 0
	}
	if s.StatusSource == "DEVICE_DISABLED" && s.BusinessStatus == "OFFLINE" {
		return 0
	}
	deadline := s.OfflineDeadline()
	if s.DataStatus == "SILENT" && s.BusinessStatus == s.OfflineStatus() && s.OfflineAt == deadline {
		return s.OfflineRetryAt
	}
	return deadline
}

// Product describes a managed device product and the protocol package used to
