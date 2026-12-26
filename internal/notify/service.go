package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iot-platform/internal/logkey"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/model"
)

// quietHoursEnd reports whether now falls within [start, end] ("HH:MM") in
// model.ReportZone (supporting overnight wrap-around ranges), and if so returns
// the first instant after the quiet window ends so non-CRITICAL notifications
// can be deferred rather than dropped.
func quietHoursEnd(now time.Time, start, end string) (time.Time, bool) {
	if strings.TrimSpace(start) == "" || strings.TrimSpace(end) == "" {
		return time.Time{}, false
	}
	s, ok1 := parseHHMM(start)
	e, ok2 := parseHHMM(end)
	if !ok1 || !ok2 {
		return time.Time{}, false
	}
	local := now.In(model.ReportZone)
	cur := local.Hour()*60 + local.Minute()
	var endTime time.Time
	if s <= e {
		if cur < s || cur > e {
			return time.Time{}, false
		}
		endTime = time.Date(local.Year(), local.Month(), local.Day(), e/60, e%60, 0, 0, model.ReportZone).Add(time.Minute)
	} else {
		if cur < s && cur > e {
			return time.Time{}, false
		}
		day := local.Day()
		if cur >= s {
			day++
		}
		endTime = time.Date(local.Year(), local.Month(), day, e/60, e%60, 0, 0, model.ReportZone).Add(time.Minute)
	}
	if !endTime.After(local) {
		endTime = local.Add(time.Minute)
	}
	return endTime, true
}

// Contact is a resolved recipient.
type Contact struct {
	Name  string
	Email string
	Phone string
}

// Directory resolves alarms and people. It is implemented by the HTTP layer,
// which owns users, roles, device scopes and the fire safety roster.
type Directory interface {
	Alarm(ctx context.Context, tenant, id string) (model.Alarm, error)
	// DeviceProduct returns the product (device template) of a device.
	DeviceProduct(ctx context.Context, tenant, deviceID string) (string, error)
	// UserContacts returns the listed users and members of the listed roles
	// that are enabled and may see alarms of the device.
	UserContacts(ctx context.Context, tenant, deviceID string, users, roles []string) ([]Contact, error)
}

// notificationDelayBuckets bound alarm-to-first-notification times, seconds.
var notificationDelayBuckets = []float64{1, 2, 5, 10, 30, 60, 120, 300, 600}

// Metrics receives counters; *metrics.Registry implements it.
type Metrics interface{ Inc(string) }

type Service struct {
	Store     Store
	Directory Directory
	Cipher    *Cipher
	Sender    *Sender
	Metrics   Metrics
	Log       *slog.Logger
	// WebURL is the public console address used for alarm links.
	WebURL string
	Now    func() time.Time
	// MaxAttempts bounds delivery retries of one task.
	MaxAttempts int
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) count(name string) {
	if s.Metrics != nil {
		s.Metrics.Inc(name)
	}
}

func (s *Service) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Matches reports whether the policy covers the alarm.
func (p Policy) Matches(a model.Alarm, productID string) bool {
	if !p.Enabled || len(p.Stages) == 0 {
		return false
	}
	if len(p.Levels) > 0 && !slices.ContainsFunc(p.Levels, func(v string) bool { return strings.EqualFold(v, a.AlarmLevel) }) {
		return false
	}
	if len(p.AlarmTypes) > 0 && !slices.Contains(p.AlarmTypes, a.AlarmType) {
		return false
	}
	return len(p.ProductIDs) == 0 || slices.Contains(p.ProductIDs, productID)
}

// HandleReported queues the stages of every matching policy for the first
// report of an alarm. Repeated reports of the same active alarm do not
// notify again; a redelivered event is deduplicated by the task identity.
func (s *Service) HandleReported(ctx context.Context, payload []byte) error {
	var a model.Alarm
	if err := json.Unmarshal(payload, &a); err != nil {
		return model.Permanent(fmt.Errorf("decode alarm notification: %w", err))
	}
	if a.TriggerCount != 1 || a.Status != "ACTIVE" || a.TenantID == "" {
		return nil
	}
	return s.enqueue(ctx, a, KindTrigger)
}

// HandleRecovered queues recovery notices of policies that ask for them.
func (s *Service) HandleRecovered(ctx context.Context, payload []byte) error {
	var a model.Alarm
	if err := json.Unmarshal(payload, &a); err != nil {
		return model.Permanent(fmt.Errorf("decode alarm recovery: %w", err))
	}
	if a.Status != "RECOVERED" || a.TenantID == "" {
		return nil
	}
	return s.enqueue(ctx, a, KindRecovery)
}

