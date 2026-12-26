package core

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/ports"
	"iot-platform/internal/sites"
)

// FireComplianceReport computes deterministic monthly SLA and fire safety
// compliance indicators within the caller's tenant and device scope.
func (e *Engine) FireComplianceReport(ctx context.Context, tenant string, month time.Time) (model.FireComplianceReport, error) {
	start := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, model.ReportZone)
	end := start.AddDate(0, 1, 0)
	report := model.FireComplianceReport{
		TenantID:             tenant,
		Month:                start.Format("2006-01"),
		Start:                start.UnixMilli(),
		End:                  end.UnixMilli(),
		GeneratedAt:          e.Clock.Now().UnixMilli(),
		RootCauseCounts:      map[string]int64{},
		TopFalseAlarmDevices: []model.AlarmDeviceCount{},
		UnitOnlineRanks:      []model.UnitOnlineRank{},
	}

	filter := ports.AlarmFilter{TenantID: tenant, Start: report.Start, End: report.End - 1, Summary: true}
	const (
		threeMinMs = 3 * 60 * 1000
		fiveMinMs  = 5 * 60 * 1000
	)
	siteSvc, ok := e.Locator.(*sites.Service)
	if !ok || siteSvc == nil {
		siteSvc = sites.New(e.Repo)
	}
	var (
		dispErr, alarmErr, devErr, stateErr error
		alarmsByDevice                      = map[string]int64{}
		devices                             []model.ManagedDevice
		states                              []model.DeviceState
		siteState                           model.SiteState
		latestJob                           model.HealthInspectionJob
		latestJobErr                        error
		wg                                  sync.WaitGroup
	)
	wg.Add(6)
	go func() {
		defer wg.Done()
		report.Disposition, dispErr = e.Repo.AlarmDispositionStats(ctx, filter)
	}()
	go func() {
		defer wg.Done()
		alarmErr = e.Repo.EachAlarm(ctx, filter, func(a model.Alarm) error {
			alarmsByDevice[a.DeviceID]++
			if a.Status == "ACTIVE" || a.Status == "ACKED" {
				report.ActiveAlarms++
			}
			if a.AckedAt > 0 && a.AckedAt >= a.FirstTriggeredAt {
				dur := a.AckedAt - a.FirstTriggeredAt
				report.SLA.AckedCount++
				if dur <= threeMinMs {
					report.SLA.Within3MinCount++
				}
				if dur <= fiveMinMs {
					report.SLA.Within5MinCount++
				}
			} else {
				report.SLA.UnackedCount++
			}
			if a.Disposition != nil {
				if cat := strings.TrimSpace(a.Disposition.RootCauseCategory); cat != "" {
					report.RootCauseCounts[cat]++
				}
			}
			return nil
		})
	}()
	go func() {
		defer wg.Done()
		devices, devErr = e.Repo.ListManagedDevices(ctx, tenant)
	}()
	go func() {
		defer wg.Done()
		states, stateErr = e.Repo.ListDeviceStates(ctx, tenant)
	}()
	go func() {
		defer wg.Done()
		siteState, _ = siteSvc.Snapshot(ctx, tenant)
	}()
	go func() {
		defer wg.Done()
		latestJob, latestJobErr = e.Repo.LatestHealthInspectionJob(ctx, tenant, "succeeded")
	}()
	wg.Wait()
	for _, err := range []error{dispErr, alarmErr, devErr, stateErr} {
		if err != nil {
			return report, err
		}
	}
	report.TotalAlarms = report.Disposition.Total
	report.TopFalseAlarmDevices = report.Disposition.TopFalseAlarmDevices
	report.SLA.AvgAckMs = report.Disposition.Acknowledge.AvgMs
	report.SLA.P90AckMs = report.Disposition.Acknowledge.P90Ms
	if report.TotalAlarms > 0 {
		report.SLA.Within3MinRate = float64(report.SLA.Within3MinCount) / float64(report.TotalAlarms)
		report.SLA.Within5MinRate = float64(report.SLA.Within5MinCount) / float64(report.TotalAlarms)
	}

	// Compute unit online rate rankings strictly over devices visible in scope.
	stateByDev := make(map[string]model.DeviceState, len(states))
	for _, st := range states {
		stateByDev[st.DeviceID] = st
	}
	visibleDevices := make(map[string]bool, len(devices))
	for _, d := range devices {
		visibleDevices[d.ID] = true
	}

	unitNameByID := make(map[string]string, len(siteState.Units))
	for _, u := range siteState.Units {
		unitNameByID[u.ID] = u.Name
	}
	devUnits := sites.DeviceUnits(siteState)

	unitStats := map[string]*model.UnitOnlineRank{}
	for _, d := range devices {
		uid := devUnits[d.ID]
		uname := unitNameByID[uid]
		if uid == "" {
			uid = "__unassigned__"
			uname = "未分组单位"
		}
		rank := unitStats[uid]
		if rank == nil {
			rank = &model.UnitOnlineRank{UnitID: uid, UnitName: uname}
			unitStats[uid] = rank
		}
		rank.TotalDevices++
		st := stateByDev[d.ID]
		if st.BusinessStatus == "ONLINE" || st.BusinessStatus == "ALARM" {
			rank.OnlineCount++
		}
		rank.AlarmCount += alarmsByDevice[d.ID]
	}
	for _, rank := range unitStats {
		if rank.TotalDevices > 0 {
			rank.OnlineRate = float64(rank.OnlineCount) / float64(rank.TotalDevices)
		}
		report.UnitOnlineRanks = append(report.UnitOnlineRanks, *rank)
	}
	sort.Slice(report.UnitOnlineRanks, func(i, j int) bool {
		a, b := report.UnitOnlineRanks[i], report.UnitOnlineRanks[j]
		if a.OnlineRate != b.OnlineRate {
			return a.OnlineRate < b.OnlineRate
		}
		if a.TotalDevices != b.TotalDevices {
			return a.TotalDevices > b.TotalDevices
		}
		return a.UnitName < b.UnitName
	})

	// Hazard closure statistics from latest succeeded inspection filtered by visibleDevices.
	if latestJobErr == nil && len(latestJob.Report.Items) > 0 {
		report.Hazards.ReportID = latestJob.ID
		report.Hazards.GeneratedAt = latestJob.Report.GeneratedAt
		for _, item := range latestJob.Report.Items {
			if !visibleDevices[item.DeviceID] || strings.EqualFold(item.Severity, "INFO") {
				continue
			}
			report.Hazards.Total++
			status := "pending"
			if len(item.Actions) > 0 {
				status = strings.ToLower(strings.TrimSpace(item.Actions[len(item.Actions)-1].Status))
			}
			switch status {
			case "processing":
				report.Hazards.Processing++
			case "rechecked":
				report.Hazards.Rechecked++
			case "resolved":
				report.Hazards.Resolved++
			default:
				report.Hazards.Pending++
			}
		}
		if report.Hazards.Total > 0 {
			report.Hazards.ClosureRate = float64(report.Hazards.Resolved) / float64(report.Hazards.Total)
		}
	}

	return report, nil
}

