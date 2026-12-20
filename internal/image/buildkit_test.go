package image

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareBuildKitReturnsPublishedDigest(t *testing.T) {
	guest := staticGuest(t)
	dir := t.TempDir()
	capture := filepath.Join(dir, "Dockerfile")
	script := filepath.Join(dir, "buildctl")
	contents := "#!/bin/sh\nset -eu\nwhile [ \"$#\" -gt 0 ]; do\n  case \"$1\" in\n    context=*) cp \"${1#context=}/Dockerfile\" \"$CAPTURE\" ;;\n    --metadata-file) shift; metadata=$1 ;;\n  esac\n  shift\ndone\nprintf '%s' '{\"containerimage.digest\":\"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"}' > \"$metadata\"\n"
	if err := os.WriteFile(script, []byte(contents), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAPTURE", capture)
	base := "example.com/base@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	opts := BuildKitOptions{Address: "unix:///tmp/buildkitd.sock", Binary: script, Repository: "example.com/cellbox", Base: base, GuestBinary: guest, Platform: "linux/amd64"}
	result, err := PrepareBuildKit(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if result.Image != "example.com/cellbox@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || !strings.HasPrefix(result.Tag, "example.com/cellbox:cellbox-") {
		t.Fatalf("wrong published image: %+v", result)
	}
	dockerfile, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(dockerfile), "FROM "+base+"\n") || !strings.Contains(string(dockerfile), "COPY --chmod=0755 guest /opt/cellbox/bin/cellbox-container-agent") || !strings.Contains(string(dockerfile), GuestProtocolLabel+"=\""+GuestProtocolVersion+"\"") {
		t.Fatalf("wrong fixed Dockerfile: %s", dockerfile)
	}

}

func TestPrepareBuildKitNoCacheBuildIDAndLiveLogs(t *testing.T) {
	guest := staticGuest(t)
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := filepath.Join(dir, "buildctl")
	contents := "#!/bin/sh\nset -eu\nprintf '%s\\n' \"$@\" > \"$ARGS_FILE\"\nprintf 'build output\\n'\nwhile [ \"$#\" -gt 0 ]; do\n  case \"$1\" in --metadata-file) shift; metadata=$1 ;; esac\n  shift\ndone\nprintf '%s' '{\"containerimage.digest\":\"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\"}' > \"$metadata\"\n"
	if err := os.WriteFile(script, []byte(contents), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGS_FILE", argsFile)
	var logs bytes.Buffer
	opts := BuildKitOptions{
		Address: "unix:///tmp/buildkitd.sock", Binary: script,
		Repository:  "example.com/cellbox",
		Base:        "example.com/base@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		GuestBinary: guest, BuildID: "op-123",
		NoCache: true, LogWriter: &logs,
	}
	result, err := PrepareBuildKit(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "--no-cache\n") {
		t.Fatalf("BuildKit did not receive --no-cache: %s", args)
	}
	if !strings.Contains(logs.String(), "build output") {
		t.Fatalf("BuildKit output was not streamed to LogWriter: %q", logs.String())
	}
	if result.Key == "" {
		t.Fatal("content identity key should remain populated")
	}
	firstTag, firstKey := result.Tag, result.Key
	opts.BuildID = "op-456"
	second, err := PrepareBuildKit(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if second.Tag == firstTag || second.Key != firstKey {
		t.Fatalf("build ID must separate tags without changing content identity: first=%+v second=%+v", result, second)
	}
}

func TestPrepareBuildKitRejectsMutableBase(t *testing.T) {
	_, err := PrepareBuildKit(context.Background(), BuildKitOptions{Address: "unix:///tmp/buildkitd.sock", Repository: "example.com/cellbox", Base: "ubuntu:latest"})
	if err == nil {
		t.Fatal("mutable base was accepted")
	}
}
