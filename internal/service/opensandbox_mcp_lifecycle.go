package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type sandboxNetworkRule struct {
	Action string  `json:"action"`
	Target *string `json:"target,omitempty"`
	Ports  []int   `json:"ports,omitempty"`
}

type sandboxNetworkPolicy struct {
	DefaultAction *string              `json:"defaultAction,omitempty"`
	Egress        []sandboxNetworkRule `json:"egress,omitempty"`
}

type sandboxCreateArgs struct {
	Image                        string                `json:"image"`
	ID                           string                `json:"id,omitempty" jsonschema:"Optional Cellbox Box ID"`
	ProfileID                    string                `json:"profile_id,omitempty" jsonschema:"Optional configured runtime profile"`
	OwnerKey                     *string               `json:"owner_key,omitempty" jsonschema:"Set for a persistent project Box and omit timeout_seconds"`
	AuthUsername                 *string               `json:"auth_username,omitempty"`
	AuthPassword                 *string               `json:"auth_password,omitempty"`
	TimeoutSeconds               *float64              `json:"timeout_seconds,omitempty" jsonschema:"Temporary lifetime in seconds, default 600. Omit for persistent project Boxes."`
	ReadyTimeoutSeconds          *float64              `json:"ready_timeout_seconds,omitempty"`
	HealthCheckPollingIntervalMS *int                  `json:"health_check_polling_interval_ms,omitempty"`
	SkipHealthCheck              bool                  `json:"skip_health_check,omitempty"`
	Env                          *map[string]string    `json:"env,omitempty"`
	Metadata                     *map[string]string    `json:"metadata,omitempty"`
	Resource                     *map[string]string    `json:"resource,omitempty"`
	NetworkPolicy                *sandboxNetworkPolicy `json:"network_policy,omitempty"`
	Extensions                   *map[string]string    `json:"extensions,omitempty"`
	Entrypoint                   []string              `json:"entrypoint,omitempty"`
}

type sandboxConnectArgs struct {
	SandboxID                    string   `json:"sandbox_id"`
	ConnectTimeoutSeconds        *float64 `json:"connect_timeout_seconds,omitempty"`
	HealthCheckPollingIntervalMS *int     `json:"health_check_polling_interval_ms,omitempty"`
	SkipHealthCheck              bool     `json:"skip_health_check,omitempty"`
}

type sandboxIDArgs struct {
	SandboxID string `json:"sandbox_id"`
}

type sandboxRenewArgs struct {
	SandboxID      string  `json:"sandbox_id"`
	TimeoutSeconds float64 `json:"timeout_seconds"`
}

type sandboxFilter struct {
	OwnerKey *string            `json:"owner_key,omitempty" jsonschema:"Exact Cellbox project owner key"`
	States   []string           `json:"states,omitempty"`
	Metadata *map[string]string `json:"metadata,omitempty"`
	Page     *int               `json:"page,omitempty"`
	PageSize *int               `json:"page_size,omitempty"`
}

type sandboxListArgs struct {
	Filter *sandboxFilter `json:"filter,omitempty"`
}

type sandboxStatus struct {
	State            string     `json:"state"`
	Reason           *string    `json:"reason"`
	Message          *string    `json:"message"`
	LastTransitionAt *time.Time `json:"last_transition_at"`
}

type sandboxImage struct {
	Image string    `json:"image"`
	Auth  *struct{} `json:"auth"`
}

type sandboxInfoResult struct {
	ID           string             `json:"id"`
	Status       sandboxStatus      `json:"status"`
	Entrypoint   []string           `json:"entrypoint"`
	ExpiresAt    *time.Time         `json:"expires_at"`
	OwnerKey     string             `json:"owner_key"`
	Workspace    string             `json:"workspace"`
	HomeVolumeID string             `json:"home_volume_id,omitempty"`
	CreatedAt    time.Time          `json:"created_at"`
	Image        sandboxImage       `json:"image"`
	SnapshotID   *string            `json:"snapshot_id"`
	Platform     *struct{}          `json:"platform"`
	Allocation   *struct{}          `json:"allocation"`
	Metadata     *map[string]string `json:"metadata"`
	Extensions   *map[string]string `json:"extensions"`
}

