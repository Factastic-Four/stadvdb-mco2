package api

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
)

func needsSecret(path string) bool {
	return strings.HasPrefix(path, "/internal/") || strings.HasPrefix(path, "/admin/")
}

func secretMatches(expected, given string) bool {
	return subtle.ConstantTimeCompare([]byte(expected), []byte(given)) == 1
}

func (s *Server) requireSecret(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.ClusterSecret == "" || !needsSecret(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if secretMatches(s.cfg.ClusterSecret, r.Header.Get(config.ClusterSecretHeader)) {
			next.ServeHTTP(w, r)
			return
		}
		s.events.Addf(eventlog.KindError, "rejected %s %s: missing or wrong cluster secret",
			r.Method, r.URL.Path)
		writeError(w, http.StatusUnauthorized, "missing or wrong cluster secret")
	})
}

func (s *Server) headersJSON() string {
	if s.cfg.ClusterSecret == "" {
		return ""
	}
	encoded, err := json.Marshal(map[string]string{
		config.ClusterSecretHeader: s.cfg.ClusterSecret,
	})
	if err != nil {
		return ""
	}
	return string(encoded)
}
