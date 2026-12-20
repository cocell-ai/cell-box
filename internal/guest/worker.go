// A worker implements the Guest protocol. Its supervisor owns the workload process
// and listening addresses, so changing the worker does not restart the workload.
package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/cocell-ai/cell-box/internal/guestapi"
)

const workerBusyHeader = "X-Cellbox-Worker-Busy"
const workerABI = "cellbox-worker-v2"

const supervisorCapability = "cellbox-process-control-v5"

type pendingWorkKey struct{}

type workerStart struct {
	Config            guestapi.Config
	Staged            bool
	Directory, Socket string
}

type workerState struct {
	ABI, Identity, BoxID string
	Active               bool
}

func unixTransport(path string) *http.Transport {
	return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path)
	}, IdleConnTimeout: 30 * time.Second}
}

func lifecycleChange(r *http.Request) bool {
	return r.Method == "POST" && (r.URL.Path == "/v1/identity" || r.URL.Path == "/v1/activate")
}

func ServeWorker(input io.Reader) error {
	var w workerStart
	if err := json.NewDecoder(io.LimitReader(input, 2<<20)).Decode(&w); err != nil {
		return err
	}
	ctl := &http.Client{Transport: unixTransport(filepath.Join(w.Directory, "control")), Timeout: 8 * time.Second}
	res, err := ctl.Get("http://supervisor/__supervisor/capabilities")
	if err != nil {
		return fmt.Errorf("supervisor capability negotiation: %w", err)
	}
	var capability string
	err = json.NewDecoder(io.LimitReader(res.Body, 1024)).Decode(&capability)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || err != nil || capability != supervisorCapability {
		return errors.New("incompatible supervisor process control")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	s, err := NewServer(w.Config, self, w.Staged)
	if err != nil {
		return err
	}
	launch := func(path string, input any, boxID string) (*os.Process, error) {
		body, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequest(http.MethodPost, "http://supervisor"+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if boxID != "" {
			req.Header.Set(guestapi.BoxIDHeader, boxID)
		}
		res, err := ctl.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			detail, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
			return nil, fmt.Errorf("workload launch failed: %s", bytes.TrimSpace(detail))
		}
		var pid int
		if json.NewDecoder(res.Body).Decode(&pid) != nil || pid <= 0 {
			return nil, errors.New("invalid workload PID from supervisor")
		}
		// PID is only an opaque presence marker; the supervisor owns the process.
		return &os.Process{Pid: pid}, nil
	}
	s.launch = func(cfg guestapi.Config) (*os.Process, error) {
		return launch("/process", cfg.Command, cfg.Env[guestapi.BoxIDEnv])
	}
	statePath := filepath.Join(w.Directory, "state")
	var stateMu sync.Mutex
	save := func() error {
		stateMu.Lock()
		defer stateMu.Unlock()
		s.mu.Lock()
		s.identityMu.Lock()
		state := workerState{workerABI, s.identity, s.boxID, s.active}
		s.identityMu.Unlock()
		s.mu.Unlock()
		raw, err := json.Marshal(state)
		if err != nil {
			return err
		}
		if err = os.WriteFile(statePath+".next", raw, 0600); err != nil {
			return err
		}
		return os.Rename(statePath+".next", statePath)
	}
	raw, err := os.ReadFile(statePath)
	switch {
	case err == nil:
		var state workerState
		if err = json.Unmarshal(raw, &state); err != nil || state.ABI != workerABI {
			return errors.New("incompatible Guest handoff state")
		}
		s.identity, s.boxID, s.active = state.Identity, state.BoxID, state.Active
	case errors.Is(err, os.ErrNotExist):
		if err = s.Start(); err != nil {
			return err
		}
		if err = save(); err != nil {
			return err
		}
	default:
		return err
	}
	handler := s.Handler()
	mux := http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/__worker/ready" {
			out.Header().Set("X-Cellbox-Worker-ABI", workerABI)
			out.Header().Set("X-Cellbox-Process-Control", supervisorCapability)
			out.WriteHeader(http.StatusOK)
			return
		}
		if r.Header.Get(workerBusyHeader) == "1" {
			r = r.WithContext(context.WithValue(r.Context(), pendingWorkKey{}, true))
			r.Header.Del(workerBusyHeader)
		}
		if r.Method == "GET" && r.URL.Path == "/healthz" {
			out.Header().Set("X-Cellbox-Worker-ABI", workerABI)
		}
		if !lifecycleChange(r) {
			handler.ServeHTTP(out, r)
			return
		}
		// Record the new identity/process selection before acknowledging a mutation.
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, r)
		if err := save(); err != nil {
			http.Error(out, "cannot save Guest handoff state", 500)
			return
		}
		for k, values := range result.Header() {
			out.Header()[k] = values
		}
		out.WriteHeader(result.Code)
		_, _ = out.Write(result.Body.Bytes())
	})
	l, err := net.Listen("unix", w.Socket)
	if err != nil {
		return err
	}
	defer l.Close()
	return (&http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}).Serve(l)
}

const processJSONLimit = (1 << 20) + 6*4096

func (m *guestManager) launch(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/__supervisor/capabilities" {
		writeJSON(w, http.StatusOK, supervisorCapability)
		return
	}
	if r.URL.Path != "/process" {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodGet {
		m.processMu.Lock()
		running := m.workloadPIDLocked() != 0
		m.processMu.Unlock()
		writeJSON(w, http.StatusOK, running)
		return
	}
	if r.Method == http.MethodDelete {
		m.processMu.Lock()
		defer m.processMu.Unlock()
		if m.workloadPIDLocked() != 0 {
			if err := stopWorkload(m.process); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		m.process, m.processDone, m.command = nil, nil, nil
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	var argv []string
	if !decodeJSONLimit(w, r, &argv, processJSONLimit) {
		return
	}
	boxID := r.Header.Get(guestapi.BoxIDHeader)
	if boxID != "" && !boxIDPattern.MatchString(boxID) {
		http.Error(w, "invalid workload Box ID", 400)
		return
	}
	m.processMu.Lock()
	defer m.processMu.Unlock()
	if pid := m.workloadPIDLocked(); pid != 0 {
		if slices.Equal(m.command, argv) {
			writeJSON(w, 200, pid)
			return
		}
		http.Error(w, "workload still running", 409)
		return
	}
	// A completed command owns any descendants it left behind. Forget its PID.
	m.process, m.processDone, m.command = nil, nil, nil
	cfg := m.cfg
	cfg.Command = argv
	if boxID != "" {
		cfg.Env = maps.Clone(cfg.Env)
		if cfg.Env == nil {
			cfg.Env = make(map[string]string)
		}
		cfg.Env[guestapi.BoxIDEnv] = boxID
	}
	proc, done, err := spawnWorkload(m.self, cfg)
	if err != nil {
		http.Error(w, fmt.Sprintf("start workload: %v", err), 500)
		return
	}
	m.process, m.processDone, m.command = proc, done, argv
	writeJSON(w, 200, proc.Pid)
}

func (m *guestManager) workloadPIDLocked() int {
	if m.process == nil || m.processDone == nil {
		return 0
	}
	select {
	case <-m.processDone:
		m.process, m.processDone, m.command = nil, nil, nil
		return 0
	default:
		return m.process.Pid
	}
}
