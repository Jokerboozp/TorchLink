package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"iot-platform/internal/opscenter"
	"iot-platform/internal/ports"
)

func (s *Server) opsDashboards(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	q := r.URL.Query()
	items, err := ops.ListDashboards(r.Context(), opscenter.DashboardListInput{Query: q.Get("query"), FolderUID: q.Get("folderUid"), Tag: q.Get("tag"), Favorites: q.Get("favorites") == "true"}, claims(r).TenantID, claims(r).Username)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) opsDashboardTemplates(w http.ResponseWriter, r *http.Request) {
	write(w, 200, map[string]any{"items": opscenter.DashboardTemplates()})
}

func (s *Server) opsDashboard(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	view, err := ops.GetDashboard(r.Context(), r.PathValue("uid"), claims(r).TenantID, claims(r).Username)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, view)
}

func (s *Server) opsExportDashboard(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	dash, err := ops.ExportDashboard(r.Context(), r.PathValue("uid"), r.URL.Query().Get("external") == "true")
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, dash)
}

func (s *Server) opsPanelData(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	panelID, err := strconv.Atoi(r.PathValue("panelId"))
	if err != nil {
		opsProblem(w, http.StatusNotFound, "OPS_NOT_FOUND", "面板不存在", nil)
		return
	}
	in := opscenter.PanelDataInput{From: queryInt64(r, "from"), To: queryInt64(r, "to"), MaxDataPoints: int(queryInt64(r, "maxDataPoints"))}
	if err := queryJSON(r, "vars", &in.Vars); err != nil {
		s.opsError(w, r, err)
		return
	}
	data, err := ops.PanelData(r.Context(), r.PathValue("uid"), panelID, in)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, data)
}

func (s *Server) opsVariableOptions(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	in := opscenter.VariableOptionsInput{From: queryInt64(r, "from"), To: queryInt64(r, "to")}
	if err := queryJSON(r, "vars", &in.Vars); err != nil {
		s.opsError(w, r, err)
		return
	}
	options, err := ops.VariableOptions(r.Context(), r.PathValue("uid"), r.PathValue("name"), in)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": options})
}

func (s *Server) opsSaveDashboard(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.DashboardSaveInput
	if decode(w, r, &in) != nil {
		return
	}
	uid := r.PathValue("uid")
	result, err := ops.SaveDashboard(r.Context(), uid, in)
	action := "ops.dashboard.create"
	if uid != "" {
		action = "ops.dashboard.update"
	}
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, action, "ops_dashboard", result.UID, map[string]any{"title": in.Dashboard["title"], "version": result.Version, "folderUid": in.FolderUID})
	write(w, 200, result)
}

func (s *Server) opsCopyDashboard(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in struct {
		Title     string `json:"title"`
		FolderUID string `json:"folderUid"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	result, err := ops.CopyDashboard(r.Context(), r.PathValue("uid"), in.Title, in.FolderUID)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.dashboard.copy", "ops_dashboard", result.UID, map[string]any{"source": r.PathValue("uid"), "title": in.Title})
	write(w, 200, result)
}

func (s *Server) opsDeleteDashboard(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	uid := r.PathValue("uid")
	if err := ops.DeleteDashboard(r.Context(), uid); err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.dashboard.delete", "ops_dashboard", uid, nil)
	write(w, 200, map[string]any{"success": true})
}

func (s *Server) opsImportDashboard(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.ImportInput
	if decode(w, r, &in) != nil {
		return
	}
	result, err := ops.ImportDashboard(r.Context(), in)
	if err != nil {
		if errors.Is(err, ports.ErrOpsConflict) {
			opsProblem(w, http.StatusConflict, "OPS_CONFLICT", trimSentinel(err, ports.ErrOpsConflict, "仪表盘已存在"), map[string]any{"analysis": result})
			return
		}
		s.opsError(w, r, err)
		return
	}
	if !in.DryRun && result.Saved != nil {
		s.audit(r, "ops.dashboard.import", "ops_dashboard", result.Saved.UID, map[string]any{"title": result.Title, "template": in.Template, "overwrite": in.Overwrite, "support": result.Support.Level})
	}
	write(w, 200, result)
}

func (s *Server) opsPreview(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in struct {
		opscenter.PanelDataInput
		Variable string `json:"variable"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	if in.Variable != "" {
		options, err := ops.VariableOptions(r.Context(), "", in.Variable, opscenter.VariableOptionsInput{From: in.From, To: in.To, Vars: in.Vars, Dashboard: in.Dashboard})
		if err != nil {
			s.opsError(w, r, err)
			return
		}
		write(w, 200, map[string]any{"items": options})
		return
	}
	data, err := ops.PreviewPanel(r.Context(), in.PanelDataInput)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, data)
}

func (s *Server) opsFolders(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	items, err := ops.Folders(r.Context())
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) opsSaveFolder(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in struct {
		Title string `json:"title"`
	}
	if decode(w, r, &in) != nil {
		return
	}
	folder, err := ops.SaveFolder(r.Context(), r.PathValue("uid"), in.Title)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.folder.save", "ops_folder", folder.UID, map[string]any{"title": folder.Title})
	write(w, 200, folder)
}

func (s *Server) opsDeleteFolder(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	uid := r.PathValue("uid")
	if err := ops.DeleteFolder(r.Context(), uid); err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.folder.delete", "ops_folder", uid, nil)
	write(w, 200, map[string]any{"success": true})
}

func (s *Server) opsDataSources(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	items, err := ops.DataSources(r.Context(), requestAllows(r, http.MethodGet, "/api/v1/ops/datasources/:uid"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, map[string]any{"items": items})
}

func (s *Server) opsDataSource(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	ds, err := ops.DataSource(r.Context(), r.PathValue("uid"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, ds)
}

func (s *Server) opsSaveDataSource(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	var in opscenter.DataSourceInput
	if decode(w, r, &in) != nil {
		return
	}
	uid := r.PathValue("uid")
	ds, err := ops.SaveDataSource(r.Context(), uid, in)
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.datasource.save", "ops_datasource", ds.UID, map[string]any{"name": ds.Name, "type": ds.Type, "created": uid == "", "passwordChanged": in.BasicAuthPassword.Mode == "replace" || in.BasicAuthPassword.Mode == "clear"})
	write(w, 200, ds)
}

func (s *Server) opsDeleteDataSource(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	uid := r.PathValue("uid")
	if err := ops.DeleteDataSource(r.Context(), uid); err != nil {
		s.opsError(w, r, err)
		return
	}
	s.audit(r, "ops.datasource.delete", "ops_datasource", uid, nil)
	write(w, 200, map[string]any{"success": true})
}

func (s *Server) opsTestDataSource(w http.ResponseWriter, r *http.Request) {
	ops := s.opsService(w)
	if ops == nil {
		return
	}
	result, err := ops.TestDataSource(r.Context(), r.PathValue("uid"))
	if err != nil {
		s.opsError(w, r, err)
		return
	}
	write(w, 200, result)
}
