package web

import (
	"errors"
	"net/http"
	"strings"
)

func (s *Server) handleHosts(w http.ResponseWriter, _ *http.Request) {
	if hr, ok := s.backend.(HostResolver); ok {
		hosts := hr.ListHosts()
		if hosts == nil {
			hosts = []HostSummary{}
		}
		writeJSON(w, http.StatusOK, hosts)
		return
	}

	info := s.backend.DaemonStatus()
	writeJSON(w, http.StatusOK, []HostSummary{{
		Name:         "local",
		Hostname:     info.Hostname,
		Local:        true,
		Connected:    true,
		Version:      info.Version,
		ProcessCount: info.ProcessCount,
	}})
}

// resolveHost picks the Backend and HistoryReader for the request's ?host=
// parameter. Empty or "local" uses the local daemon directly. On error it
// writes the appropriate HTTP status (404 or 503) and returns ok=false.
func (s *Server) resolveHost(w http.ResponseWriter, r *http.Request) (Backend, HistoryReader, bool) {
	host := strings.TrimSpace(r.URL.Query().Get("host"))
	if host == "" || host == "local" {
		return s.backend, s.history, true
	}
	hr, ok := s.backend.(HostResolver)
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown host: "+host)
		return nil, nil, false
	}
	b, h, err := hr.ResolveHost(host)
	if err != nil {
		switch {
		case errors.Is(err, ErrHostNotFound):
			writeErr(w, http.StatusNotFound, err.Error())
		case errors.Is(err, ErrHostOffline):
			writeErr(w, http.StatusServiceUnavailable, err.Error())
		default:
			writeErr(w, http.StatusBadGateway, err.Error())
		}
		return nil, nil, false
	}
	return b, h, true
}