type sandboxInfoResponse struct {
	SandboxID string            `json:"sandbox_id"`
	Info      sandboxInfoResult `json:"info"`
}

type sandboxPagination struct {
	Page        int  `json:"page"`
	PageSize    int  `json:"page_size"`
	TotalItems  int  `json:"total_items"`
	TotalPages  int  `json:"total_pages"`
	HasNextPage bool `json:"has_next_page"`
}

type sandboxListResponse struct {
	SandboxInfos []sandboxInfoResult `json:"sandbox_infos"`
	Pagination   sandboxPagination   `json:"pagination"`
}

type sandboxStatusResponse struct {
	Status string `json:"status"`
}

type sandboxRenewResponse struct {
	ExpiresAt time.Time `json:"expires_at"`
}

func sandboxMCPInfo(b boxRecord) sandboxInfoResult {
	image := b.Box.Image
	entrypoint := slices.Clone(b.Profile.Guest.Command)
	var expires *time.Time
	var metadata, extensions *map[string]string
	if b.OpenSandbox != nil {
		if b.OpenSandbox.Image != "" {
			image = b.OpenSandbox.Image
		}
		entrypoint = slices.Clone(b.OpenSandbox.Entrypoint)
		expires = &b.OpenSandbox.ExpiresAt
		metadata = sandboxOptionalMap(b.OpenSandbox.Metadata)
		extensions = sandboxOptionalMap(b.OpenSandbox.Extensions)
	}
	if entrypoint == nil {
		entrypoint = []string{}
	}
	var state string
	switch b.Box.Phase {
	case "creating", "restoring", "staged":
		state = "Pending"
	case "running":
		state = "Running"
	case "suspending":
		state = "Pausing"
	case "suspended":
		state = "Paused"
	case "resuming":
		state = "Resuming"
	case "deleting", "deleted":
		state = "Terminated"
	default:
		state = "Failed"
	}
	status := sandboxStatus{State: state}
	if b.Box.Error != nil {
		status.Message = &b.Box.Error.Message
		status.Reason = &b.Box.Error.Code
	}
	return sandboxInfoResult{
		ID: b.Box.ID, Status: status, Entrypoint: entrypoint,
		ExpiresAt: expires, CreatedAt: b.Box.CreatedAt, OwnerKey: b.Box.OwnerKey,
		Workspace: b.Box.Workspace, HomeVolumeID: b.Box.HomeVolumeID,
		Image: sandboxImage{Image: image}, Metadata: metadata, Extensions: extensions,
	}
}

func sandboxOptionalMap(value map[string]string) *map[string]string {
	if value == nil {
		return nil
	}
	return &value
}

func sandboxMap(value *map[string]string) map[string]string {
	if value == nil {
		return nil
	}
	return *value
}

func sandboxDuration(value float64, field string) (time.Duration, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value >= float64(math.MaxInt64)/float64(time.Second) {
		return 0, fmt.Errorf("%s must be a positive duration", field)
	}
	duration := time.Duration(value * float64(time.Second))
	if duration == 0 {
		return 0, fmt.Errorf("%s is too small", field)
	}
	return duration, nil
}

func sandboxReadyOptions(timeout *float64, interval *int) (time.Duration, error) {
	seconds := 30.0
	if timeout != nil {
		seconds = *timeout
	}
	if interval != nil && *interval <= 0 {
		return 0, errors.New("health_check_polling_interval_ms must be positive")
	}
	return sandboxDuration(seconds, "ready timeout")
}

// waitSandboxReady observes the admitted creation and its durable outcome.
func (s *Service) waitSandboxReady(ctx context.Context, client, id string, timeout time.Duration) (boxRecord, error) {
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		changed := s.store.Changes()
		box, err := s.openSandboxRecord(client, id)
		if err != nil {
			return boxRecord{}, err
		}
		switch box.Box.Phase {
		case "running":
			if box.Box.OperationID == "" {
				return box, nil
			}
			op, err := s.operation(client, box.Box.OperationID)
			if err != nil {
				return boxRecord{}, err
			}
			if op.Status == "succeeded" {
				return box, nil
			}
		case "failed":
			if box.Box.Error != nil {
				return boxRecord{}, box.Box.Error
			}
			return boxRecord{}, errors.New("sandbox creation failed")
		case "deleting", "deleted":
			return boxRecord{}, errors.New("sandbox was terminated before becoming ready")
		}
		select {
		case <-deadline.Done():
			return boxRecord{}, fmt.Errorf("sandbox %s readiness: %w", id, deadline.Err())
		case <-s.ctx.Done():
			return boxRecord{}, s.ctx.Err()
		case <-changed:
		}
	}
}

