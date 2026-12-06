package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

type RuleCondition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    any    `json:"value"`
}

type RuleAction struct {
	Type     string `json:"type"`
	CameraID string `json:"cameraId,omitempty"`
	Page     string `json:"page,omitempty"`
}

type AlarmRule struct {
	ID              string          `json:"id"`
	TenantID        string          `json:"tenantId"`
	ProductID       string          `json:"productId,omitempty"`
	Name            string          `json:"name"`
	Description     string          `json:"description,omitempty"`
	AlarmType       string          `json:"alarmType"`
	Level           string          `json:"level"`
	Conditions      []RuleCondition `json:"conditions"`
	Match           string          `json:"match"`
	DurationSeconds int64           `json:"durationSeconds"`
	Recovery        []RuleCondition `json:"recovery,omitempty"`
	Actions         []RuleAction    `json:"actions,omitempty"`
	Expression      string          `json:"expression,omitempty"`
	Enabled         bool            `json:"enabled"`
	Version         int             `json:"version"`
	CreatedAt       int64           `json:"createdAt"`
	UpdatedAt       int64           `json:"updatedAt"`
}

// RulePending records the first observation of a duration-based rule match.
// It is persisted so a process restart does not silently reset the timer.
type RulePending struct {
	TenantID  string `json:"tenantId"`
	RuleID    string `json:"ruleId"`
	DeviceID  string `json:"deviceId"`
	Since     int64  `json:"since"`
	UpdatedAt int64  `json:"updatedAt"`
}

type UIActionEvent struct {
	ID          string     `json:"id"`
	TenantID    string     `json:"tenantId"`
	RuleID      string     `json:"ruleId"`
	AlarmID     string     `json:"alarmId"`
	DeviceID    string     `json:"deviceId"`
	Action      RuleAction `json:"action"`
	TriggeredAt int64      `json:"triggeredAt"`
}

type Alarm struct {
	// Version is the optimistic-concurrency version of the stored row.
	Version           int64           `json:"-"`
	ComponentID       string          `json:"componentId,omitempty"`
	ComponentName     string          `json:"componentName,omitempty"`
	ComponentLocation string          `json:"componentLocation,omitempty"`
	ID                string          `json:"alarmId"`
	TenantID          string          `json:"tenantId"`
	RuleID            string          `json:"ruleId"`
	TriggerID         string          `json:"triggerId,omitempty"`
	DeviceID          string          `json:"deviceId"`
	DeviceName        string          `json:"deviceName,omitempty"`
	AlarmType         string          `json:"alarmType"`
	Content           string          `json:"content,omitempty"`
	AlarmLevel        string          `json:"alarmLevel"`
	Status            string          `json:"status"`
	Source            string          `json:"source"`
	CityCode          string          `json:"cityCode"`
	DistrictCode      string          `json:"districtCode"`
	BuildingID        string          `json:"buildingId"`
	DeviceType        string          `json:"deviceType"`
	AreaID            string          `json:"areaId,omitempty"`
	FirstTriggeredAt  int64           `json:"firstTriggeredAt"`
	LastTriggeredAt   int64           `json:"lastTriggeredAt"`
	TriggerCount      int             `json:"triggerCount"`
	RecoveredAt       int64           `json:"recoveredAt,omitempty"`
	AckedAt           int64           `json:"ackedAt,omitempty"`
	ClosedAt          int64           `json:"closedAt,omitempty"`
	Confidence        float64         `json:"confidence,omitempty"`
	MultiSource       bool            `json:"multiSource"`
	Cameras           []CameraSummary `json:"cameras,omitempty"`
	Details           map[string]any  `json:"details,omitempty"`
	// Disposition records what the on-site verification found.
	Disposition *AlarmDisposition `json:"disposition,omitempty"`
	// Location is the site position of the device or component when the
	// alarm was raised.
	Location *AlarmLocation `json:"location,omitempty"`
	// Attachments are photos and documents added while handling the alarm.
	Attachments []AlarmAttachment `json:"attachments,omitempty"`
}

// Verification results of an alarm.
const (
	DispositionRealFire    = "REAL_FIRE"
	DispositionFalseAlarm  = "FALSE_ALARM"
	DispositionTest        = "TEST"
	DispositionMaintenance = "MAINTENANCE"
	DispositionFault       = "FAULT"
)

