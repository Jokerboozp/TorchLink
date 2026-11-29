package httpapi

import (
	"net/http"
	"strings"
)

func (s *Server) roleHandler() http.Handler {
	if s.cfg.IsWorkerRole() {
		// Worker processes serve no business routes, only their own health
		// and metrics for per-instance observation.
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/health/") && r.URL.Path != "/metrics" {
				problem(w, 404, "route is not served by "+s.cfg.ProcessRole+" worker")
				return
			}
			s.router.ServeHTTP(w, r)
		})
	}
	if s.cfg.ProcessRole != "api" && s.cfg.ProcessRole != "gateway" && !s.cfg.AccessCoordination {
		return s.router
	}
	local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if target := s.executionTarget(r); target != "" {
			executionProxy(w, r, target)
			return
		}
		s.router.ServeHTTP(w, r)
	})
	if s.cfg.ProcessRole == "gateway" {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Health and metrics stay reachable so each gateway instance can be
			// observed directly instead of through a load-balanced API.
			if !accessRoute(r.URL.Path) && !strings.HasPrefix(r.URL.Path, "/health/") && r.URL.Path != "/metrics" {
				problem(w, 404, "route is not served by access gateway")
				return
			}
			local.ServeHTTP(w, r)
		})
	}
	if s.cfg.ProcessRole != "api" {
		return local
	}
	proxy, err := executionProxies.get(s.cfg.AccessGatewayURL, "access gateway is unavailable; operation was not confirmed")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { problem(w, 503, "access gateway is not configured") })
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if accessRoute(r.URL.Path) {
			proxy.ServeHTTP(w, r)
			return
		}
		local.ServeHTTP(w, r)
	})
}