func (s *Service) sandboxList(ctx context.Context, client string, filter *sandboxFilter) (sandboxListResponse, error) {
	page, size := 1, 20
	if filter == nil {
		filter = &sandboxFilter{}
	}
	if filter.Page != nil {
		page = *filter.Page
	}
	if filter.PageSize != nil {
		size = *filter.PageSize
	}
	if page < 1 || size < 1 || size > 200 || page > math.MaxInt/size {
		return sandboxListResponse{}, errors.New("page must be positive and page_size must be 1..200")
	}
	where := "kind='boxes' AND client_id=? AND json_extract(record,'$.box.phase') NOT IN ('deleted','deleting')" +
		" AND (coalesce(json_type(record,'$.openSandbox'),'')!='object' OR (" +
		" coalesce(json_extract(record,'$.openSandbox.expiring'),0)=0" +
		" AND julianday(json_extract(record,'$.openSandbox.expiresAt')) > julianday(?)))"
	args := []any{client, time.Now().UTC().Format(time.RFC3339Nano)}
	if filter.OwnerKey != nil {
		if *filter.OwnerKey == "" || len(*filter.OwnerKey) > 256 {
			return sandboxListResponse{}, apiError("INVALID_REQUEST", "owner_key must contain 1..256 bytes")
		}
		where += " AND json_extract(record,'$.box.ownerKey')=?"
		args = append(args, *filter.OwnerKey)
	}
	if len(filter.States) > 0 {
		var phases []string
		for _, state := range filter.States {
			switch state {
			case "Pending":
				phases = append(phases, "creating", "restoring", "staged")
			case "Running":
				phases = append(phases, "running")
			case "Pausing":
				phases = append(phases, "suspending")
			case "Paused":
				phases = append(phases, "suspended")
			case "Resuming":
				phases = append(phases, "resuming")
			case "Failed":
				phases = append(phases, "failed")
			}
		}
		if len(phases) == 0 {
			where += " AND 0"
		} else {
			where += " AND json_extract(record,'$.box.phase') IN (?" + strings.Repeat(",?", len(phases)-1) + ")"
			for _, phase := range phases {
				args = append(args, phase)
			}
		}
	}
	if filter.Metadata != nil {
		for key, value := range *filter.Metadata {
			where += " AND EXISTS (SELECT 1 FROM json_each(runtime_records.record,'$.openSandbox.metadata') WHERE key=? AND value=?)"
			args = append(args, key, value)
		}
	}
	var total int
	if err := s.store.db.QueryRowContext(ctx, "SELECT count(*) FROM runtime_records WHERE "+where, args...).Scan(&total); err != nil {
		return sandboxListResponse{}, err
	}
	pages := (total + size - 1) / size
	result := sandboxListResponse{
		SandboxInfos: []sandboxInfoResult{},
		Pagination:   sandboxPagination{Page: page, PageSize: size, TotalItems: total, TotalPages: pages, HasNextPage: page < pages},
	}
	if page > pages {
		return result, nil
	}
	queryArgs := append(append([]any{}, args...), size, (page-1)*size)
	rows, err := s.store.db.QueryContext(ctx, "SELECT record FROM runtime_records WHERE "+where+
		" ORDER BY json_extract(record,'$.box.createdAt') DESC, id ASC LIMIT ? OFFSET ?", queryArgs...)
	if err != nil {
		return sandboxListResponse{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var record string
		if err := rows.Scan(&record); err != nil {
			return sandboxListResponse{}, err
		}
		var box boxRecord
		if err := json.Unmarshal([]byte(record), &box); err != nil {
			return sandboxListResponse{}, err
		}
		result.SandboxInfos = append(result.SandboxInfos, sandboxMCPInfo(box))
	}
	return result, rows.Err()
}

func sandboxInputSchema[T any](defaults map[string]string) *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	for name, value := range defaults {
		schema.Properties[name].Default = json.RawMessage(value)
	}
	return schema
}

