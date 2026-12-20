package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cocell-ai/cell-box/internal/guestapi"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const (
	openSandboxMaxCommands      = 64
	openSandboxCommandLogLimit  = 1 << 20
	openSandboxCommandRetention = time.Hour
)

type openSandboxCommands struct {
	mu     sync.Mutex
	jobs   map[string]*openSandboxCommand
	closed bool
}

type openSandboxCommand struct {
	mu         sync.Mutex
	id         string
	command    string
	background bool
	started    time.Time
	finished   *time.Time
	exitCode   *int
	errText    *string
	done       chan struct{}
	cancel     context.CancelFunc
	process    *os.Process
	combined   []byte
	offset     int64
	stdout     []byte
	stderr     []byte
	truncated  bool
}

type openSandboxLogWriter struct {
	job    *openSandboxCommand
	stderr bool
}

func newOpenSandboxCommands() *openSandboxCommands {
	return &openSandboxCommands{jobs: make(map[string]*openSandboxCommand)}
}

func (jobs *openSandboxCommands) close() {
	jobs.mu.Lock()
	jobs.closed = true
	for _, job := range jobs.jobs {
		job.cancel()
	}
	jobs.mu.Unlock()
}

func (w openSandboxLogWriter) Write(data []byte) (int, error) {
	j := w.job
	j.mu.Lock()
	defer j.mu.Unlock()
	length := len(data)
	combined := append(j.combined, data...)
	if len(combined) > openSandboxCommandLogLimit {
		dropped := len(combined) - openSandboxCommandLogLimit
		j.offset += int64(dropped)
		j.truncated = true
		combined = combined[dropped:]
	}
	j.combined = combined
	if !j.background {
		target := &j.stdout
		if w.stderr {
			target = &j.stderr
		}
		if available := openSandboxCommandLogLimit - len(j.stdout) - len(j.stderr); available > 0 {
			*target = append(*target, data[:min(available, len(data))]...)
		}
	}
	return length, nil
}

func (s *Server) registerOpenSandboxCommandRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/opensandbox/commands", s.openSandboxRunCommand)
	mux.HandleFunc("GET /v1/opensandbox/commands/{id}", s.openSandboxCommandStatus)
	mux.HandleFunc("GET /v1/opensandbox/commands/{id}/logs", s.openSandboxCommandLogs)
	mux.HandleFunc("POST /v1/opensandbox/commands/{id}/interrupt", s.openSandboxCommandInterrupt)
}

func (s *Server) openSandboxRunCommand(w http.ResponseWriter, r *http.Request) {
	var input guestapi.OpenSandboxCommandRequest
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.Command == "" || len(input.Command) > 131072 || strings.ContainsRune(input.Command, 0) {
		http.Error(w, "invalid command", http.StatusBadRequest)
		return
	}
	dir := s.cfg.Workspace
	if input.WorkingDirectory != nil {
		dir = *input.WorkingDirectory
		if !filepath.IsAbs(dir) || strings.ContainsRune(dir, 0) {
			http.Error(w, "working_directory must be an absolute path", http.StatusBadRequest)
			return
		}
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		http.Error(w, "working directory not found", http.StatusBadRequest)
		return
	}
	ctx := context.Background()
	if !input.Background {
		ctx = r.Context()
	}
	ctx, cancel := context.WithCancel(ctx)
	job := &openSandboxCommand{
		id: uuid.NewString(), command: input.Command, background: input.Background, started: time.Now().UTC(),
		done: make(chan struct{}), cancel: cancel,
	}
	s.openSandboxCommands.mu.Lock()
	var oldestID string
	var oldestFinished time.Time
	for id, existing := range s.openSandboxCommands.jobs {
		existing.mu.Lock()
		expired := existing.finished != nil && time.Since(*existing.finished) > openSandboxCommandRetention
		if existing.finished != nil && (oldestID == "" || existing.finished.Before(oldestFinished)) {
			oldestID, oldestFinished = id, *existing.finished
		}
		existing.mu.Unlock()
		if expired {
			delete(s.openSandboxCommands.jobs, id)
			if oldestID == id {
				oldestID = ""
			}
		}
	}
	if len(s.openSandboxCommands.jobs) >= openSandboxMaxCommands && oldestID != "" {
		delete(s.openSandboxCommands.jobs, oldestID)
	}
	if s.openSandboxCommands.closed || len(s.openSandboxCommands.jobs) >= openSandboxMaxCommands {
		s.openSandboxCommands.mu.Unlock()
		cancel()
		http.Error(w, "command capacity exceeded", http.StatusServiceUnavailable)
		return
	}
	s.openSandboxCommands.jobs[job.id] = job
	s.openSandboxCommands.mu.Unlock()
	env := make(map[string]string, len(s.cfg.Env))
	for key, value := range s.cfg.Env {
		if !strings.HasPrefix(key, "CELLBOX_") {
			env[key] = value
		}
	}
	cmd := prepareCommand(ctx, s.self, s.cfg.Agent, nil, []string{"/bin/sh", "-c", input.Command}, dir, "/home/agent", env, 0)
	cmd.Stdin = nil
	cmd.Stdout = openSandboxLogWriter{job: job}
	cmd.Stderr = openSandboxLogWriter{job: job, stderr: true}
	s.beginCommand()
	if err := cmd.Start(); err != nil {
		s.endCommand()
		cancel()
		s.openSandboxCommands.mu.Lock()
		delete(s.openSandboxCommands.jobs, job.id)
		s.openSandboxCommands.mu.Unlock()
		http.Error(w, "cannot start command: "+err.Error(), http.StatusBadRequest)
		return
	}
	job.mu.Lock()
	job.process = cmd.Process
	job.mu.Unlock()
	go func() {
		err := cmd.Wait()
		finished := time.Now().UTC()
		exit := 0
		var errorText *string
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exit = exitErr.ExitCode()
			} else {
				text := err.Error()
				errorText = &text
				exit = -1
			}
		}
		job.mu.Lock()
		job.finished = &finished
		job.exitCode = &exit
		job.errText = errorText
		job.mu.Unlock()
		cancel()
		s.endCommand()
		close(job.done)
	}()
	if !input.Background {
		select {
		case <-job.done:
		case <-r.Context().Done():
			cancel()
			return
		}
	}
	writeJSON(w, http.StatusOK, job.execution(input.Background))
}

