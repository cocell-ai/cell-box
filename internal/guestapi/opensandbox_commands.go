package guestapi

import "time"

// OpenSandboxCommandRequest is the internal command request sent to a Guest.
type OpenSandboxCommandRequest struct {
	Command          string  `json:"command"`
	Background       bool    `json:"background"`
	WorkingDirectory *string `json:"working_directory,omitempty"`
}

type OpenSandboxOutputMessage struct {
	Text      string `json:"text"`
	Timestamp int64  `json:"timestamp"`
	IsError   bool   `json:"is_error"`
}

type OpenSandboxExecutionLogs struct {
	Stdout []OpenSandboxOutputMessage `json:"stdout"`
	Stderr []OpenSandboxOutputMessage `json:"stderr"`
}

type OpenSandboxExecutionError struct {
	Name      string   `json:"name"`
	Value     string   `json:"value"`
	Timestamp int64    `json:"timestamp"`
	Traceback []string `json:"traceback"`
	ExitCode  *int     `json:"exit_code"`
}

type OpenSandboxExecutionComplete struct {
	Timestamp             int64 `json:"timestamp"`
	ExecutionTimeInMillis int64 `json:"execution_time_in_millis"`
}

type OpenSandboxExecution struct {
	ID             *string                       `json:"id"`
	ExecutionCount *int                          `json:"execution_count"`
	Result         []any                         `json:"result"`
	Error          *OpenSandboxExecutionError    `json:"error"`
	Complete       *OpenSandboxExecutionComplete `json:"complete"`
	ExitCode       *int                          `json:"exit_code"`
	Logs           OpenSandboxExecutionLogs      `json:"logs"`
	Truncated      bool                          `json:"truncated,omitempty"`
}

type OpenSandboxCommandStatus struct {
	ID         *string    `json:"id"`
	Content    *string    `json:"content"`
	Running    *bool      `json:"running"`
	ExitCode   *int       `json:"exit_code"`
	Error      *string    `json:"error"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

type OpenSandboxCommandLogs struct {
	Content   string `json:"content"`
	Cursor    *int64 `json:"cursor"`
	Truncated bool   `json:"truncated,omitempty"`
}
