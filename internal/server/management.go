package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/comma-compliance/arc-relay/internal/store"
)

// The management listener is a second, private listener on a multi-mode
// employee Relay. It serves only the people API below, authenticated by one
// service token. It serves no OAuth, MCP or HTML UI, and is meant to be
// reachable only from the internal network (never published or tunnelled).
//
//	GET    /manage/v1/people                       list people
//	GET    /manage/v1/profiles                     list profiles {id,name}
//	POST   /manage/v1/people/<id>/retire           disable access
//	POST   /manage/v1/people/<id>/unretire         re-enable access
//	POST   /manage/v1/people/<id>/identities       link   {"subject","email"}
//	DELETE /manage/v1/people/<id>/identities       unlink {"subject"}
//	PUT    /manage/v1/people/<id>/profile          {"profile_id": "<id>"|null}
const managementPrefix = "/manage/v1/"

const minManagementTokenLen = 32

// managementAddrsOverlap reports whether two host:port addresses could bind
// the same socket. Same port with equal hosts or any wildcard host overlaps.
// Unparseable addresses are treated as overlapping.
func managementAddrsOverlap(a, b string) bool {
	ha, pa, err := net.SplitHostPort(a)
	if err != nil {
		return true
	}
	hb, pb, err := net.SplitHostPort(b)
	if err != nil {
		return true
	}
	if pa != pb {
		return false
	}
	wild := func(h string) bool {
		if h == "" {
			return true
		}
		ip := net.ParseIP(h)
		return ip != nil && ip.IsUnspecified()
	}
	return wild(ha) || wild(hb) || strings.EqualFold(ha, hb)
}

// managementTokenPath is the only token file the Relay reads: the compose
// mount (same approach as the retirement token). Tests override it.
var managementTokenPath = "/run/secrets/management.token"

func readManagementToken() (string, error) {
	f, err := os.Open(managementTokenPath)
	if err != nil {
		return "", fmt.Errorf("management token file: %w", err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("management token file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return "", errors.New("management token file is not a regular file")
	}
	if fi.Mode().Perm()&0o007 != 0 {
		return "", errors.New("management token file is world-readable")
	}
	b := make([]byte, 4096)
	n, _ := f.Read(b)
	token := strings.TrimSpace(string(b[:n]))
	if len(token) < minManagementTokenLen {
		return "", fmt.Errorf("management token must be at least %d characters", minManagementTokenLen)
	}
	return token, nil
}

// managementStartup validates the management configuration and, when it is
// set, starts the private listener. It returns nil, nil when management is
// not configured. Any invalid combination returns an error so a
// half-configured Relay never starts.
func (s *Server) managementStartup(public *http.Server, mode, publicAddr, addr, tokenFile string) (*http.Server, error) {
	if addr == "" && tokenFile == "" {
		return nil, nil
	}
	if mode != "multi" {
		return nil, errors.New("management listener requires multi mode")
	}
	if addr == "" || tokenFile == "" {
		return nil, errors.New("management listener needs both an address and a token file")
	}
	if managementAddrsOverlap(addr, publicAddr) {
		return nil, errors.New("management address must differ from the public listener address")
	}
	if tokenFile != managementTokenPath {
		return nil, fmt.Errorf("management token file must be %s", managementTokenPath)
	}
	token, err := readManagementToken()
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("management listener: %w", err)
	}
	srv := &http.Server{
		Handler:           s.managementHandler(token),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	slog.Info("management listener", "addr", l.Addr().String())
	go func() {
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("management listener stopped", "err", err)
			_ = public.Close()
		}
	}()
	return srv, nil
}

// managementHandler serves only the people API. Everything else is 404.
func (s *Server) managementHandler(token string) http.Handler {
	want := []byte("Bearer " + token)
	mux := http.NewServeMux()
	mux.HandleFunc(managementPrefix+"people", s.handlePeopleList)
	mux.HandleFunc(managementPrefix+"profiles", s.handleProfilesList)
	mux.HandleFunc(managementPrefix+"people/", s.handlePersonAction)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !strings.HasPrefix(r.URL.Path, managementPrefix) {
			http.NotFound(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			jsonError(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		mux.ServeHTTP(sw, r)
		if r.Method != http.MethodGet {
			slog.Info("management change", "method", r.Method, "path", r.URL.Path, "status", sw.status, "remote", r.RemoteAddr)
		}
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handlePeopleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	people, err := s.users.ListPeople()
	if err != nil {
		slog.Error("management: list people", "err", err)
		jsonError(w, `{"error":"failed to list people"}`, http.StatusInternalServerError)
		return
	}
	if people == nil {
		people = []*store.Person{}
	}
	writeJSON(w, map[string]any{"people": people})
}

func (s *Server) handleProfilesList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		jsonError(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	type item struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	out := []item{}
	if s.profileStore != nil {
		list, err := s.profileStore.List()
		if err != nil {
			jsonError(w, `{"error":"failed to list profiles"}`, http.StatusInternalServerError)
			return
		}
		for _, p := range list {
			out = append(out, item{p.ID, p.Name})
		}
	}
	writeJSON(w, map[string]any{"profiles": out})
}

func (s *Server) handlePersonAction(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, managementPrefix+"people/"), "/")
	if len(parts) != 2 || parts[0] == "" {
		jsonError(w, `{"error":"not found"}`, http.StatusNotFound)
		return
	}
	id, action := parts[0], parts[1]
	method := r.Method
	switch {
	case action == "identities" && method == http.MethodPost:
		s.linkIdentity(w, r, id)
	case action == "identities" && method == http.MethodDelete:
		s.unlinkIdentity(w, r, id)
	case action == "retire" && method == http.MethodPost:
		s.retireIdentityUser(w, id)
	case action == "unretire" && method == http.MethodPost:
		s.unretireIdentityUser(w, id)
	case action == "profile" && method == http.MethodPut:
		s.setPersonProfile(w, r, id)
	case action == "identities" || action == "retire" || action == "unretire" || action == "profile":
		jsonError(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	default:
		jsonError(w, `{"error":"not found"}`, http.StatusNotFound)
	}
}

func (s *Server) unretireIdentityUser(w http.ResponseWriter, userID string) {
	switch err := s.users.UnretireIdentityUser(userID); {
	case errors.Is(err, store.ErrUserNotFound):
		jsonError(w, `{"error":"user not found"}`, http.StatusNotFound)
	case err != nil:
		jsonError(w, `{"error":"failed to unretire user"}`, http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) setPersonProfile(w http.ResponseWriter, r *http.Request, userID string) {
	var b struct {
		ProfileID *string `json:"profile_id"`
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(&b) != nil {
		jsonError(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
		return
	}
	switch err := s.users.SetPersonProfile(userID, b.ProfileID); {
	case errors.Is(err, store.ErrUserNotFound):
		jsonError(w, `{"error":"user not found"}`, http.StatusNotFound)
	case errors.Is(err, store.ErrProfileNotFound):
		jsonError(w, `{"error":"profile not found"}`, http.StatusBadRequest)
	case err != nil:
		jsonError(w, `{"error":"failed to set profile"}`, http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}
