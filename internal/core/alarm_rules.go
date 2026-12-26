package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
)

// clearDuration forgets a duration rule's first match; rules without a
// duration never store one, so they cost no query per message.
func (e *Engine) clearDuration(ctx context.Context, rule model.AlarmRule, msg model.StandardMessage) error {
	if rule.DurationSeconds <= 0 {
		return nil
	}
	return e.Repo.DeleteRulePending(ctx, rule.TenantID, rule.ID, msg.DeviceID)
}

func (e *Engine) durationSatisfied(ctx context.Context, rule model.AlarmRule, msg model.StandardMessage) (bool, error) {
	tsMs := msg.Timestamp
	if tsMs <= 0 {
		tsMs = e.Clock.Now().UnixMilli()
	}
	now := tsMs / 1000
	since, found, err := e.Repo.GetRulePending(ctx, rule.TenantID, rule.ID, msg.DeviceID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, e.Repo.SaveRulePending(ctx, rule.TenantID, rule.ID, msg.DeviceID, now)
	}
	return now-since >= rule.DurationSeconds, nil
}

// deviceInMaintenance reports whether the device is currently within a
// configured maintenance/silence window.
func (e *Engine) deviceInMaintenance(ctx context.Context, tenantID, deviceID string, nowMs int64) bool {
	if deviceID == "" {
		return false
	}
	device, err := e.Repo.GetManagedDevice(ctx, tenantID, deviceID)
	return err == nil && device.MaintenanceUntil > nowMs
}

// ruleInCooldown reports whether a recently recovered or closed alarm for the
// same rule and device is still within CooldownSeconds.
func (e *Engine) ruleInCooldown(ctx context.Context, rule model.AlarmRule, deviceID string, nowMs int64) bool {
	if rule.CooldownSeconds <= 0 {
		return false
	}
	alarms, err := e.Repo.ListAlarms(ctx, ports.AlarmFilter{
		TenantID: rule.TenantID,
		DeviceID: deviceID,
		RuleID:   rule.ID,
		Summary:  true,
		Limit:    1,
	})
	if err != nil || len(alarms) == 0 {
		return false
	}
	latest := alarms[0]
	if latest.Status == "ACTIVE" || latest.Status == "ACKED" {
		return false
	}
	return nowMs-max(latest.LastTriggeredAt, latest.RecoveredAt, latest.ClosedAt) < rule.CooldownSeconds*1000
}

func (e *Engine) activeAlarmTriggerCount(ctx context.Context, tenant, deviceID, ruleID string) (int, bool, error) {
	alarms, err := e.Repo.ListAlarms(ctx, ports.AlarmFilter{
		TenantID: tenant,
		DeviceID: deviceID,
		RuleID:   ruleID,
		Summary:  true,
		Limit:    1,
	})
	if err != nil || len(alarms) == 0 {
		return 0, false, err
	}
	if alarms[0].Status == "ACTIVE" || alarms[0].Status == "ACKED" {
		return alarms[0].TriggerCount, true, nil
	}
	return 0, false, nil
}