func (s *Service) enqueue(ctx context.Context, a model.Alarm, kind string) error {
	policies, err := s.Store.ListPolicies(ctx, a.TenantID)
	if err != nil {
		return err
	}
	productID := ""
	for _, p := range policies {
		if len(p.ProductIDs) > 0 {
			if productID, err = s.Directory.DeviceProduct(ctx, a.TenantID, a.DeviceID); err != nil && !errors.Is(err, model.ErrNotFound) {
				return err
			}
			break
		}
	}
	nowTime := s.now()
	now := nowTime.UnixMilli()
	tasks := []Task{}
	for _, p := range policies {
		if !p.Matches(a, productID) || kind == KindRecovery && !p.NotifyRecovery {
			continue
		}
		for i, stage := range p.Stages {
			if kind == KindRecovery && i > 0 {
				break // recovery notices go to the first stage's audience only
			}
			next := now
			if kind == KindTrigger {
				next += int64(stage.DelaySeconds) * 1000
			}
			if !strings.EqualFold(a.AlarmLevel, "CRITICAL") {
				if endAt, quiet := quietHoursEnd(time.UnixMilli(next), p.QuietStart, p.QuietEnd); quiet && endAt.UnixMilli() > next {
					next = endAt.UnixMilli()
				}
			}
			for _, channel := range stage.ChannelIDs {
				tasks = append(tasks, Task{TenantID: a.TenantID, AlarmID: a.ID, PolicyID: p.ID, PolicyName: p.Name, Stage: i, Kind: kind, ChannelID: channel, Status: StatusPending, NextAt: next, CreatedAt: now})
			}
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	_, err = s.Store.EnqueueTasks(ctx, tasks)
	return err
}

// Run delivers due tasks until ctx ends. Several jobs processes may run it:
// tasks are leased, so each is sent by one of them.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := s.DeliverDue(ctx); err != nil && ctx.Err() == nil {
			s.logger().Warn("deliver alarm notifications", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

const (
	deliverClaimBatch  = 8
	deliverConcurrency = 4
)

// DeliverDue sends every task that is due now using a bounded worker pool
// that continuously claims due batches without stalling on one slow task or
// aborting remaining tasks on a single delivery error.
func (s *Service) DeliverDue(ctx context.Context) error {
	tasks, err := s.Store.ClaimDueTasks(ctx, s.now().UnixMilli(), 60_000, deliverClaimBatch)
	if err != nil || len(tasks) == 0 {
		return err
	}
	jobs := make(chan Task)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		errs = append(errs, err)
		mu.Unlock()
	}
	for range deliverConcurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range jobs {
				if derr := s.deliver(ctx, task); derr != nil {
					recordErr(derr)
				}
			}
		}()
	}
	for {
		stopped := false
		for _, t := range tasks {
			select {
			case jobs <- t:
			case <-ctx.Done():
				stopped = true
			}
			if stopped {
				break
			}
		}
		if stopped || ctx.Err() != nil {
			break
		}
		tasks, err = s.Store.ClaimDueTasks(ctx, s.now().UnixMilli(), 60_000, deliverClaimBatch)
		if err != nil {
			recordErr(err)
			break
		}
		if len(tasks) == 0 {
			break
		}
	}
	close(jobs)
	wg.Wait()
	return errors.Join(errs...)
}

func (s *Service) maxAttempts() int {
	if s.MaxAttempts > 0 {
		return s.MaxAttempts
	}
	return 8
}