// AlarmDisposition is the outcome of verifying an alarm on site.
type AlarmDisposition struct {
	Result     string `json:"result"`
	Notes      string `json:"notes,omitempty"`
	Handler    string `json:"handler"`
	ArrivedAt  int64  `json:"arrivedAt,omitempty"`
	DispatchID string `json:"dispatchId,omitempty"`
	VerifiedAt int64  `json:"verifiedAt"`
	// The AI analysis the alarm had when it was verified, copied by the
	// platform so analysis quality can be compared with on-site results.
	AIAnalysisAt    int64  `json:"aiAnalysisAt,omitempty"`
	AIRiskLevel     string `json:"aiRiskLevel,omitempty"`
	AIPromptVersion string `json:"aiPromptVersion,omitempty"`
}

// ValidDispositionResult reports a known verification result.
func ValidDispositionResult(v string) bool {
	switch v {
	case DispositionRealFire, DispositionFalseAlarm, DispositionTest, DispositionMaintenance, DispositionFault:
		return true
	}
	return false
}

var fireAlarmTypes = map[string]bool{"FIRE": true, "FIRE_RISK": true, "SMOKE_DETECTED": true, "FLAME_DETECTED": true, "ELECTRICAL_FIRE": true, "MANUAL_ALARM": true, "GAS_LEAK": true}

// RequiresVerification reports alarms that must carry a verification result
// before they are closed: critical alarms and fire-type alarms.
func (a Alarm) RequiresVerification() bool {
	return strings.EqualFold(a.AlarmLevel, "CRITICAL") || fireAlarmTypes[strings.ToUpper(a.AlarmType)]
}

// ErrDispositionRequired refuses closing a fire alarm without verification.
var ErrDispositionRequired error = Invalid("火警及紧急告警须先填写核实结论再关闭")

func (a Alarm) MQTTTopic(eventType string) string {
	clean := func(v string) string {
		v = strings.Trim(strings.ReplaceAll(v, "/", "_"), " ")
		if v == "" {
			return "unknown"
		}
		return v
	}
	return fmt.Sprintf("/iot/alarm/%s/%s/%s/%s/%s/%s", clean(eventType), clean(a.CityCode), clean(a.DistrictCode), clean(a.BuildingID), clean(a.DeviceType), clean(a.DeviceID))
}

// OutboxEvent is a bus event committed in the same transaction as the state
// change that produced it; the engine relay publishes it afterwards.
type OutboxEvent struct {
	Seq     int64
	Topic   string
	Key     string
	Payload []byte
}

// AlarmReportEvent snapshots one accepted report: this report's details and
// time with the persisted alarm identity and accumulated trigger count.
func AlarmReportEvent(saved, report Alarm) OutboxEvent {
	report.ID = saved.ID
	report.FirstTriggeredAt = saved.FirstTriggeredAt
	report.TriggerCount = saved.TriggerCount
	report.Status = saved.Status
	payload, _ := json.Marshal(report)
	return OutboxEvent{Topic: TopicAlarmReported, Key: saved.ID, Payload: payload}
}

// AlarmRecoveredEvent snapshots an alarm transitioned to RECOVERED for
// transactional outbox delivery on TopicAlarmRecovered.
func AlarmRecoveredEvent(alarm Alarm) OutboxEvent {
	payload, _ := json.Marshal(alarm)
	return OutboxEvent{Topic: TopicAlarmRecovered, Key: alarm.ID, Payload: payload}
}

type VideoAlarmEvent struct {
	EventID      string         `json:"eventId"`
	Source       string         `json:"source"`
	TenantID     string         `json:"tenantId"`
	ProjectID    string         `json:"projectId"`
	CameraID     string         `json:"cameraId"`
	CameraName   string         `json:"cameraName"`
	AreaID       string         `json:"areaId"`
	AlarmType    string         `json:"alarmType"`
	AlarmName    string         `json:"alarmName"`
	AlarmLevel   string         `json:"alarmLevel"`
	Confidence   float64        `json:"confidence"`
	EventTime    int64          `json:"eventTime"`
	ReceivedAt   int64          `json:"receivedAt"`
	SnapshotURL  string         `json:"snapshotUrl,omitempty"`
	VideoClipURL string         `json:"videoClipUrl,omitempty"`
	CityCode     string         `json:"cityCode"`
	DistrictCode string         `json:"districtCode"`
	BuildingID   string         `json:"buildingId"`
	Location     map[string]any `json:"location,omitempty"`
	Raw          map[string]any `json:"raw,omitempty"`
}