func (e *Engine) raiseRuleAlarm(ctx context.Context, rule model.AlarmRule, msg model.StandardMessage) (model.Alarm, bool, error) {
	now := e.Clock.Now().UnixMilli()
	var prevCount int
	var hadOpen bool
	if len(rule.Actions) > 0 {
		var err error
		prevCount, hadOpen, err = e.activeAlarmTriggerCount(ctx, msg.TenantID, msg.DeviceID, rule.ID)
		if err != nil {
			return model.Alarm{}, false, err
		}
	}
	a := model.Alarm{ID: id("alarm"), TenantID: msg.TenantID, RuleID: rule.ID, TriggerID: msg.MessageID, DeviceID: msg.DeviceID, DeviceName: e.alarmDeviceName(ctx, msg.TenantID, msg.DeviceID), AlarmType: rule.AlarmType, AlarmLevel: rule.Level, Status: "ACTIVE", Source: "device", CityCode: tag(msg, "cityCode", "unknown"), DistrictCode: tag(msg, "districtCode", "unknown"), BuildingID: tag(msg, "buildingId", "unknown"), DeviceType: tag(msg, "deviceType", msg.ProductID), AreaID: tag(msg, "areaId", ""), FirstTriggeredAt: now, LastTriggeredAt: now, TriggerCount: 1, Content: alarmContent(msg, rule.Description, rule.Name), Details: map[string]any{"message": msg, "ruleName": rule.Name}}
	a.Location = e.alarmLocation(ctx, msg.TenantID, msg.DeviceID, "")
	saved, created, err := e.Repo.UpsertAlarm(ctx, a)
	if err != nil {
		return saved, false, err
	}
	reportChanged := created
	if !reportChanged && len(rule.Actions) > 0 {
		if hadOpen {
			reportChanged = saved.TriggerCount > prevCount
		} else {
			reportChanged = saved.TriggerCount > 1
		}
	}
	if created {
		if e.Metrics != nil {
			e.Metrics.Inc("alarm_trigger_total")
		}
		payload, _ := json.Marshal(saved)
		e.publishEvent(ctx, model.TopicAlarmRaised, saved.ID, saved.MQTTTopic("raised"), payload)
	}
	e.flushOutbox(ctx)
	// Alarm records are deduplicated while ACTIVE/ACKED, but a new matching
	// message must still execute the rule actions. Exact duplicate messages
	// keep the same trigger ID and trigger count and must not execute actions twice.
	if reportChanged {
		e.executeRuleActions(ctx, rule, saved, msg, now)
	}
	return saved, created, nil
}

func (e *Engine) executeRuleActions(ctx context.Context, rule model.AlarmRule, saved model.Alarm, msg model.StandardMessage, now int64) {
	for _, action := range rule.Actions {
		actType := strings.ToUpper(strings.TrimSpace(action.Type))
		targetDeviceID := strings.TrimSpace(action.DeviceID)
		if targetDeviceID == "" {
			targetDeviceID = msg.DeviceID
		}
		var floorID, pointID string
		switch actType {
		case "DISABLE_DEVICE":
			if targetDeviceID != "" {
				e.disableDeviceByRule(ctx, msg.TenantID, targetDeviceID, rule)
			}
		case "MAINTENANCE_SILENCE":
			if targetDeviceID != "" {
				e.silenceDeviceByRule(ctx, msg.TenantID, targetDeviceID, rule, action.DurationMinutes, now)
			}
		case "SNAPSHOT_EVIDENCE":
			e.snapshotEvidenceByRule(ctx, rule, saved, targetDeviceID, action.WindowMinutes, now)
		case "CAPTURE_CAMERA_SNAPSHOT":
			e.captureCameraSnapshotByRule(rule, saved)
		case "LOCATE_FLOORPLAN":
			loc := saved.Location
			if targetDeviceID != "" && targetDeviceID != msg.DeviceID {
				loc = e.alarmLocation(ctx, msg.TenantID, targetDeviceID, "")
			}
			if loc != nil {
				floorID = loc.FloorID
				pointID = loc.PointID
			}
		}
		event := model.UIActionEvent{
			ID:          id("ui_action"),
			TenantID:    msg.TenantID,
			RuleID:      rule.ID,
			AlarmID:     saved.ID,
			DeviceID:    msg.DeviceID,
			FloorID:     floorID,
			PointID:     pointID,
			Action:      action,
			TriggeredAt: now,
		}
		e.recordUIAction(event)
		actionPayload, _ := json.Marshal(event)
		e.publishEvent(ctx, model.TopicUIAction, event.ID, fmt.Sprintf("/iot/ui-action/%s", msg.TenantID), actionPayload)
	}
}