func (s *Service) deliver(ctx context.Context, t Task) error {
	finish := func(status, reason string) error {
		t.Status, t.LastError = status, reason
		if status == StatusSent {
			t.SentAt = s.now().UnixMilli()
		}
		return s.Store.FinishTask(ctx, t)
	}
	alarm, err := s.Directory.Alarm(ctx, t.TenantID, t.AlarmID)
	if errors.Is(err, model.ErrNotFound) {
		return finish(StatusCancelled, "告警已不存在")
	}
	if err != nil {
		return s.retry(ctx, t, err)
	}
	if t.RetryCount > 0 && !t.RetryRelevant(alarm) {
		return finish(StatusCancelled, "告警状态已变化，停止补发")
	}
	// Escalation stops once someone handles the alarm.
	if t.Kind == KindTrigger && t.Stage > 0 && alarm.Status != "ACTIVE" {
		return finish(StatusCancelled, "告警已被处理，停止升级通知")
	}
	policy, err := s.Store.GetPolicy(ctx, t.TenantID, t.PolicyID)
	if errors.Is(err, ErrNotFound) || err == nil && (!policy.Enabled || t.Stage >= len(policy.Stages)) {
		return finish(StatusCancelled, "通知策略已删除或停用")
	}
	if err != nil {
		return s.retry(ctx, t, err)
	}
	if !strings.EqualFold(alarm.AlarmLevel, "CRITICAL") {
		if endAt, quiet := quietHoursEnd(s.now(), policy.QuietStart, policy.QuietEnd); quiet {
			t.Status = StatusPending
			t.NextAt = endAt.UnixMilli()
			t.LastError = "当前处于免打扰时段，已顺延至免打扰结束"
			return s.Store.FinishTask(ctx, t)
		}
	}
	channel, sealed, err := s.Store.GetChannel(ctx, t.TenantID, t.ChannelID)
	if errors.Is(err, ErrNotFound) || err == nil && !channel.Enabled {
		return finish(StatusCancelled, "通知渠道已删除或停用")
	}
	if err != nil {
		return s.retry(ctx, t, err)
	}
	secret, err := s.Cipher.Open(t.TenantID, t.ChannelID, sealed)
	if err != nil {
		return finish(StatusFailed, err.Error())
	}
	stage := policy.Stages[t.Stage]
	if !slices.Contains(stage.ChannelIDs, t.ChannelID) || t.Kind == KindRecovery && !policy.NotifyRecovery {
		return finish(StatusCancelled, "当前策略已取消该通知")
	}
	if t.RetryCount > 0 {
		product := ""
		if len(policy.ProductIDs) > 0 {
			product, err = s.Directory.DeviceProduct(ctx, t.TenantID, alarm.DeviceID)
			if err != nil && !errors.Is(err, model.ErrNotFound) {
				return s.retry(ctx, t, err)
			}
		}
		if !policy.Matches(alarm, product) {
			return finish(StatusCancelled, "告警已不匹配当前策略")
		}
	}
	msg, recipients, err := s.render(ctx, alarm, policy, stage, t)
	if err != nil {
		return s.retry(ctx, t, err)
	}
	t.Recipients = recipients
	if channel.Type == ChannelSMTP && len(msg.Emails) == 0 {
		return finish(StatusFailed, "没有可用的收件邮箱")
	}
	if (channel.Type == ChannelSMS || channel.Type == ChannelVoice) && len(msg.Mobiles) == 0 {
		return finish(StatusFailed, "没有可用的接收手机号")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err = s.Sender.Send(sendCtx, channel, secret, msg)
	cancel()
	if err != nil {
		return s.retry(ctx, t, err)
	}
	s.count("notification_sent_total")
	if t.Stage == 0 && t.CreatedAt > 0 {
		// The first stage is created when the alarm is reported, so this is
		// the time from the alarm to its first notification.
		if h, ok := s.Metrics.(interface {
			ObserveIn(string, []float64, float64)
		}); ok {
			h.ObserveIn("alarm_notification_delay_seconds", notificationDelayBuckets, time.Since(time.UnixMilli(t.CreatedAt)).Seconds())
		}
	}
	return finish(StatusSent, "")
}

func (s *Service) retry(ctx context.Context, t Task, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	t.Attempts++
	t.LastError = model.TruncateRunes(cause.Error(), 500)
	if t.Attempts >= s.maxAttempts() {
		t.Status = StatusFailed
		s.count("notification_failed_total")
		s.logger().Error("alarm notification failed", logkey.Tenant, t.TenantID, "alarmId", t.AlarmID, "channelId", t.ChannelID, "stage", t.Stage, "error", t.LastError)
	} else {
		t.Status = StatusPending
		t.NextAt = s.now().Add(min(time.Duration(1<<t.Attempts)*15*time.Second, 10*time.Minute)).UnixMilli()
		s.count("notification_retry_total")
	}
	return s.Store.FinishTask(ctx, t)
}

func (s *Service) resolveStageContacts(ctx context.Context, tenant, deviceID string, stage Stage) (emails, mobiles, recipients []string, err error) {
	emails, mobiles, recipients = []string{}, []string{}, []string{}
	seen := map[string]bool{}
	add := func(list *[]string, v string) {
		if v = strings.TrimSpace(v); v != "" && !seen[v] {
			seen[v] = true
			*list = append(*list, v)
		}
	}
	if len(stage.Users) > 0 || len(stage.Roles) > 0 {
		users, err := s.Directory.UserContacts(ctx, tenant, deviceID, stage.Users, stage.Roles)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, c := range users {
			add(&emails, c.Email)
			add(&mobiles, c.Phone)
			if c.Name != "" {
				recipients = append(recipients, c.Name)
			}
		}
	}
	for _, v := range stage.Emails {
		add(&emails, v)
	}
	for _, v := range stage.Mobiles {
		add(&mobiles, v)
	}
	return emails, mobiles, recipients, nil
}

// render builds the message and resolves the stage's recipients.
func (s *Service) render(ctx context.Context, a model.Alarm, p Policy, stage Stage, t Task) (Message, []string, error) {
	emails, mobiles, recipients, err := s.resolveStageContacts(ctx, a.TenantID, a.DeviceID, stage)
	if err != nil {
		return Message{}, nil, err
	}
	device := a.DeviceName
	if device == "" {
		device = a.DeviceID
	}
	head := "【" + model.AlarmLevelName(a.AlarmLevel) + "】" + model.AlarmTypeName(a.AlarmType)
	if t.Kind == KindRecovery {
		head = "【已恢复】" + model.AlarmTypeName(a.AlarmType)
	}
	lines := []string{"设备：" + device}
	if a.Content != "" {
		lines = append(lines, "内容："+a.Content)
	}
	locParts := []string{}
	if a.Location != nil {
		for _, part := range []string{a.Location.UnitName, a.Location.BuildingName, a.Location.FloorName, a.Location.PointName} {
			if s := strings.TrimSpace(part); s != "" {
				locParts = append(locParts, s)
			}
		}
	}
	for _, part := range []string{a.ComponentName, a.ComponentLocation} {
		if s := strings.TrimSpace(part); s != "" {
			locParts = append(locParts, s)
		}
	}
	location := strings.Join(locParts, " / ")
	if location != "" {
		lines = append(lines, "位置："+location)
	}
	at := a.FirstTriggeredAt
	if t.Kind == KindRecovery && a.RecoveredAt > 0 {
		at = a.RecoveredAt
	}
	if at > 0 {
		lines = append(lines, "时间："+time.UnixMilli(at).In(model.ReportZone).Format("2006-01-02 15:04:05"))
	}
	if t.Kind == KindTrigger && t.Stage > 0 {
		lines = append(lines, fmt.Sprintf("升级通知（第 %d 级）：告警 %d 分钟内未确认", t.Stage+1, stage.DelaySeconds/60))
	}
	hasSnapshots := false
	for _, att := range a.Attachments {
		if strings.HasPrefix(att.ContentType, "image/") {
			hasSnapshots = true
			break
		}
	}
	link := ""
	if s.WebURL != "" {
		link = strings.TrimRight(s.WebURL, "/") + "/alarms/" + a.ID
		if hasSnapshots {
			lines = append(lines, "现场留证：已自动抓拍现场画面，点击查看告警与实时视频 "+link)
		} else {
			lines = append(lines, "详情："+link)
		}
	}
	alarmPayload := map[string]any{
		"alarmId": a.ID, "deviceId": a.DeviceID, "deviceName": a.DeviceName, "alarmType": a.AlarmType, "alarmLevel": a.AlarmLevel,
		"status": a.Status, "content": a.Content, "firstTriggeredAt": a.FirstTriggeredAt, "componentLocation": a.ComponentLocation,
		"hasSnapshots": hasSnapshots,
	}
	if a.Location != nil {
		alarmPayload["location"] = a.Location
	}
	event := map[string]any{"event": "alarm." + t.Kind, "tenantId": a.TenantID, "policyId": p.ID, "stage": t.Stage, "alarm": alarmPayload}
	if len(recipients) == 0 {
		recipients = append(append(recipients, emails...), mobiles...)
	}
	return Message{
		Title:        head + " " + device,
		Text:         strings.Join(lines, "\n"),
		Link:         link,
		Emails:       emails,
		Mobiles:      mobiles,
		AlarmTitle:   head,
		DeviceName:   device,
		Location:     location,
		Level:        model.AlarmLevelName(a.AlarmLevel),
		Content:      a.Content,
		HasSnapshots: hasSnapshots,
		Event:        event,
	}, recipients, nil
}

// Test sends a sample message through a channel.
func (s *Service) Test(ctx context.Context, tenant, channelID string, emails, mobiles []string) error {
	channel, sealed, err := s.Store.GetChannel(ctx, tenant, channelID)
	if err != nil {
		return err
	}
	secret, err := s.Cipher.Open(tenant, channelID, sealed)
	if err != nil {
		return err
	}
	msg := Message{
		Title:      "【测试】烽哨告警通知",
		Text:       "这是一条测试消息，收到即表示通知渠道配置可用。",
		AlarmTitle: "测试告警",
		DeviceName: "测试消防主机",
		Location:   "消控室",
		Level:      "高",
		Content:    "测试渠道连通性",
		Link:       s.WebURL,
		Emails:     emails,
		Mobiles:    mobiles,
		Event:      map[string]any{"event": "test", "tenantId": tenant},
	}
	sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.Sender.Send(sendCtx, channel, secret, msg)
}

func (s *Service) resolveStageEmails(ctx context.Context, tenant, deviceID string, stage Stage) ([]string, error) {
	emails, _, _, err := s.resolveStageContacts(ctx, tenant, deviceID, stage)
	return emails, err
}

// SendSummary counts only devices covered by the first stage of a matching
// policy. SMTP recipients get separate counts, robots use the channel scope.
func (s *Service) SendSummary(ctx context.Context, tenant string, items []model.DeviceHealthItem) error {
	if s == nil || s.Store == nil || s.Sender == nil || s.Cipher == nil {
		return nil
	}
	policies, err := s.Store.ListPolicies(ctx, tenant)
	if err != nil {
		return err
	}
	channels, err := s.Store.ListChannels(ctx, tenant)
	if err != nil {
		return err
	}
	enabled := map[string]string{}
	for _, c := range channels {
		if c.Enabled {
			enabled[c.ID] = c.Type
		}
	}
	type target struct{ channel, email string }
	totals := map[target]map[string]int{}
	for _, item := range items {
		level := strings.ToUpper(item.Severity)
		if level != "CRITICAL" && level != "HIGH" && level != "MEDIUM" {
			continue
		}
		alarm := model.Alarm{TenantID: tenant, DeviceID: item.DeviceID, AlarmLevel: level, AlarmType: "INSPECTION_SUMMARY"}
		seen := map[target]bool{}
		for _, p := range policies {
			if !p.Matches(alarm, item.ProductID) {
				continue
			}
			stage := p.Stages[0]
			var smtpEmails []string
			smtpResolved := false
			for _, id := range stage.ChannelIDs {
				kind := enabled[id]
				if kind == "" {
					continue
				}
				if kind != ChannelSMTP {
					seen[target{id, ""}] = true
					continue
				}
				if !smtpResolved {
					smtpEmails, err = s.resolveStageEmails(ctx, tenant, item.DeviceID, stage)
					if err != nil {
						return err
					}
					smtpResolved = true
				}
				for _, email := range smtpEmails {
					seen[target{id, email}] = true
				}
			}
		}
		for k := range seen {
			if totals[k] == nil {
				totals[k] = map[string]int{}
			}
			totals[k][level]++
		}
	}
	type loadedChannel struct {
		channel Channel
		secret  ChannelSecret
		usable  bool
		err     error
	}
	channelCache := map[string]loadedChannel{}
	var failures []error
	for k, n := range totals {
		if n["CRITICAL"]+n["HIGH"] == 0 {
			continue
		}
		entry, cached := channelCache[k.channel]
		if !cached {
			c, sealed, loadErr := s.Store.GetChannel(ctx, tenant, k.channel)
			if loadErr != nil {
				entry = loadedChannel{err: loadErr}
			} else if !c.Enabled || c.Type != enabled[k.channel] {
				entry = loadedChannel{usable: false}
			} else if secret, openErr := s.Cipher.Open(tenant, c.ID, sealed); openErr != nil {
				entry = loadedChannel{err: openErr}
			} else {
				entry = loadedChannel{channel: c, secret: secret, usable: true}
			}
			channelCache[k.channel] = entry
		}
		if entry.err != nil {
			failures = append(failures, entry.err)
			continue
		}
		if !entry.usable {
			continue
		}
		msg := Message{Title: "【智能巡检预警】", Text: fmt.Sprintf("严重 %d 项，高危 %d 项，中危 %d 项。请登录平台查看智能巡检报告。", n["CRITICAL"], n["HIGH"], n["MEDIUM"]), Event: map[string]any{"event": "inspection_summary", "tenantId": tenant}}
		msg.Event["counts"] = n
		if k.email != "" {
			msg.Emails = []string{k.email}
		}
		sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = s.Sender.Send(sendCtx, entry.channel, entry.secret, msg)
		cancel()
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// RetryRelevant checks an operator retry against the current alarm lifecycle.
func (t Task) RetryRelevant(a model.Alarm) bool {
	return t.Kind == KindTrigger && a.Status == "ACTIVE" || t.Kind == KindRecovery && a.Status == "RECOVERED"
}
