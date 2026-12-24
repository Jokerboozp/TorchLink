package ports

import (
	"context"
	"time"

	"iot-platform/internal/model"
)

// AuditFilter constrains audit log queries within one tenant.
type AuditFilter struct {
	TenantID   string
	Actor      string
	Action     string
	TargetType string
	TargetID   string
	Start      int64
	End        int64
	Limit      int
	Offset     int
}

// OperationsStore keeps replays, audit logs, execution leases and dashboard
// counts.
type OperationsStore interface {
	DashboardCounts(context.Context, string, int64, int64) ([]model.DashboardCount, error)
	DashboardCountsForDevices(context.Context, string, int64, int64, []string) ([]model.DashboardCount, error)
	AcquireExecutionLease(context.Context, string, string, string, string, time.Duration) (model.ExecutionLease, bool, error)
	GetExecutionLease(context.Context, string, string) (model.ExecutionLease, error)
	ReleaseExecutionLease(context.Context, model.ExecutionLease) error
	SaveReplay(context.Context, model.ReplayRequest) error
	UpdateReplay(context.Context, model.ReplayRequest) error
	ReserveReplay(context.Context, model.ReplayRequest, int, int, int64, int64) error
	UpdateReplayProgress(context.Context, model.ReplayRequest) (bool, error)
	RequestReplayCancel(context.Context, string, string, int64, int64) error
	ExpireStaleReplay(context.Context, string, int64, int64) error
	GetReplay(context.Context, string) (model.ReplayRequest, error)
	ListReplays(context.Context, string, int) ([]model.ReplayRequest, error)
	SaveAudit(context.Context, model.AuditLog) error
	ListAudits(context.Context, AuditFilter) ([]model.AuditLog, int, error)
}