func (e *Engine) disableDeviceByRule(ctx context.Context, tenantID, deviceID string, rule model.AlarmRule) {
	dev, err := e.Repo.GetManagedDevice(ctx, tenantID, deviceID)
	if err != nil {
		if e.Log != nil {
			e.Log.Warn("rule action disable device skipped: device not found", "tenantId", tenantID, "deviceId", deviceID, "ruleId", rule.ID, "err", err)
		}
		return
	}
	if strings.EqualFold(dev.Status, "DISABLED") {
		return
	}
	dev.Status = "DISABLED"
	dev.UpdatedAt = e.Clock.Now().UnixMilli()
	if err := e.Repo.SaveManagedDevice(ctx, dev); err != nil {
		if e.Log != nil {
			e.Log.Warn("rule action disable device failed", "tenantId", tenantID, "deviceId", deviceID, "ruleId", rule.ID, "err", err)
		}
		return
	}
	if err := e.MarkGatewayAndChildrenDisabled(ctx, dev); err != nil && e.Log != nil {
		e.Log.Warn("rule action mark device disabled failed", "tenantId", tenantID, "deviceId", deviceID, "ruleId", rule.ID, "err", err)
	}
	e.RecordAudit(ctx, model.AuditLog{
		TenantID:   tenantID,
		Actor:      "rule:" + rule.ID,
		Action:     "rule.action.disable_device",
		TargetType: "device",
		TargetID:   deviceID,
		Details:    map[string]any{"ruleId": rule.ID, "ruleName": rule.Name},
		CreatedAt:  e.Clock.Now().UnixMilli(),
	})
}

func (e *Engine) silenceDeviceByRule(ctx context.Context, tenantID, deviceID string, rule model.AlarmRule, durationMinutes, now int64) {
	dev, err := e.Repo.GetManagedDevice(ctx, tenantID, deviceID)
	if err != nil {
		if e.Log != nil {
			e.Log.Warn("rule action maintenance silence skipped: device not found", "tenantId", tenantID, "deviceId", deviceID, "ruleId", rule.ID, "err", err)
		}
		return
	}
	mins := durationMinutes
	if mins <= 0 {
		mins = 60
	}
	if mins > 7*24*60 {
		mins = 7 * 24 * 60
	}
	until := now + mins*60*1000
	if dev.MaintenanceUntil >= until {
		return
	}
	dev.MaintenanceUntil = until
	dev.MaintenanceReason = "规则联动静默：" + rule.Name
	dev.UpdatedAt = now
	if err := e.Repo.SaveManagedDevice(ctx, dev); err != nil {
		if e.Log != nil {
			e.Log.Warn("rule action maintenance silence failed", "tenantId", tenantID, "deviceId", deviceID, "ruleId", rule.ID, "err", err)
		}
		return
	}
	e.RecordAudit(ctx, model.AuditLog{
		TenantID:   tenantID,
		Actor:      "rule:" + rule.ID,
		Action:     "rule.action.maintenance_silence",
		TargetType: "device",
		TargetID:   deviceID,
		Details:    map[string]any{"ruleId": rule.ID, "ruleName": rule.Name, "durationMinutes": mins, "until": until},
		CreatedAt:  now,
	})
}