func (s *Service) createMCPSandbox(ctx context.Context, client string, in sandboxCreateArgs) (Operation, error) {
	options := openSandboxCreateInput{
		ID: in.ID, ProfileID: in.ProfileID, Image: in.Image, Env: sandboxMap(in.Env),
		Metadata: sandboxMap(in.Metadata), Resource: sandboxMap(in.Resource),
		Extensions: sandboxMap(in.Extensions), Entrypoint: in.Entrypoint,
	}
	if in.OwnerKey != nil {
		if in.TimeoutSeconds != nil || len(options.Metadata) != 0 || len(options.Extensions) != 0 {
			return Operation{}, apiError("INVALID_REQUEST", "Persistent Box creation with owner_key requires omitting timeout_seconds, metadata and extensions")
		}
		return s.create(ctx, client, createRequest{
			ID: in.ID, ProfileID: in.ProfileID, Image: in.Image, OwnerKey: *in.OwnerKey, openSandbox: &options,
		}, "", false)
	}
	lifetime := 600.0
	if in.TimeoutSeconds != nil {
		lifetime = *in.TimeoutSeconds
	}
	var err error
	options.TTL, err = sandboxDuration(lifetime, "timeout_seconds")
	if err != nil {
		return Operation{}, err
	}
	if len(options.Entrypoint) == 0 {
		options.Entrypoint = []string{"tail", "-f", "/dev/null"}
	}
	return s.createOpenSandbox(ctx, client, options)
}

