package httpapi

import (
	"context"
	"net/http"

	"iot-platform/internal/model"
	"iot-platform/internal/opscenter"
)

func (s *Server) opsMetricCatalog(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	catalog, err := ops.MetricCatalog(r.Context(), r.URL.Query().Get("search"), int(queryInt64(r, "limit")))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, catalog)
}

func (s *Server) opsMetricLabels(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	labels, err := ops.MetricLabels(r.Context(), r.URL.Query().Get("metric"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": labels})
}

func (s *Server) opsMetricLabelValues(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	values, err := ops.MetricLabelValues(r.Context(), r.URL.Query().Get("label"), r.URL.Query().Get("metric"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": values})
}

func (s *Server) opsMetricExplore(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	q := r.URL.Query()
	in := opscenter.ExploreInput{Metric: q.Get("metric"), Fn: q.Get("fn"), Window: q.Get("window"), By: q.Get("by"), Start: queryInt64(r, "start"), End: queryInt64(r, "end"), StepMs: queryInt64(r, "stepMs"), MaxPoints: int(queryInt64(r, "maxPoints"))}
	if err := queryJSON(r, "matchers", &in.Matchers); err != nil {
		s.opsError(w, r, err)
		return
	}
	result, err := ops.ExploreMetric(r.Context(), in)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, result)
}

func (s *Server) opsMetricValidate(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	formatted, err := ops.ValidatePromQL(r.Context(), r.URL.Query().Get("query"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"valid": true, "formatted": formatted})
}

func (s *Server) opsMetricQuery(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.MetricQueryInput
	if decode(w, r, &in) != nil {
		return
	}
	result, err := ops.QueryMetrics(r.Context(), in)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	ops.RecordHistory(context.WithoutCancel(r.Context()), claims(r).TenantID, claims(r).Username, "promql", in.Query, nil)
	write(w, 200, result)
}

func (s *Server) opsTargets(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	targets, err := ops.Targets(r.Context())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": targets})
}

func (s *Server) opsRuleGroups(source string) endpointHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		ops := s.opsService(w)
		if ops == nil {
			return
		}
		groups, err := ops.RuleGroups(r.Context(), source)
		if err != nil {
			s.opsError(w, r, err)
			return
		}
		caps := ops.Capabilities()
		writable := caps.MetricRulesWritable
		if source == opscenter.SourceLoki {
			writable = caps.LogRulesWritable
		}
		write(w, 200, map[string]any{"items": groups, "writable": writable})
	}
}

func (s *Server) opsSaveRuleGroup(source string) endpointHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		ops := s.opsService(w)
		if ops == nil {
			return
		}
		var in struct {
			opscenter.RuleGroupInput
			Toggle *bool `json:"toggle"`
		}
		if decode(w, r, &in) != nil {
			return
		}
		name := r.PathValue("name")
		action := source + ".rule_group.create"
		var err error
		var group model.OpsRuleGroup
		switch {
		case name != "" && in.Toggle != nil:
			action = source + ".rule_group.toggle"
			err = ops.SetRuleGroupEnabled(r.Context(), source, name, *in.Toggle, in.Revision, opsActor(r))
		default:
			if name != "" {
				action = source + ".rule_group.update"
			}
			group, err = ops.SaveRuleGroup(r.Context(), source, name, in.RuleGroupInput, opsActor(r))
		}
		details := map[string]any{"name": firstNonEmptyString(in.Name, name), "enabled": in.Enabled}
		if in.Toggle != nil {
			details["enabled"] = *in.Toggle
		}
		if err != nil {
			details["error"] = err.Error()
			s.audit(r, "ops."+action+".failed", "ops_rule_group", firstNonEmptyString(name, in.Name), details)
			s.opsError(w, r, err)
			return
		}
		s.audit(r, "ops."+action, "ops_rule_group", firstNonEmptyString(name, in.Name), details)
		if in.Toggle != nil {
			write(w, 200, map[string]any{"success": true})
			return
		}
		write(w, 200, map[string]any{"success": true, "group": group})
	}
}

func (s *Server) opsDeleteRuleGroup(source string) endpointHandler {
	return func(w http.ResponseWriter, r *http.Request) {
		ops := s.opsService(w)
		if ops == nil {
			return
		}
		name := r.PathValue("name")
		err := ops.DeleteRuleGroup(r.Context(), source, name, r.URL.Query().Get("revision"), opsActor(r))
		if err != nil {
			s.audit(r, "ops."+source+".rule_group.delete.failed", "ops_rule_group", name, map[string]any{"error": err.Error()})
			s.opsError(w, r, err)
			return
		}
		s.audit(r, "ops."+source+".rule_group.delete", "ops_rule_group", name, nil)
		write(w, 200, map[string]any{"success": true})
	}
}
