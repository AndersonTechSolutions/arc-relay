package server

import (
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// employeeIngress is the only listener on a dedicated employee instance.
// Limits are per process, independent of forwarded headers and user identity.
func employeeIngress(next http.Handler, base, registration string) (http.Handler, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || base != "https://"+u.Host || (!employeeRegistration.MatchString(registration) && !sharedEmployeeRegistration(registration)) {
		return nil, fmt.Errorf("invalid employee ingress host or registration")
	}
	path := "/mcp/" + registration
	all := NewRateLimiter(20, 40)
	// Keep interactive sign-in separate from registration and token exchange.
	// One login with consent requires five interactive requests.
	interactiveBudget := NewRateLimiter(2, 6)
	exchangeBudget := NewRateLimiter(2, 4)
	registrationBudget := NewRateLimiter(0.5, 2)
	slots := make(chan struct{}, 12)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Host != u.Host || r.URL.EscapedPath() != r.URL.Path {
			http.NotFound(w, r)
			return
		}
		var allowed, interactive bool
		var budget *RateLimiter
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server", "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource" + path:
			allowed = r.Method == "GET"
		case "/login", "/authorize", "/oauth/authorize":
			allowed = r.Method == "GET" || r.Method == "POST"
			interactive = true
			budget = interactiveBudget
		case "/register":
			allowed = r.Method == "POST"
			budget = registrationBudget
		case "/token":
			allowed = r.Method == "POST"
			budget = exchangeBudget
		case path:
			allowed = r.Method == "POST"
		}
		if !allowed {
			http.NotFound(w, r)
			return
		}
		busy := func() {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too many requests", http.StatusTooManyRequests)
		}
		if !all.allow("pilot") || (budget != nil && !budget.allow("oauth")) {
			busy()
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			busy()
			return
		}
		if !interactive {
			r.Header.Del("Cookie")
		}
		size := int64(64 << 10)
		if r.URL.Path == path {
			size = 12 << 20
		}
		if r.ContentLength > size {
			http.Error(w, "Request too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, size)
		next.ServeHTTP(w, r)
	}), nil
}

func configureEmployeeListener(s *http.Server, base, registration string) error {
	handler, err := employeeIngress(s.Handler, base, registration)
	if err != nil {
		return err
	}
	s.Handler = handler
	s.MaxHeaderBytes = 32 << 10
	s.ReadTimeout = 20 * time.Second
	s.IdleTimeout = 60 * time.Second
	s.WriteTimeout = 2 * time.Minute
	return nil
}

// employeeStartup applies the employee-mode environment to srv. It returns
// an error for any invalid combination, so a half-configured Relay never
// listens. Single-user mode keeps its retirement gate; multi mode (one Relay
// for every employee, Keycloak sign-in) needs a shared registration and has
// no single-user identity to retire.
func (s *Server) employeeStartup(srv *http.Server, mode, auth, registration string, registrationSet bool) error {
	switch mode {
	case "multi":
		if auth != "keycloak" || !sharedEmployeeRegistration(registration) {
			return fmt.Errorf("invalid employee multi-mode configuration")
		}
		return configureEmployeeListener(srv, s.cfg.PublicBaseURL(), registration)
	case "", "single":
		if !registrationSet {
			return nil
		}
		if sharedEmployeeRegistration(registration) {
			return fmt.Errorf("shared employee registration requires multi mode")
		}
		if err := s.configureRetirement(srv, registration); err != nil {
			return err
		}
		return configureEmployeeListener(srv, s.cfg.PublicBaseURL(), registration)
	default:
		return fmt.Errorf("invalid employee mode")
	}
}
