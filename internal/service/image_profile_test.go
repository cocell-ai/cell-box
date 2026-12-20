package service

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	api "github.com/cocell-ai/cell-box/api/v1alpha1"
	"github.com/cocell-ai/cell-box/internal/guestapi"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestApplyImageConfigurationAutoTrustsExactImageAndClonesProfile(t *testing.T) {
	image := "registry.example.test/tooling@sha256:" + strings.Repeat("b", 64)
	profile := Profile{
		ID: "profile", Provider: "resumable-k8s-pod", Image: "registry.example.test/base@sha256:" + strings.Repeat("a", 64),
		AutoTrustImportedImages: true, SharedReadOnlyHostPath: "/opt/shared",
		Guest: guestapi.Config{Command: []string{"/bin/old"}, CommandDir: "/old", Env: map[string]string{"KEEP": "profile", "SHARED": "/opt/shared/tools"}, Tools: []guestapi.Tool{{ID: "tool", Executable: "/opt/cellbox/tools/tool"}}},
	}
	command := []string{"/bin/sh", "-c", "run"}
	env := map[string]string{"IMAGE": "value", "KEEP": "image", guestapi.GuestUpdateKeyEnv: "image-key"}
	got := applyImageConfiguration(profile, image, command, "/app", env)

	if got.Image != image || !reflect.DeepEqual(got.Guest.Command, command) || got.Guest.CommandDir != "/app" {
		t.Fatalf("image startup config was not applied: %+v", got)
	}
	if got.Guest.Env["IMAGE"] != "value" || got.Guest.Env["KEEP"] != "profile" || got.Guest.Env["SHARED"] != "/opt/shared/tools" {
		t.Fatalf("image/profile environment merge is wrong: %#v", got.Guest.Env)
	}
	if got.Guest.Env[guestapi.GuestUpdateKeyEnv] != "" {
		t.Fatal("imported image provided Guest trust settings")
	}
	if len(got.Guest.Tools) != 1 || !reflect.DeepEqual(got.TrustedToolImages, []string{image}) || !reflect.DeepEqual(got.MountedToolRuntimeImages, []string{image}) || !reflect.DeepEqual(got.DebugHomeImages, []string{image}) {
		t.Fatalf("exact image was not admitted for the auto-trust policy: %+v", got)
	}
	if profile.Image == image || len(profile.TrustedToolImages) != 0 || profile.Guest.Command[0] != "/bin/old" || profile.Guest.Env["KEEP"] != "profile" {
		t.Fatal("applying an image mutated the source profile")
	}
	command[0] = "/mutated"
	env["IMAGE"] = "mutated"
	if got.Guest.Command[0] != "/bin/sh" || got.Guest.Env["IMAGE"] != "value" {
		t.Fatal("output retained caller-owned slices or maps")
	}
}

func TestApplyImageConfigurationRemovesUntrustedToolAndHostMounts(t *testing.T) {
	profile := Profile{
		ID: "profile", Provider: "resumable-k8s-pod", Image: "registry.example.test/base@sha256:" + strings.Repeat("a", 64),
		SharedReadOnlyHostPath: "/opt/shared", DebugReadWriteHostPath: "/opt/shared/runtime/debug-homes",
		Guest: guestapi.Config{Env: map[string]string{"SHARED": api.SharedMountPath + "/tools"}, Tools: []guestapi.Tool{{ID: "tool", Executable: "/opt/cellbox/tools/tool"}}},
	}
	got := applyImageConfiguration(profile, "registry.example.test/other@sha256:"+strings.Repeat("c", 64), []string{"run"}, "/app", nil)
	if got.Guest.Tools != nil || got.SharedReadOnlyHostPath != "" || got.DebugReadOnlyHostPath != "" || got.DebugReadWriteHostPath != "" {
		t.Fatalf("untrusted image retained privileged tools or host paths: %+v", got)
	}
	if _, exists := got.Guest.Env["SHARED"]; exists {
		t.Fatalf("environment still points at a removed shared mount: %#v", got.Guest.Env)
	}
}

func TestPrepareBoxImagePinsRegistryDigestAndStartup(t *testing.T) {
	server := httptest.NewServer(registry.New())
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	tag, err := name.NewTag(host+"/agent:stable", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	push := func(command string) string {
		t.Helper()
		cfg, err := empty.Image.ConfigFile()
		if err != nil {
			t.Fatal(err)
		}
		cfg.OS, cfg.Architecture = "linux", "amd64"
		cfg.Config.Entrypoint = []string{"/entry"}
		cfg.Config.Cmd = []string{command}
		cfg.Config.WorkingDir = "/app"
		cfg.Config.Env = []string{"MODE=production"}
		img, err := mutate.ConfigFile(empty.Image, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.Write(tag, img); err != nil {
			t.Fatal(err)
		}
		digest, err := img.Digest()
		if err != nil {
			t.Fatal(err)
		}
		return tag.Context().Digest(digest.String()).Name()
	}
	first := push("first")
	profile := Profile{ID: "local", Provider: "local-runsc", Guest: guestapi.DefaultConfig()}
	s := Service{config: Config{Profiles: []Profile{profile}, ImageBuild: ImageBuildConfig{InsecureRegistry: host}}}
	imageRef, runtime, err := s.prepareBoxImage(t.Context(), tag.Name(), profile, Archive{}, false)
	if err != nil || imageRef != first || runtime.Image != first ||
		!reflect.DeepEqual(runtime.Guest.Command, []string{"/entry", "first"}) ||
		runtime.Guest.CommandDir != "/app" || runtime.Guest.Env["MODE"] != "production" {
		t.Fatalf("resolved runtime = %q %+v, err=%v", imageRef, runtime, err)
	}
	second := push("second")
	archive := Archive{ID: "archive", ProfileID: profile.ID, Image: first, ImageID: first, Portable: true}
	if _, _, err := s.prepareBoxImage(t.Context(), tag.Name(), profile, archive, false); err == nil {
		t.Fatal("a moved tag must not change the archived image without opt-in")
	}
	restoreRef, restore, err := s.prepareBoxImage(t.Context(), archive.imageReference(), profile, archive, false)
	if err != nil || restoreRef != first || restore.Image != first || second == first ||
		!reflect.DeepEqual(restore.Guest.Command, []string{"/entry", "first"}) {
		t.Fatalf("restore runtime = %q %+v, err=%v", restoreRef, restore, err)
	}
}