func (e *Engine) snapshotEvidenceByRule(ctx context.Context, rule model.AlarmRule, saved model.Alarm, targetDeviceID string, windowMinutes, now int64) {
	if e.Archive == nil || saved.ID == "" {
		return
	}
	if len(saved.Attachments) >= model.MaxAlarmAttachments {
		return
	}
	mins := windowMinutes
	if mins <= 0 {
		mins = 30
	}
	if mins > 7*24*60 {
		mins = 7 * 24 * 60
	}
	startMs := now - mins*60*1000
	snapshot := map[string]any{
		"capturedAt":    now,
		"windowMinutes": mins,
		"windowStart":   startMs,
		"windowEnd":     now,
		"rule": map[string]any{
			"id":          rule.ID,
			"name":        rule.Name,
			"alarmType":   rule.AlarmType,
			"level":       rule.Level,
			"description": rule.Description,
		},
		"alarm": map[string]any{
			"alarmId":          saved.ID,
			"deviceId":         saved.DeviceID,
			"deviceName":       saved.DeviceName,
			"status":           saved.Status,
			"content":          saved.Content,
			"firstTriggeredAt": saved.FirstTriggeredAt,
			"lastTriggeredAt":  saved.LastTriggeredAt,
			"triggerCount":     saved.TriggerCount,
			"location":         saved.Location,
		},
		"targetDeviceId": targetDeviceID,
	}
	if targetDeviceID != "" {
		if dev, err := e.Repo.GetManagedDevice(ctx, saved.TenantID, targetDeviceID); err == nil {
			snapshot["device"] = map[string]any{
				"id":        dev.ID,
				"name":      dev.Name,
				"productId": dev.ProductID,
				"status":    dev.Status,
				"tags":      dev.Tags,
			}
		}
		if st, err := e.Repo.GetDeviceState(ctx, saved.TenantID, targetDeviceID); err == nil {
			snapshot["deviceState"] = st
		}
		if recent, err := e.Repo.ListRecentDeviceMessages(ctx, saved.TenantID, []string{targetDeviceID}, 50); err == nil {
			snapshot["recentTelemetry"] = recent[targetDeviceID]
		}
		if raws, err := e.Repo.ListRawIndexes(ctx, ports.RawFilter{
			TenantID: saved.TenantID,
			DeviceID: targetDeviceID,
			Start:    startMs,
			End:      now,
			Limit:    50,
		}); err == nil {
			snapshot["rawMessageIndexes"] = raws
		}
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	digest := sha256.Sum256(data)
	attID := NewAlarmAttachmentID()
	devPart := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(targetDeviceID)
	if devPart == "" {
		devPart = "device"
	}
	name := fmt.Sprintf("复盘证据_%s_%s.json", devPart, time.UnixMilli(now).Format("20060102_150405"))
	att := model.AlarmAttachment{
		ID:          attID,
		Name:        name,
		ContentType: "application/json",
		Size:        int64(len(data)),
		SHA256:      hex.EncodeToString(digest[:]),
	}
	key := model.AlarmAttachmentKey(saved.TenantID, saved.ID, attID)
	if _, err := e.Archive.PutObject(ctx, model.AlarmAttachmentBucket, key, bytes.NewReader(data), att.Size, att.ContentType); err != nil {
		if e.Log != nil {
			e.Log.Warn("rule action snapshot evidence store failed", "tenantId", saved.TenantID, "alarmId", saved.ID, "err", err)
		}
		return
	}
	if _, err := e.AddAlarmAttachment(ctx, saved.TenantID, saved.ID, att, "rule:"+rule.ID); err != nil {
		e.DeleteObjectLater(ctx, model.AlarmAttachmentBucket, key)
		if e.Log != nil {
			e.Log.Warn("rule action snapshot evidence attach failed", "tenantId", saved.TenantID, "alarmId", saved.ID, "err", err)
		}
	}
}

func (e *Engine) captureCameraSnapshotByRule(rule model.AlarmRule, saved model.Alarm) {
	if e.CaptureAlarmSnapshot == nil || saved.ID == "" {
		return
	}
	if len(saved.Attachments) >= model.MaxAlarmAttachments {
		return
	}
	key := saved.TenantID + "\x00" + saved.ID
	if _, loaded := e.snapshotInflight.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	baseCtx := e.runCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	go func() {
		defer e.snapshotInflight.Delete(key)
		snapCtx, cancel := context.WithTimeout(baseCtx, 12*time.Second)
		defer cancel()
		if err := e.CaptureAlarmSnapshot(snapCtx, saved); err != nil && e.Log != nil {
			e.Log.Warn("rule action capture camera snapshot failed", "tenantId", saved.TenantID, "alarmId", saved.ID, "ruleId", rule.ID, "err", err)
		}
	}()
}

const (
	uiActionRetention    = 5 * time.Minute
	uiActionMaxPerTenant = 20
)

func (e *Engine) recordUIAction(event model.UIActionEvent) {
	cutoff := e.Clock.Now().Add(-uiActionRetention).UnixMilli()
	e.uiActionsMu.Lock()
	defer e.uiActionsMu.Unlock()
	if e.uiActions == nil {
		e.uiActions = map[string][]model.UIActionEvent{}
	}
	list := e.uiActions[event.TenantID]
	kept := list[:0]
	for _, item := range list {
		if item.TriggeredAt >= cutoff {
			kept = append(kept, item)
		}
	}
	kept = append(kept, event)
	if len(kept) > uiActionMaxPerTenant {
		kept = append([]model.UIActionEvent(nil), kept[len(kept)-uiActionMaxPerTenant:]...)
	}
	e.uiActions[event.TenantID] = kept
}

// RecentUIActions returns recent rule UI actions for a tenant so HTTP polling
// delivers OPEN_PAGE linkages even without an optional MQTT broker, including
// across split worker/api processes backed by PostgreSQL.
func (e *Engine) RecentUIActions(ctx context.Context, tenantID string) []model.UIActionEvent {
	cutoff := e.Clock.Now().Add(-uiActionRetention).UnixMilli()
	if reader, ok := e.Repo.(interface {
		RecentUIActions(context.Context, string, int64, int) ([]model.UIActionEvent, error)
	}); ok {
		if items, err := reader.RecentUIActions(ctx, tenantID, cutoff, uiActionMaxPerTenant); err == nil {
			return items
		}
	}
	e.uiActionsMu.RLock()
	defer e.uiActionsMu.RUnlock()
	list := e.uiActions[tenantID]
	if len(list) == 0 {
		return nil
	}
	out := make([]model.UIActionEvent, 0, len(list))
	for _, item := range list {
		if item.TriggeredAt >= cutoff {
			out = append(out, item)
		}
	}
	return out
}

const alarmRecoveryBatchSize = 200

func (e *Engine) recoverAlarm(ctx context.Context, tenant, alarmID string) (model.Alarm, bool, error) {
	a, written, err := e.mutateAlarmWithOutbox(ctx, tenant, alarmID, func(a *model.Alarm) (bool, []model.OutboxEvent, error) {
		if a.Status != "ACTIVE" && a.Status != "ACKED" {
			return false, nil, nil
		}
		a.Status = "RECOVERED"
		a.RecoveredAt = e.Clock.Now().UnixMilli()
		return true, []model.OutboxEvent{model.AlarmRecoveredEvent(*a)}, nil
	})
	if err != nil || !written {
		return a, false, err
	}
	e.publishRealtime(ctx, model.TopicAlarmRecovered, a.MQTTTopic("recovered"), mustJSON(a))
	return a, true, nil
}

func (e *Engine) recoverMatchingAlarms(ctx context.Context, filter ports.AlarmFilter, match func(model.Alarm) bool, onRecovered func(model.Alarm)) error {
	if filter.Limit <= 0 {
		filter.Limit = alarmRecoveryBatchSize
	}
	offset := 0
	for {
		page := filter
		page.Offset = offset
		alarms, err := e.Repo.ListAlarms(ctx, page)
		if err != nil {
			return err
		}
		if len(alarms) == 0 {
			return nil
		}
		removed := false
		for _, listed := range alarms {
			if match != nil && !match(listed) {
				continue
			}
			alarm, written, err := e.recoverAlarm(ctx, listed.TenantID, listed.ID)
			if err != nil {
				return err
			}
			// Once recoverAlarm succeeds, the alarm is no longer ACTIVE/ACKED
			// (either we recovered it or a concurrent writer already closed/recovered it).
			removed = true
			if written && onRecovered != nil {
				onRecovered(alarm)
			}
		}
		if !removed {
			if len(alarms) < filter.Limit {
				return nil
			}
			offset += len(alarms)
			continue
		}
		if offset == 0 && len(alarms) < filter.Limit {
			return nil
		}
		offset = 0
	}
}

func (e *Engine) recoverOpenAlarms(ctx context.Context, base ports.AlarmFilter, match func(model.Alarm) bool) error {
	recovered := false
	defer func() {
		if recovered {
			e.flushOutbox(ctx)
		}
	}()
	base.Summary = true
	base.Limit = alarmRecoveryBatchSize
	// Acknowledged alarms are still open: a recovery report must close them
	// the same way as direct and component alarms, or the device stays ALARM.
	for _, status := range []string{"ACTIVE", "ACKED"} {
		filter := base
		filter.Status = status
		if err := e.recoverMatchingAlarms(ctx, filter, match, func(model.Alarm) { recovered = true }); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) recoverRuleAlarm(ctx context.Context, rule model.AlarmRule, msg model.StandardMessage) error {
	return e.recoverOpenAlarms(ctx, ports.AlarmFilter{
		TenantID: msg.TenantID,
		DeviceID: msg.DeviceID,
		RuleID:   rule.ID,
	}, func(listed model.Alarm) bool {
		return listed.RuleID == rule.ID
	})
}

// DeleteRule removes a rule and closes any alarms that can no longer be
// recovered by the deleted rule. Historical alarm rows are retained.
//
// Every step leaves a state that a retried delete completes: the rule is
// switched off first so it raises nothing new, its alarms are recovered while
// the rule still exists, and only then the rule and its duration timers are
// removed together.
func (e *Engine) DeleteRule(ctx context.Context, tenant, ruleID string) error {
	rules, err := e.Repo.ListRules(ctx, tenant)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(rules, func(r model.AlarmRule) bool { return r.ID == ruleID })
	if index < 0 {
		return model.ErrNotFound
	}
	if rule := rules[index]; rule.Enabled {
		rule.Enabled = false
		if err = e.Repo.SaveRule(ctx, rule); err != nil {
			return err
		}
	}
	e.RulesChanged(tenant)
	if err = e.closeRuleAlarms(ctx, tenant, ruleID); err != nil {
		return err
	}
	defer e.RulesChanged(tenant)
	return e.Repo.DeleteRule(ctx, tenant, ruleID)
}

// DisableRule clears duration state and closes active/acknowledged alarms
// before a rule is switched off. Historical alarm rows remain available.
func (e *Engine) DisableRule(ctx context.Context, tenant, ruleID string) error {
	defer e.RulesChanged(tenant)
	if err := e.Repo.DeleteRulePendings(ctx, tenant, ruleID); err != nil {
		return err
	}
	return e.closeRuleAlarms(ctx, tenant, ruleID)
}

func (e *Engine) closeRuleAlarms(ctx context.Context, tenant, ruleID string) error {
	const batchSize = 1000
	affectedDevices := make(map[string]struct{})
	defer func() {
		if len(affectedDevices) > 0 {
			e.flushOutbox(ctx)
		}
	}()
	externalPrefix := ruleID + ":external:"
	for _, status := range []string{"ACTIVE", "ACKED"} {
		filters := []ports.AlarmFilter{
			{TenantID: tenant, Status: status, RuleID: ruleID, Summary: true, Limit: batchSize},
			{TenantID: tenant, Status: status, RuleIDPrefix: externalPrefix, Summary: true, Limit: batchSize},
		}
		for _, filter := range filters {
			err := e.recoverMatchingAlarms(ctx, filter, func(listed model.Alarm) bool {
				return listed.RuleID == ruleID || strings.HasPrefix(listed.RuleID, externalPrefix)
			}, func(alarm model.Alarm) {
				affectedDevices[alarm.DeviceID] = struct{}{}
			})
			if err != nil {
				return err
			}
		}
	}
	for deviceID := range affectedDevices {
		if err := e.syncDeviceBusinessStatus(ctx, tenant, "", deviceID); err != nil {
			return err
		}
	}
	return nil
}