// RenderFireCompliancePDF renders the monthly SLA & fire compliance report as A4 PDF.
func RenderFireCompliancePDF(r model.FireComplianceReport) ([]byte, error) {
	c := &inspectionPDFCanvas{}
	pages := []*inspectionPDFCanvas{c}
	c.fillRect(0, 760, inspectionPDFPageWidth, 82, inspectionPDFNavy)
	c.fillRect(0, 760, 7, 82, inspectionPDFRed)
	c.mixedText(inspectionPDFLeft, 807, "消防合规与接警 SLA 运营报告", 20, inspectionPDFWhite, "F3")
	c.mixedText(inspectionPDFLeft, 780, fmt.Sprintf("统计月份：%s    生成时间：%s", r.Month, inspectionTime(r.GeneratedAt)), 9.5, inspectionPDFWhite, "F2")

	y := 734.0
	newPage := func() {
		c = &inspectionPDFCanvas{}
		pages = append(pages, c)
		c.fillRect(0, 792, inspectionPDFPageWidth, 50, inspectionPDFNavy)
		c.fillRect(0, 792, 6, 50, inspectionPDFRed)
		c.mixedText(inspectionPDFLeft, 812, "消防合规与接警 SLA 运营报告 "+r.Month, 13, inspectionPDFWhite, "F3")
		y = 768
	}
	need := func(h float64) {
		if y-h < 56 {
			newPage()
		}
	}

	y = drawInspectionSectionTitle(c, "一、接警确认 SLA 与核实概览", y) - 8
	metrics := [][2]string{
		{"当月告警总数", fmt.Sprintf("%d 条（活动 %d）", r.TotalAlarms, r.ActiveAlarms)},
		{"3 分钟接警达标率", fmt.Sprintf("%.1f%%（%d / %d）", r.SLA.Within3MinRate*100, r.SLA.Within3MinCount, r.TotalAlarms)},
		{"5 分钟接警达标率", fmt.Sprintf("%.1f%%（%d / %d）", r.SLA.Within5MinRate*100, r.SLA.Within5MinCount, r.TotalAlarms)},
		{"平均 / P90 确认耗时", fmt.Sprintf("%s / %s", formatReportDuration(r.SLA.AvgAckMs), formatReportDuration(r.SLA.P90AckMs))},
		{"真实火警 / 误报 / 测试", fmt.Sprintf("%d / %d / %d（误报率 %.1f%%）", r.Disposition.ByResult[model.DispositionRealFire], r.Disposition.ByResult[model.DispositionFalseAlarm], r.Disposition.ByResult[model.DispositionTest], r.Disposition.FalseAlarmRate*100)},
		{"隐患整改闭环率", fmt.Sprintf("%.1f%%（已消除 %d / 共 %d 项）", r.Hazards.ClosureRate*100, r.Hazards.Resolved, r.Hazards.Total)},
	}
	for _, row := range metrics {
		need(22)
		c.mixedText(inspectionPDFLeft, y, row[0], 9.5, inspectionPDFMuted, "F2")
		c.mixedText(inspectionPDFLeft+150, y, row[1], 10, inspectionPDFText, "F3")
		c.line(inspectionPDFLeft, y-6, inspectionPDFRight, y-6, inspectionPDFLine, 0.4)
		y -= 20
	}

	need(60)
	y -= 8
	y = drawInspectionSectionTitle(c, "二、各单位设备在线率排行", y) - 8
	if len(r.UnitOnlineRanks) == 0 {
		c.mixedText(inspectionPDFLeft, y, "暂无设备在线统计数据。", 9.5, inspectionPDFMuted, "F2")
		y -= 20
	} else {
		for i, u := range r.UnitOnlineRanks {
			if i >= 20 {
				break
			}
			need(20)
			c.mixedText(inspectionPDFLeft, y, fmt.Sprintf("%d. %s", i+1, u.UnitName), 9.5, inspectionPDFText, "F2")
			c.rightText(inspectionPDFRight, y, fmt.Sprintf("在线 %d/%d（%.1f%%） · 告警 %d 条", u.OnlineCount, u.TotalDevices, u.OnlineRate*100, u.AlarmCount), 9, inspectionPDFMuted, "F2")
			c.line(inspectionPDFLeft, y-5, inspectionPDFRight, y-5, inspectionPDFLine, 0.35)
			y -= 18
		}
	}

	need(60)
	y -= 8
	y = drawInspectionSectionTitle(c, "三、高频误报点位（Top 10）", y) - 8
	if len(r.TopFalseAlarmDevices) == 0 {
		c.mixedText(inspectionPDFLeft, y, "当月无已核实误报点位。", 9.5, inspectionPDFMuted, "F2")
		y -= 20
	} else {
		for i, d := range r.TopFalseAlarmDevices {
			need(20)
			name := d.DeviceName
			if name == "" {
				name = d.DeviceID
			}
			c.mixedText(inspectionPDFLeft, y, fmt.Sprintf("%d. %s（%s）", i+1, name, d.DeviceID), 9.5, inspectionPDFText, "F2")
			c.rightText(inspectionPDFRight, y, fmt.Sprintf("误报 %d 次 / 总告警 %d 次", d.FalseAlarms, d.Alarms), 9, inspectionPDFMuted, "F2")
			c.line(inspectionPDFLeft, y-5, inspectionPDFRight, y-5, inspectionPDFLine, 0.35)
			y -= 18
		}
	}

	for idx, page := range pages {
		page.line(inspectionPDFLeft, 37, inspectionPDFRight, 37, inspectionPDFLine, 0.7)
		page.mixedText(inspectionPDFLeft, inspectionPDFFooterY, "FirePulse | 消防合规与接警 SLA 报告", 7.6, inspectionPDFMuted, "F2")
		page.rightText(inspectionPDFRight, inspectionPDFFooterY, fmt.Sprintf("第 %d / %d 页", idx+1, len(pages)), 7.6, inspectionPDFMuted, "F2")
	}
	return renderCanvasPDF(pages, "Fire Compliance SLA Report")
}

func formatReportDuration(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	return formatDurationZh(ms)
}

func formatDurationZh(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%.1f 分钟", d.Minutes())
	default:
		return fmt.Sprintf("%.1f 小时", d.Hours())
	}
}
