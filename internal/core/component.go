package core

import (
	"context"
	"crypto/sha256"
	"fmt"
	"iot-platform/internal/model"
	"sort"
)

func (e *Engine) applyComponentAlarms(ctx context.Context, msg model.StandardMessage, components []model.ComponentStatus) ([]string, error) {
	var ids []string
	if len(components) == 0 {
		return ids, nil
	}
	// A controller reports up to hundreds of components in one message; the
	// device name and cameras are the same for all of them, and pending
	// outbox events are drained once after every component is stored.
	deviceName := e.alarmDeviceName(ctx, msg.TenantID, msg.DeviceID)
	cameras, _ := e.ListCameraSummaries(ctx, msg.TenantID, msg.DeviceID)
	defer e.flushOutbox(ctx)
	for _, component := range components {
		if len(component.Alarms) == 0 {
			continue
		}
		location := e.alarmLocation(ctx, msg.TenantID, msg.DeviceID, component.ID)
		kinds := make([]string, 0, len(component.Alarms))
		for kind := range component.Alarms {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			now := e.Clock.Now().UnixMilli()
			a := model.Alarm{ID: id("alarm"), TenantID: msg.TenantID, DeviceID: msg.DeviceID, DeviceName: deviceName,
				RuleID: fmt.Sprintf("%s%s:component:%x", directAlarmRulePrefix, kind, sha256.Sum256([]byte(component.ID))), TriggerID: msg.MessageID,
				ComponentID: component.ID, ComponentName: component.Name, ComponentLocation: component.Location,
				Content:   componentAlarmContent(component),
				AlarmType: kind, AlarmLevel: "HIGH", Status: "ACTIVE", Source: "device", FirstTriggeredAt: now, LastTriggeredAt: now, TriggerCount: 1,
				CityCode: tag(msg, "cityCode", "unknown"), DistrictCode: tag(msg, "districtCode", "unknown"), BuildingID: tag(msg, "buildingId", "unknown"), AreaID: tag(msg, "areaId", ""), DeviceType: tag(msg, "deviceType", msg.ProductID),
				Details: map[string]any{"message": msg, "component": component, "direct": true}}
			a.Cameras, a.Location = cameras, location
			var saved model.Alarm
			var event string
			var err error
			if externalAlarmEvent(msg) {
				saved, event, err = e.applyExternalComponentAlarm(ctx, a, msg, component.Alarms[kind])
			} else {
				saved, event, err = e.Repo.ApplyComponentAlarm(ctx, a, model.ComponentAlarmState{Timestamp: component.Timestamp, MessageID: msg.MessageID, Active: component.Alarms[kind]})
			}
			if err != nil {
				return nil, err
			}
			if saved.ID != "" {
				ids = append(ids, saved.ID)
			}
			if event == "recovered" {
				// TopicAlarmRecovered is committed atomically in the outbox by
				// ApplyComponentAlarm and drained by defer e.flushOutbox(ctx).
				e.publishRealtime(ctx, model.TopicAlarmRecovered, saved.MQTTTopic("recovered"), mustJSON(saved))
			} else if event != "" {
				payload := mustJSON(saved)
				if err = e.Bus.Publish(ctx, model.TopicAlarmRaised, saved.ID, payload); err != nil {
					return nil, err
				}
				if e.Realtime != nil {
					if err = e.Realtime.Publish(ctx, saved.MQTTTopic(event), payload, 1, false); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return ids, nil
}

// A normal flag only clears its own category; connection/registration packets
// and omitted flags carry no recovery evidence.
func directAlarmTypeCleared(msg model.StandardMessage, kind string) bool {
	keys := map[string][]string{
		"FIRE": {"fireAlarm"}, "SMOKE_DETECTED": {"smoke", "smokeDetected"},
		"DEVICE_FAULT":   {"fault", "powerFault", "openCircuit", "shortCircuit", "removed", "sensorFault", "upgradeFault"},
		"DEVICE_OFFLINE": {"offline"}, "MANUAL_ALARM": {"alarm"},
	}[kind]
	found := false
	for _, key := range keys {
		if value, ok := messageValue(msg, key); ok {
			if truthy(value) {
				return false
			}
			found = true
		}
	}
	return found
}

// componentAlarmContent names the component and where it is installed.
func componentAlarmContent(component model.ComponentStatus) string {
	name := component.Name
	if name == "" {
		name = component.ID
	}
	if component.Location == "" {
		return name
	}
	return name + "（" + component.Location + "）"
}
