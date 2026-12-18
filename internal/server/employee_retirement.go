package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

var retirementKey = regexp.MustCompile("^[0-9a-f]{64}$")

func (s *Server) employeeGate(public http.Handler, uid, registration, token string) (http.Handler, http.Handler) {
	var gate sync.RWMutex
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gate.RLock()
		defer gate.RUnlock()
		if retired, err := s.users.EmployeeRetired(uid); err != nil || retired {
			http.NotFound(w, r)
			return
		}
		public.ServeHTTP(w, r)
	})
	revoke := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/revoke" || len(token) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 || !retirementKey.MatchString(r.Header.Get("Idempotency-Key")) {
			http.NotFound(w, r)
			return
		}
		var v struct {
			ID           string `json:"relay_id"`
			Registration string `json:"registration"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		d.DisallowUnknownFields()
		if d.Decode(&v) != nil || d.Decode(new(any)) != io.EOF || uid == "" || v.ID != uid || v.Registration != registration {
			http.NotFound(w, r)
			return
		}
		gate.Lock()
		defer gate.Unlock()
		if err := s.users.RetireEmployee(uid, registration); err != nil {
			http.Error(w, "cleanup pending", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return guarded, revoke
}

func (s *Server) configureRetirement(srv *http.Server, registration string) error {
	uid := os.Getenv("ARC_RELAY_EMPLOYEE_ID")
	file := os.Getenv("ARC_RELAY_EMPLOYEE_REVOKE_TOKEN_FILE")
	var token string
	if file != "" {
		const mountPath = "/run/secrets/revoke.token"
		if file != mountPath {
			return errors.New("unexpected employee retirement token path")
		}
		b, err := os.ReadFile(mountPath)
		if err != nil {
			return err
		}
		token = strings.TrimSpace(string(b))
		if len(token) < 32 || uid == "" {
			return errors.New("invalid employee retirement configuration")
		}
	}
	if uid == "" {
		return errors.New("missing employee identity")
	}
	guarded, revoke := s.employeeGate(srv.Handler, uid, registration, token)
	srv.Handler = guarded
	if file == "" {
		return nil
	}
	const path = "/run/employee-control/revoke.sock"
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		_ = l.Close()
		return err
	}
	control := &http.Server{Handler: revoke, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	go func() {
		if err := control.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = srv.Close()
		}
	}()
	return nil
}
