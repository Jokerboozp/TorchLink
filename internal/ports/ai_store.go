package ports

import (
	"context"

	"iot-platform/internal/model"
)

// AIStore keeps AI analyses, inspection and analysis jobs, and tool call logs.
type AIStore interface {
	SaveAIAnalysis(context.Context, model.AIAnalysis) error
	GetAIAnalysis(ctx context.Context, tenantID, alarmID, knowledgeScope string) (model.AIAnalysis, error)
	// CreateHealthInspectionJob returns false when the tenant already has a
	// running inspection; at most one runs per tenant across all replicas.
	CreateHealthInspectionJob(context.Context, model.HealthInspectionJob) (bool, error)
	// UpdateRunningHealthInspectionJob changes a job only while the stored copy
	// is still running, so a job already marked interrupted is not revived.
	UpdateRunningHealthInspectionJob(context.Context, model.HealthInspectionJob) (bool, error)
	// TransitionHealthInspectionJob claims or interrupts the observed version. A successful claim returns its saved device snapshot.
	TransitionHealthInspectionJob(context.Context, model.HealthInspectionJob, string, int64) (*model.DeviceHealthReport, bool, error)
	SaveInspectionCheckpoint(context.Context, string, string, int, model.DeviceHealthReport) (bool, error)
	// LatestHealthInspectionJob returns the newest job, optionally with status.
	LatestHealthInspectionJob(ctx context.Context, tenantID, status string) (model.HealthInspectionJob, error)
	// Summary never loads device detail rows. Pages address an immutable report ID.
	LatestHealthInspectionSummary(context.Context, string, string) (model.HealthInspectionJob, error)
	InspectionHistory(ctx context.Context, tenant string, limit, offset int) ([]model.DeviceHealthReport, error)
	AppendInspectionAction(ctx context.Context, tenant, jobID string, position int, deviceID string, revision int, action model.InspectionAction) (bool, error)
	HealthInspectionPage(context.Context, string, string, int, int) (model.HealthInspectionJob, error)
	DeleteHealthInspectionReport(ctx context.Context, tenant, jobID string) error
	// CreateAlarmAnalysisJob returns false while a job for the same alarm and
	// knowledge scope is running; finished jobs of that alarm and scope are
	// replaced, so only the newest result is kept.
	CreateAlarmAnalysisJob(context.Context, model.AlarmAnalysisJob) (bool, error)
	// UpdateRunningAlarmAnalysisJob changes a job only while it is still running.
	UpdateRunningAlarmAnalysisJob(context.Context, model.AlarmAnalysisJob) (bool, error)
	LatestAlarmAnalysisJob(ctx context.Context, tenantID, alarmID, knowledgeScope string) (model.AlarmAnalysisJob, error)
	SaveAIToolCall(context.Context, model.AIToolCallLog) error
}
