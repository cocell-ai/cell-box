package image

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestResolveRegistryImageUsesOperatorCredentials(t *testing.T) {
	backend := registry.New()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || password != "test-password" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if user != "source" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	ref, err := name.ParseReference(host+"/source:v1", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	base, err := random.Image(1024, 1)
	if err != nil {
		t.Fatal(err)
	}
	configFile, err := base.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	configFile.OS, configFile.Architecture = "linux", "amd64"
	base, err = mutate.ConfigFile(base, configFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, base, remote.WithAuth(&authn.Basic{Username: "source", Password: "test-password"})); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	config, _ := json.Marshal(map[string]any{"auths": map[string]any{host: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte("source:test-password"))}}})
	if err := os.WriteFile(filepath.Join(dir, "config.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", dir)
	resolved, err := ResolveRegistryImage(context.Background(), ref.Name(), "linux/amd64", host)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := base.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if want := ref.Context().Digest(digest.String()).Name(); resolved.Source != want {
		t.Fatalf("resolved source = %s, want %s", resolved.Source, want)
	}
}
