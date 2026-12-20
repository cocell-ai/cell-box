package image

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var registryImage = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[a-f0-9]{64}$`)
var registryRepository = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*$`)

func ValidRegistryImage(value string) bool { return registryImage.MatchString(value) }
func ValidRepository(value string) bool    { return registryRepository.MatchString(value) }
func ValidPlatform(value string) bool      { return value == "" || validPlatform(value) }

type BuildKitOptions struct {
	Address      string
	Binary       string
	Repository   string
	Base         string
	GuestBinary  string
	Platform     string
	DockerConfig string
	// BuildID gives each build attempt a distinct mutable tag while preserving
	// the content-derived Key used for image identity.
	BuildID string
	// NoCache forces BuildKit to execute every Dockerfile step for this build.
	NoCache bool
	// LogWriter receives combined BuildKit stdout and stderr as they are emitted.
	LogWriter io.Writer
}

type BuildKitResult struct {
	Image  string `json:"image"`
	Digest string `json:"digest"`
	Tag    string `json:"tag"`
	Key    string `json:"key"`
	Base   string `json:"base"`
}

type boundedOutput struct {
	mu   sync.Mutex
	data []byte
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const limit = 64 << 10
	if len(b.data) < limit {
		remaining := limit - len(b.data)
		b.data = append(b.data, p[:min(len(p), remaining)]...)
	}
	return len(p), nil
}

// PrepareBuildKit sends a fixed build context to BuildKit and publishes it.
// The returned manifest digest can be used by either runtime provider.
func PrepareBuildKit(ctx context.Context, opts BuildKitOptions) (BuildKitResult, error) {
	var zero BuildKitResult
	if !strings.HasPrefix(opts.Address, "unix:///") || strings.ContainsAny(opts.Address, "\x00\n\r") {
		return zero, errors.New("a Unix BuildKit socket is required")
	}
	if !registryImage.MatchString(opts.Base) || !registryRepository.MatchString(opts.Repository) {
		return zero, errors.New("immutable base image and registry repository are required")
	}
	if opts.Platform != "" && !validPlatform(opts.Platform) {
		return zero, errors.New("invalid platform")
	}
	if err := validateGuest(opts.GuestBinary); err != nil {
		return zero, fmt.Errorf("guest binary: %w", err)
	}
	guestHash, err := hashFile(opts.GuestBinary)
	if err != nil {
		return zero, err
	}
	keyParts := []string{ImageVersion, GuestProtocolVersion, opts.Base, opts.Platform, guestHash, "", ""}
	keyBytes := sha256.Sum256([]byte(strings.Join(keyParts, "\n")))
	key := hex.EncodeToString(keyBytes[:])
	tag := opts.Repository + ":cellbox-" + key
	if opts.BuildID != "" {
		buildIDHash := sha256.Sum256([]byte(opts.BuildID))
		tag += "-" + hex.EncodeToString(buildIDHash[:8])
	}
	dir, err := os.MkdirTemp("", "cellbox-buildkit-")
	if err != nil {
		return zero, err
	}
	defer os.RemoveAll(dir)
	contextDir := filepath.Join(dir, "context")
	if err = os.Mkdir(contextDir, 0700); err != nil {
		return zero, err
	}
	if err = copyRegular(opts.GuestBinary, filepath.Join(contextDir, "guest"), 0755); err != nil {
		return zero, err
	}
	if copiedHash, e := hashFile(filepath.Join(contextDir, "guest")); e != nil || copiedHash != guestHash {
		return zero, errors.New("guest changed while preparing image")
	}
	dockerfile := "FROM " + opts.Base + "\n"
	dockerfile += "LABEL " + ManagedLabel + "=\"" + ImageVersion + "\" " + IdentityLabel + "=\"" + key + "\" " + GuestProtocolLabel + "=\"" + GuestProtocolVersion + "\"\nCOPY --chmod=0755 guest /opt/cellbox/bin/cellbox-container-agent\n"
	if err = os.WriteFile(filepath.Join(contextDir, "Dockerfile"), []byte(dockerfile), 0600); err != nil {
		return zero, err
	}
	if opts.Binary == "" {
		opts.Binary = "buildctl"
	}
	metadata := filepath.Join(dir, "metadata.json")
	args := []string{"--addr", opts.Address, "build", "--frontend", "dockerfile.v0", "--local", "context=" + contextDir, "--local", "dockerfile=" + contextDir, "--output", "type=image,name=" + tag + ",push=true", "--metadata-file", metadata}
	if opts.Platform != "" {
		args = append(args, "--opt", "platform="+opts.Platform)
	}
	if opts.NoCache {
		args = append(args, "--no-cache")
	}
	cmd := exec.CommandContext(ctx, opts.Binary, args...)
	if opts.DockerConfig != "" {
		cmd.Env = append(os.Environ(), "DOCKER_CONFIG="+opts.DockerConfig)
	}
	output := &boundedOutput{}
	var combined io.Writer = output
	if opts.LogWriter != nil {
		combined = io.MultiWriter(output, opts.LogWriter)
	}
	cmd.Stdout, cmd.Stderr = combined, combined
	err = cmd.Run()
	if err != nil {
		return zero, fmt.Errorf("BuildKit build failed: %w: %s", err, strings.TrimSpace(string(output.data)))
	}
	data, err := os.ReadFile(metadata)
	if err != nil {
		return zero, fmt.Errorf("BuildKit metadata: %w", err)
	}
	var result struct {
		Digest string `json:"containerimage.digest"`
	}
	if err = json.Unmarshal(data, &result); err != nil || !imageIDPattern.MatchString(result.Digest) {
		return zero, errors.New("BuildKit returned no valid registry digest")
	}
	return BuildKitResult{Image: opts.Repository + "@" + result.Digest, Digest: result.Digest, Tag: tag, Key: key, Base: opts.Base}, nil
}