func (s *Service) registerOpenSandboxLifecycleTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "sandbox_create", Description: "Create a sandbox from an OCI image. Supply owner_key and omit timeout_seconds for a persistent project Box.",
		InputSchema: sandboxInputSchema[sandboxCreateArgs](map[string]string{
			"ready_timeout_seconds":            "30",
			"health_check_polling_interval_ms": "200", "skip_health_check": "false",
			"auth_username": "null", "auth_password": "null",
			"env": "null", "metadata": "null", "resource": "null", "network_policy": "null",
			"extensions": "null", "entrypoint": "null",
		}),
	},
		func(ctx context.Context, req *mcp.CallToolRequest, in sandboxCreateArgs) (*mcp.CallToolResult, sandboxInfoResponse, error) {
			var out sandboxInfoResponse
			client, err := s.openSandboxMCPClient(req)
			if err != nil {
				return nil, out, err
			}
			if in.AuthUsername != nil || in.AuthPassword != nil {
				if in.AuthUsername == nil || in.AuthPassword == nil || *in.AuthUsername == "" || *in.AuthPassword == "" {
					return nil, out, errors.New("auth_username and auth_password must be provided together")
				}
				return nil, out, errors.New("per-request registry authentication is not supported")
			}
			if in.NetworkPolicy != nil {
				return nil, out, errors.New("sandbox network policies are not supported by this deployment")
			}
			readyTimeout, err := sandboxReadyOptions(in.ReadyTimeoutSeconds, in.HealthCheckPollingIntervalMS)
			if err != nil {
				return nil, out, err
			}
			op, err := s.createMCPSandbox(ctx, client, in)
			if err != nil {
				return nil, out, err
			}
			var b boxRecord
			if in.SkipHealthCheck {
				b, err = s.openSandboxRecord(client, op.TargetID)
			} else {
				b, err = s.waitSandboxReady(ctx, client, op.TargetID, readyTimeout)
			}
			if err != nil {
				if in.OwnerKey != nil {
					return nil, out, fmt.Errorf("Box %s was admitted; inspect it before retrying: %w", op.TargetID, err)
				}
				// Accepted creates outlive the request. Persist termination on
				// failures so a timed-out call does not leak a sandbox.
				cleanup, cancel := context.WithTimeout(s.ctx, 5*time.Second)
				_, cleanupErr := s.markOpenSandboxDeleting(cleanup, client, op.TargetID, time.Now(), true)
				cancel()
				if cleanupErr != nil {
					err = errors.Join(err, fmt.Errorf("sandbox %s cleanup: %w", op.TargetID, cleanupErr))
				}
				return nil, out, err
			}
			return nil, sandboxInfoResponse{SandboxID: b.Box.ID, Info: sandboxMCPInfo(b)}, nil
		})
	mcp.AddTool(server, &mcp.Tool{
		Name: "sandbox_connect", Description: "Connect to an existing sandbox.",
		InputSchema: sandboxInputSchema[sandboxConnectArgs](map[string]string{
			"connect_timeout_seconds": "30", "health_check_polling_interval_ms": "200", "skip_health_check": "false",
		}),
	},
		func(ctx context.Context, req *mcp.CallToolRequest, in sandboxConnectArgs) (*mcp.CallToolResult, sandboxInfoResponse, error) {
			var out sandboxInfoResponse
			client, err := s.openSandboxMCPClient(req)
			if err != nil {
				return nil, out, err
			}
			timeout, err := sandboxReadyOptions(in.ConnectTimeoutSeconds, in.HealthCheckPollingIntervalMS)
			if err != nil {
				return nil, out, err
			}
			var b boxRecord
			if in.SkipHealthCheck {
				b, err = s.openSandboxRecord(client, in.SandboxID)
			} else {
				b, err = s.waitSandboxReady(ctx, client, in.SandboxID, timeout)
			}
			if err != nil {
				return nil, out, err
			}
			return nil, sandboxInfoResponse{SandboxID: b.Box.ID, Info: sandboxMCPInfo(b)}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "sandbox_get_info", Description: "Get sandbox information."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sandboxIDArgs) (*mcp.CallToolResult, sandboxInfoResult, error) {
			client, err := s.openSandboxMCPClient(req)
			if err != nil {
				return nil, sandboxInfoResult{}, err
			}
			b, err := s.openSandboxRecord(client, in.SandboxID)
			if err != nil {
				return nil, sandboxInfoResult{}, err
			}
			return nil, sandboxMCPInfo(b), nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "sandbox_list", Description: "List sandboxes, with optional owner_key, metadata and state filters."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sandboxListArgs) (*mcp.CallToolResult, sandboxListResponse, error) {
			client, err := s.openSandboxMCPClient(req)
			if err != nil {
				return nil, sandboxListResponse{}, err
			}
			out, err := s.sandboxList(ctx, client, in.Filter)
			return nil, out, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "sandbox_renew", Description: "Set sandbox expiration to timeout_seconds from now."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sandboxRenewArgs) (*mcp.CallToolResult, sandboxRenewResponse, error) {
			client, err := s.openSandboxMCPClient(req)
			if err != nil {
				return nil, sandboxRenewResponse{}, err
			}
			ttl, err := sandboxDuration(in.TimeoutSeconds, "timeout_seconds")
			if err != nil {
				return nil, sandboxRenewResponse{}, err
			}
			expires, err := s.renewOpenSandbox(ctx, client, in.SandboxID, ttl)
			return nil, sandboxRenewResponse{ExpiresAt: expires}, err
		})
	mcp.AddTool(server, &mcp.Tool{Name: "sandbox_kill", Description: "Terminate a sandbox."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sandboxIDArgs) (*mcp.CallToolResult, sandboxStatusResponse, error) {
			client, err := s.openSandboxMCPClient(req)
			if err != nil {
				return nil, sandboxStatusResponse{}, err
			}
			box, err := s.openSandboxRecord(client, in.SandboxID)
			if err != nil {
				return nil, sandboxStatusResponse{}, err
			}
			if box.OpenSandbox == nil {
				_, err = s.actionContextWithGeneration(ctx, client, in.SandboxID, "destroy", &box.Box.Generation)
			} else {
				_, err = s.markOpenSandboxDeleting(ctx, client, in.SandboxID, time.Now(), true)
			}
			if err != nil {
				return nil, sandboxStatusResponse{}, err
			}
			return nil, sandboxStatusResponse{Status: "killed"}, nil
		})
}
