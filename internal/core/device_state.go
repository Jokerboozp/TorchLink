package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"iot-platform/internal/logkey"
	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

func (e *Engine) nowMilli() int64 {
	if e.Clock != nil {
		return e.Clock.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// DeviceOrGatewayDisabled reports whether the device or its parent gateway is DISABLED.
func (e *Engine) DeviceOrGatewayDisabled(ctx context.Context, tenant, deviceID string) bool {
	return e.deviceOrGatewayDisabled(ctx, tenant, deviceID)
}

func (e *Engine) deviceOrGatewayDisabled(ctx context.Context, tenant, deviceID string) bool {
	if e.Repo == nil || tenant == "" || deviceID == "" {
		return false
	}
	dev, err := e.Repo.GetManagedDevice(ctx, tenant, deviceID)
	if err != nil {
		return false
	}
	if dev.Status == "DISABLED" {
		return true
	}
	if dev.GatewayID != "" {
		if gw, gwErr := e.Repo.GetManagedDevice(ctx, tenant, dev.GatewayID); gwErr == nil && gw.Status == "DISABLED" {
			return true
		}
	}
	return false
}

// MarkDeviceDisabled forcefully transitions a disabled device (or child of a
// disabled gateway) to OFFLINE/DISCONNECTED regardless of historical open alarms.
func (e *Engine) MarkDeviceDisabled(ctx context.Context, tenant, productID, deviceID, reason string) error {
	if e == nil || e.Repo == nil || tenant == "" || deviceID == "" {
		return nil
	}
	unlock := e.lockDeviceState(tenant, deviceID)
	before, after, written, err := e.markDeviceDisabledLocked(ctx, tenant, productID, deviceID, reason)
	unlock()
	if err == nil && written {
		e.publishStateChange(ctx, before, after)
	}
	return err
}

// markDeviceDisabledLocked updates a disabled device's state while the caller
// already holds lockDeviceState(tenant, deviceID). Callers must release the
// lock before invoking publishStateChange so MQTT echoes cannot re-enter the
// same bucket lock.
func (e *Engine) markDeviceDisabledLocked(ctx context.Context, tenant, productID, deviceID, reason string) (before, after model.DeviceState, written bool, err error) {
	if e == nil || e.Repo == nil || tenant == "" || deviceID == "" {
		return before, after, false, nil
	}
	now := e.nowMilli()
	if reason == "" {
		reason = "设备已停用"
	}
	return e.mutateDeviceState(ctx, tenant, deviceID, func(current *model.DeviceState, found bool) (bool, error) {
		if found &&
			current.BusinessStatus == "OFFLINE" &&
			current.ConnectionStatus == "DISCONNECTED" &&
			current.StatusSource == "DEVICE_DISABLED" {
			return false, nil
		}
		if !found {
			*current = model.DeviceState{
				TenantID:  tenant,
				ProductID: productID,
				DeviceID:  deviceID,
			}
		} else if current.ProductID == "" {
			current.ProductID = productID
		}
		current.ConnectionStatus = "DISCONNECTED"
		current.DataStatus = "SILENT"
		current.BusinessStatus = "OFFLINE"
		current.LastDisconnectAt = now
		current.OfflineAt = now
		current.OfflineDetectedAt = now
		current.OfflineRetryAt = 0
		current.StatusSource = "DEVICE_DISABLED"
		current.Reason = reason
		return true, nil
	})
}

// MarkGatewayAndChildrenDisabled marks the device offline and, if it is a gateway,
// cascades offline state to all registered child devices under it.
func (e *Engine) MarkGatewayAndChildrenDisabled(ctx context.Context, dev model.ManagedDevice) error {
	if err := e.MarkDeviceDisabled(ctx, dev.TenantID, dev.ProductID, dev.ID, "设备已停用"); err != nil {
		return err
	}
	if !dev.IsGateway() || e.Repo == nil {
		return nil
	}
	for offset := 0; ; {
		children, total, err := e.Repo.ListManagedDeviceChildren(ctx, dev.TenantID, dev.ID, 100, offset)
		if err != nil {
			return err
		}
		for _, child := range children {
			if err := e.MarkDeviceDisabled(ctx, dev.TenantID, child.ProductID, child.ID, "所属主设备已停用"); err != nil {
				return err
			}
		}
		offset += len(children)
		if len(children) == 0 || offset >= total {
			break
		}
	}
	return nil
}

func (e *Engine) touchState(ctx context.Context, msg model.StandardMessage) error {
	if e.deviceOrGatewayDisabled(ctx, msg.TenantID, msg.DeviceID) {
		return nil
	}
	unlock := e.lockDeviceState(msg.TenantID, msg.DeviceID)
	before, after, written, err := e.mutateDeviceState(ctx, msg.TenantID, msg.DeviceID, func(state *model.DeviceState, found bool) (bool, error) {
		if !found {
			state.ReportIntervalSec, state.OfflineToleranceSec = e.deviceTiming(ctx, msg.TenantID, msg.ProductID, msg.DeviceID)
		}
		return nextMessageState(state, found, msg, false, false), nil
	})
	unlock()
	if err == nil && written {
		e.publishStateChange(ctx, before, after)
	}
	return err
}

// nextMessageState applies one processed message to the device state and
// reports whether it must be written. With reconcile the business status
// follows the device's open alarms.
func nextMessageState(state *model.DeviceState, found bool, msg model.StandardMessage, reconcile, open bool) bool {
	if !found {
		interval, tolerance := state.ReportIntervalSec, state.OfflineToleranceSec
		if interval <= 0 {
			interval, tolerance = model.DefaultReportIntervalSec, model.DefaultOfflineToleranceSec
		}
		*state = model.DeviceState{TenantID: msg.TenantID, ProductID: msg.ProductID, DeviceID: msg.DeviceID, ReportIntervalSec: interval, OfflineToleranceSec: tolerance, ConnectionStatus: "UNKNOWN"}
	}
	// Late retransmissions remain archived but must not roll back current state.
	late := msg.Timestamp < state.LastSeenAt
	if late && !reconcile {
		return false
	}
	previous := *state
	old := state.BusinessStatus
	state.OfflineRetryAt = 0
	state.DataStatus = "ACTIVE"
	if msg.MessageType == model.AlarmReport || strings.EqualFold(old, "ALARM") {
		state.BusinessStatus = "ALARM"
	} else {
		state.BusinessStatus = "ONLINE"
		state.Reason = ""
	}
	state.LastSeenAt = msg.Timestamp
	state.LastMessageID = msg.MessageID
	state.StatusSource = "RAW_MESSAGE"
	if msg.MessageType == model.StateChange {
		if status, ok := msg.Properties["connectionStatus"].(string); ok && (status == "CONNECTED" || status == "DISCONNECTED" || status == "UNKNOWN") {
			state.ConnectionStatus = status
			if status == "CONNECTED" {
				state.LastConnectAt = msg.Timestamp
			} else if status == "DISCONNECTED" {
				state.LastDisconnectAt = msg.Timestamp
			}
		}
	}
	if late {
		*state = previous
	}
	if reconcile {
		if open {
			state.BusinessStatus = "ALARM"
			state.StatusSource = "ACTIVE_ALARM"
			state.Reason = "存在活动告警"
		} else if !late || state.BusinessStatus == "ALARM" {
			state.BusinessStatus = "ONLINE"
			state.StatusSource = "RAW_MESSAGE"
			state.Reason = ""
		}
	}
	return true
}

func (e *Engine) syncDeviceBusinessStatus(ctx context.Context, tenant, product, device string) error {
	if e.deviceOrGatewayDisabled(ctx, tenant, device) {
		return e.MarkDeviceDisabled(ctx, tenant, product, device, "设备已停用")
	}
	unlock := e.lockDeviceState(tenant, device)
	before, after, written, err := e.mutateDeviceState(ctx, tenant, device, func(state *model.DeviceState, found bool) (bool, error) {
		if !found {
			return false, nil
		}
		open, err := e.hasOpenAlarm(ctx, tenant, device)
		if err != nil {
			return false, err
		}
		nextStatus, source, reason := "ONLINE", "RAW_MESSAGE", ""
		if open {
			nextStatus, source, reason = "ALARM", "ACTIVE_ALARM", "存在活动告警"
		} else if state.DataStatus == "SILENT" || (state.OfflineAt > 0 && state.LastSeenAt < state.OfflineAt) {
			nextStatus, source, reason = state.OfflineStatus(), "RAW_MESSAGE_TIMEOUT", ""
		}
		if state.ProductID == "" {
			state.ProductID = product
		}
		state.BusinessStatus, state.StatusSource, state.Reason = nextStatus, source, reason
		return true, nil
	})
	unlock()
	if err == nil && written {
		e.publishStateChange(ctx, before, after)
	}
	return err
}

func (e *Engine) hasOpenAlarm(ctx context.Context, tenant, device string) (bool, error) {
	return e.Repo.HasOpenAlarm(ctx, tenant, device)
}

func (e *Engine) handleState(ctx context.Context, b []byte) error {
	var state model.DeviceState
	if err := json.Unmarshal(b, &state); err == nil && state.DeviceID != "" {
		return e.UpdateDeviceState(ctx, state)
	}
	var msg model.StandardMessage
	if err := json.Unmarshal(b, &msg); err != nil {
		return model.Permanent(err)
	}
	return e.touchState(ctx, msg)
}

func (e *Engine) UpdateDeviceState(ctx context.Context, state model.DeviceState) error {
	unlock := e.lockDeviceState(state.TenantID, state.DeviceID)
	before, after, written, err := e.updateDeviceStateLocked(ctx, state)
	unlock()
	if err == nil && written {
		e.publishStateChange(ctx, before, after)
	}
	return err
}

// updateDeviceStateLocked merges state into the stored state (preserving
// existing timing and identity fields when incoming fields are zero and
// respecting open alarms), version-checked against concurrent writers.
// Callers must hold lockDeviceState(state.TenantID, state.DeviceID).
func (e *Engine) updateDeviceStateLocked(ctx context.Context, state model.DeviceState) (model.DeviceState, model.DeviceState, bool, error) {
	if e.deviceOrGatewayDisabled(ctx, state.TenantID, state.DeviceID) {
		return e.markDeviceDisabledLocked(ctx, state.TenantID, state.ProductID, state.DeviceID, "设备已停用")
	}
	return e.mutateDeviceState(ctx, state.TenantID, state.DeviceID, func(current *model.DeviceState, found bool) (bool, error) {
		next := state
		if found {
			if next.ProductID == "" {
				next.ProductID = current.ProductID
			}
			if next.LastSeenAt == 0 {
				next.LastSeenAt = current.LastSeenAt
			}
			if next.LastMessageID == "" {
				next.LastMessageID = current.LastMessageID
			}
			if next.ReportIntervalSec == 0 {
				next.ReportIntervalSec = current.ReportIntervalSec
			}
			if next.OfflineToleranceSec == 0 {
				next.OfflineToleranceSec = current.OfflineToleranceSec
			}
			if next.OfflineAt == 0 {
				next.OfflineAt = current.OfflineAt
			}
			if next.OfflineDetectedAt == 0 {
				next.OfflineDetectedAt = current.OfflineDetectedAt
			}
			if next.DataStatus == "" {
				next.DataStatus = current.DataStatus
			}
			if next.ConnectionStatus == "" {
				next.ConnectionStatus = current.ConnectionStatus
			}
			if next.LastConnectAt == 0 {
				next.LastConnectAt = current.LastConnectAt
			}
			if next.LastDisconnectAt == 0 {
				next.LastDisconnectAt = current.LastDisconnectAt
			}
		}
		if !strings.EqualFold(next.BusinessStatus, "ALARM") {
			open, err := e.hasOpenAlarm(ctx, state.TenantID, state.DeviceID)
			if err != nil {
				return false, err
			}
			if open {
				next.BusinessStatus = "ALARM"
				next.StatusSource = "ACTIVE_ALARM"
				next.Reason = "存在活动告警"
			}
		}
		*current = next
		return true, nil
	})
}

// ScanOffline marks silent devices offline. Each device is re-evaluated on
// its freshest state inside a version-checked write, so a report that arrived
// after the listing is never overwritten by the stale snapshot.
func (e *Engine) ScanOffline(ctx context.Context) error {
	now := e.Clock.Now().UnixMilli()
	for ctx.Err() == nil {
		// Only devices whose check time has passed are read, in batches.
		states, err := e.Repo.ListOfflineDue(ctx, now, offlineScanBatch)
		if err != nil {
			return err
		}
		writtenAny := false
		for _, listed := range states {
			if ctx.Err() != nil {
				break
			}
			unlock := e.lockDeviceState(listed.TenantID, listed.DeviceID)
			before, after, written, err := e.mutateDeviceState(ctx, listed.TenantID, listed.DeviceID, func(s *model.DeviceState, found bool) (bool, error) {
				check := s.OfflineCheckAt()
				if !found || check == 0 || check >= now {
					return false, nil
				}
				deadline := s.OfflineDeadline()
				if e.deviceOrGatewayDisabled(ctx, s.TenantID, s.DeviceID) {
					if s.BusinessStatus == "OFFLINE" && s.ConnectionStatus == "DISCONNECTED" && s.DataStatus == "SILENT" && s.StatusSource == "DEVICE_DISABLED" && s.OfflineRetryAt == 0 {
						return false, nil
					}
					s.ConnectionStatus = "DISCONNECTED"
					s.DataStatus = "SILENT"
					s.BusinessStatus = "OFFLINE"
					s.OfflineAt = deadline
					s.OfflineDetectedAt = now
					s.OfflineRetryAt = 0
					s.StatusSource = "DEVICE_DISABLED"
					if s.Reason == "" {
						s.Reason = "设备已停用"
					}
					return true, nil
				}
				offlineStatus := s.OfflineStatus()
				hasAlarm := strings.EqualFold(s.BusinessStatus, "ALARM")
				if !hasAlarm {
					var alarmErr error
					hasAlarm, alarmErr = e.hasOpenAlarm(ctx, s.TenantID, s.DeviceID)
					if alarmErr != nil {
						return false, alarmErr
					}
				}
				if hasAlarm && s.DataStatus == "SILENT" && s.OfflineAt == deadline && (s.OfflineRetryAt == 0 || s.OfflineRetryAt >= now) {
					return false, nil
				}
				s.DataStatus = "SILENT"
				s.OfflineAt = deadline
				s.OfflineDetectedAt = now
				s.OfflineRetryAt = 0
				if hasAlarm {
					s.BusinessStatus = "ALARM"
					if s.StatusSource == "" {
						s.StatusSource = "ACTIVE_ALARM"
					}
				} else {
					s.BusinessStatus = offlineStatus
					s.StatusSource = "RAW_MESSAGE_TIMEOUT"
				}
				if offlineStatus == "OFFLINE" {
					dev, err := e.Repo.GetManagedDevice(ctx, s.TenantID, s.DeviceID)
					if err != nil && !errors.Is(err, model.ErrNotFound) {
						return false, err
					}
					if err == nil {
						if dev.MaintenanceUntil > now {
							s.OfflineRetryAt = dev.MaintenanceUntil
						}
						gwOffline, gwErr := e.parentGatewayOffline(ctx, s.TenantID, dev)
						if gwErr != nil {
							return false, gwErr
						}
						if gwOffline && !hasAlarm {
							s.Reason = "所属主设备离线"
						} else if !gwOffline && s.Reason == "所属主设备离线" {
							s.Reason = ""
						}
					} else if s.Reason == "所属主设备离线" {
						s.Reason = ""
					}
				} else if s.Reason == "所属主设备离线" {
					s.Reason = ""
				}
				return true, nil
			})
			if err == nil && written && after.BusinessStatus == "OFFLINE" && after.OfflineRetryAt == 0 && after.Reason != "所属主设备离线" && after.StatusSource != "DEVICE_DISABLED" {
				if alarmErr := e.maybeRaiseOfflineAlarm(ctx, after, now); alarmErr != nil {
					if e.Log != nil {
						e.Log.Warn("raise offline timeout alarm failed; scheduling retry", logkey.Tenant, after.TenantID, logkey.Device, after.DeviceID, "error", alarmErr)
					}
					_, updated, retryWritten, _ := e.mutateDeviceState(ctx, after.TenantID, after.DeviceID, func(s *model.DeviceState, found bool) (bool, error) {
						if !found || s.Version != after.Version {
							return false, nil
						}
						s.OfflineRetryAt = now + 30000
						return true, nil
					})
					if retryWritten {
						after = updated
					}
				}
			}
			unlock()
			if err != nil {
				return err
			}
			if written {
				writtenAny = true
				e.publishStateChange(ctx, before, after)
			}
		}
		if len(states) < offlineScanBatch || !writtenAny {
			return nil
		}
	}
	return ctx.Err()
}

const offlineScanBatch = 1000

// parentGatewayOffline reports whether a child device's parent gateway is
// already offline or silent, so redundant child offline alarms can be suppressed.
func (e *Engine) parentGatewayOffline(ctx context.Context, tenantID string, dev model.ManagedDevice) (bool, error) {
	if dev.DeviceRole != "CHILD" || dev.GatewayID == "" {
		return false, nil
	}
	gw, err := e.Repo.GetDeviceState(ctx, tenantID, dev.GatewayID)
	if errors.Is(err, model.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return gw.BusinessStatus == "OFFLINE" || gw.BusinessStatus == "SUSPECTED_OFFLINE" || gw.DataStatus == "SILENT", nil
}

// OfflineTimeoutRuleID is the synthetic rule ID for product-configured offline alarms.
const OfflineTimeoutRuleID = "system:offline-timeout"

func (e *Engine) maybeRaiseOfflineAlarm(ctx context.Context, state model.DeviceState, now int64) error {
	if state.ProductID == "" || state.Reason == "所属主设备离线" {
		return nil
	}
	product, err := e.cachedProduct(ctx, state.TenantID, state.ProductID)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return err
	}
	if !product.OfflineAlarmEnabled {
		return nil
	}
	level := strings.ToUpper(strings.TrimSpace(product.OfflineAlarmLevel))
	switch level {
	case "CRITICAL", "HIGH", "MEDIUM", "LOW":
	default:
		level = "MEDIUM"
	}
	a := model.Alarm{
		ID:               id("alarm"),
		TenantID:         state.TenantID,
		RuleID:           OfflineTimeoutRuleID,
		TriggerID:        "offline_" + state.DeviceID,
		DeviceID:         state.DeviceID,
		DeviceName:       e.alarmDeviceName(ctx, state.TenantID, state.DeviceID),
		AlarmType:        "DEVICE_OFFLINE",
		AlarmLevel:       level,
		Status:           "ACTIVE",
		Source:           "system",
		DeviceType:       state.ProductID,
		FirstTriggeredAt: now,
		LastTriggeredAt:  now,
		TriggerCount:     1,
		Content:          "设备超过心跳周期未上报，判定为超时离线",
		Details: map[string]any{
			"lastSeenAt":          state.LastSeenAt,
			"offlineAt":           state.OfflineAt,
			"reportIntervalSec":   state.ReportIntervalSec,
			"offlineToleranceSec": state.OfflineToleranceSec,
		},
	}
	a.Location = e.alarmLocation(ctx, state.TenantID, state.DeviceID, "")
	saved, created, err := e.Repo.UpsertAlarm(ctx, a)
	if err != nil {
		return err
	}
	if created {
		if e.Metrics != nil {
			e.Metrics.Inc("alarm_trigger_total")
		}
		payload, _ := json.Marshal(saved)
		e.publishEvent(ctx, model.TopicAlarmRaised, saved.ID, saved.MQTTTopic("raised"), payload)
		e.flushOutbox(ctx)
	}
	return nil
}

func (e *Engine) recoverOfflineTimeoutAlarms(ctx context.Context, tenant, deviceID string) error {
	recovered := false
	defer func() {
		if recovered {
			e.flushOutbox(ctx)
		}
	}()
	for _, status := range []string{"ACTIVE", "ACKED"} {
		err := e.recoverMatchingAlarms(ctx, ports.AlarmFilter{
			TenantID: tenant,
			DeviceID: deviceID,
			Status:   status,
			RuleID:   OfflineTimeoutRuleID,
			Summary:  true,
			Limit:    alarmRecoveryBatchSize,
		}, func(listed model.Alarm) bool {
			return listed.RuleID == OfflineTimeoutRuleID
		}, func(model.Alarm) {
			recovered = true
		})
		if err != nil {
			return err
		}
	}
	return nil
}
