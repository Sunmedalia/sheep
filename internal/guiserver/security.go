package guiserver

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func generateAuthToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (s *Server) setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func (s *Server) isAllowedHost(hostHeader string) bool {
	if hostHeader == "" {
		return false
	}
	if s.allowAnyHost {
		return true
	}
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	switch host {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	if s.allowedHost != "" && strings.EqualFold(host, s.allowedHost) {
		return true
	}
	return false
}

func normalizeAllowedOrigins(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, o := range raw {
		o = strings.TrimRight(strings.ToLower(strings.TrimSpace(o)), "/")
		if o != "" {
			out = append(out, o)
		}
	}
	return out
}

func (s *Server) isExtraAllowedOrigin(origin string) bool {
	if len(s.extraAllowedOrigins) == 0 || origin == "" {
		return false
	}
	norm := strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
	for _, allowed := range s.extraAllowedOrigins {
		if norm == allowed {
			return true
		}
	}
	return false
}

func (s *Server) isAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		// Non-browser clients (e.g. curl/tests) or same-origin navigations may omit Origin.
		return true
	}
	if s.isExtraAllowedOrigin(origin) {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *Server) isAuthenticated(r *http.Request) bool {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		tok := strings.TrimSpace(authz[7:])
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.authToken)) == 1 {
			return true
		}
	}
	if s.allowQueryTokenWS && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		tok := strings.TrimSpace(r.URL.Query().Get("token"))
		if tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.authToken)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) secureMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.setSecurityHeaders(w)
		if !s.isAllowedHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		extraOK := s.isExtraAllowedOrigin(origin)
		if extraOK {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Add("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			if extraOK {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete || r.Method == http.MethodPatch {
			if !s.isAllowedOrigin(r) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthenticated(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":    false,
				"code":  "unauthorized",
				"error": "authentication required",
			})
			return
		}
		next(w, r)
	}
}