func (j *openSandboxCommand) execution(background bool) guestapi.OpenSandboxExecution {
	j.mu.Lock()
	defer j.mu.Unlock()
	id := j.id
	result := guestapi.OpenSandboxExecution{
		ID: &id, Result: []any{},
		Logs: guestapi.OpenSandboxExecutionLogs{Stdout: []guestapi.OpenSandboxOutputMessage{}, Stderr: []guestapi.OpenSandboxOutputMessage{}},
	}
	if background {
		return result
	}
	timestamp := j.started.UnixMilli()
	if len(j.stdout) > 0 {
		result.Logs.Stdout = append(result.Logs.Stdout, guestapi.OpenSandboxOutputMessage{Text: string(j.stdout), Timestamp: timestamp})
	}
	if len(j.stderr) > 0 {
		result.Logs.Stderr = append(result.Logs.Stderr, guestapi.OpenSandboxOutputMessage{Text: string(j.stderr), Timestamp: timestamp, IsError: true})
	}
	result.Truncated = j.truncated
	result.ExitCode = j.exitCode
	if j.finished != nil {
		result.Complete = &guestapi.OpenSandboxExecutionComplete{Timestamp: j.finished.UnixMilli(), ExecutionTimeInMillis: j.finished.Sub(j.started).Milliseconds()}
	}
	if j.exitCode != nil && *j.exitCode != 0 {
		result.Error = &guestapi.OpenSandboxExecutionError{Name: "CommandExecError", Value: fmt.Sprintf("command exited with code %d", *j.exitCode), Timestamp: time.Now().UnixMilli(), Traceback: []string{}, ExitCode: j.exitCode}
	}
	return result
}

func (s *Server) openSandboxCommand(id string) *openSandboxCommand {
	s.openSandboxCommands.mu.Lock()
	defer s.openSandboxCommands.mu.Unlock()
	return s.openSandboxCommands.jobs[id]
}

func (s *Server) openSandboxCommandStatus(w http.ResponseWriter, r *http.Request) {
	job := s.openSandboxCommand(r.PathValue("id"))
	if job == nil {
		http.Error(w, "command not found", http.StatusNotFound)
		return
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	id, content, started, running := job.id, job.command, job.started, job.finished == nil
	writeJSON(w, http.StatusOK, guestapi.OpenSandboxCommandStatus{ID: &id, Content: &content, StartedAt: &started, Running: &running, ExitCode: job.exitCode, Error: job.errText, FinishedAt: job.finished})
}

func (s *Server) openSandboxCommandLogs(w http.ResponseWriter, r *http.Request) {
	job := s.openSandboxCommand(r.PathValue("id"))
	if job == nil {
		http.Error(w, "command not found", http.StatusNotFound)
		return
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	cursor := job.offset
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		var err error
		cursor, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || cursor < 0 {
			http.Error(w, "invalid cursor", http.StatusBadRequest)
			return
		}
	}
	end := job.offset + int64(len(job.combined))
	if cursor < job.offset || cursor > end {
		http.Error(w, "cursor is no longer available", http.StatusGone)
		return
	}
	content := string(job.combined[cursor-job.offset:])
	writeJSON(w, http.StatusOK, guestapi.OpenSandboxCommandLogs{Content: content, Cursor: &end, Truncated: job.truncated})
}

func (s *Server) openSandboxCommandInterrupt(w http.ResponseWriter, r *http.Request) {
	job := s.openSandboxCommand(r.PathValue("id"))
	if job == nil {
		http.Error(w, "command not found", http.StatusNotFound)
		return
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	if job.finished == nil && job.process != nil {
		if err := unix.Kill(-job.process.Pid, unix.SIGINT); err != nil && !errors.Is(err, unix.ESRCH) {
			http.Error(w, "cannot interrupt command", http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "interrupted"})
}

var _ io.Writer = openSandboxLogWriter{}
