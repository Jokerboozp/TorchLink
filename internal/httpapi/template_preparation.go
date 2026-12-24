package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"iot-platform/internal/model"
)

func (s *Server) verifyRegisteredDevice(w http.ResponseWriter, r *http.Request) {
	result, err := s.onboarding.VerifyDevice(r.Context(), claims(r).TenantID, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			problem(w, 404, "设备或关联模板不存在")
			return
		}
		s.enrollProblem(w, r, err)
		return
	}
	if r.Method == "POST" {
		rec, e := s.engine.Repo.GetOnboardingRecord(r.Context(), claims(r).TenantID, "verification:"+result.DeviceID)
		if errors.Is(e, model.ErrNotFound) {
			rec = model.OnboardingRecord{TenantID: claims(r).TenantID, ID: "verification:" + result.DeviceID, OwnerID: "device", Kind: "device-verification"}
		} else if e != nil {
			s.enrollProblem(w, r, e)
			return
		}
		rec.Status = result.Status
		rec.Body, _ = json.Marshal(result)
		if _, e = s.engine.Repo.SaveOnboardingRecord(r.Context(), rec, rec.Revision); e != nil {
			s.enrollProblem(w, r, e)
			return
		}
	}
	write(w, 200, result)
}
