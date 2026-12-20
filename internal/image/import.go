package image

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func validEnvironment(k, v string) bool {
	if k == "" || len(k) > 64 || len(v) > 8192 || strings.ContainsRune(v, 0) {
		return false
	}
	for i, c := range k {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func validWorkingDir(dir string) bool {
	return path.IsAbs(dir) && path.Clean(dir) == dir && !strings.ContainsRune(dir, 0)
}

func ParseRegistryReference(value, insecureRegistry string) (name.Reference, error) {
	if value == "" || len(value) > 2048 || strings.ContainsAny(value, " \t\r\n\x00") || strings.Contains(value, "://") {
		return nil, errors.New("a docker pull image reference is required, without a URL scheme")
	}
	ref, err := name.ParseReference(value)
	if err != nil {
		return nil, errors.New("invalid image reference")
	}
	if ref.Context().RegistryStr() == insecureRegistry {
		return name.ParseReference(value, name.Insecure)
	}
	return ref, nil
}

type ResolvedImage struct {
	Source     string
	Command    []string
	Env        map[string]string
	WorkingDir string
}

func ResolveRegistryImage(ctx context.Context, value, platform, insecureRegistry string) (ResolvedImage, error) {
	var out ResolvedImage
	ref, err := ParseRegistryReference(value, insecureRegistry)
	if err != nil {
		return out, err
	}
	if platform == "" {
		platform = "linux/amd64"
	}
	// The published API guest binary currently targets Linux amd64.
	if platform != "linux/amd64" {
		return out, errors.New("image import currently supports linux/amd64")
	}
	opts := []remote.Option{
		remote.WithContext(ctx),
		remote.WithPlatform(v1.Platform{OS: "linux", Architecture: "amd64"}),
		remote.WithTransport(http.DefaultTransport.(*http.Transport).Clone()),
		remote.WithAuthFromKeychain(authn.DefaultKeychain),
	}
	img, err := remote.Image(ref, opts...)
	if err != nil {
		return out, errors.New("cannot resolve source image; check registry access and credentials")
	}
	digest, err := img.Digest()
	if err != nil {
		return out, errors.New("cannot resolve source image digest")
	}
	config, err := img.ConfigFile()
	if err != nil {
		return out, errors.New("cannot read source image configuration")
	}
	if config.OS != "linux" || config.Architecture != "amd64" {
		return out, errors.New("source image platform does not match linux/amd64")
	}
	if len(config.Config.OnBuild) != 0 {
		return out, errors.New("images with ONBUILD instructions cannot be imported")
	}
	out.Source = ref.Context().Digest(digest.String()).Name()
	out.Env = map[string]string{}
	for _, entry := range config.Config.Env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !validEnvironment(k, v) {
			return out, errors.New("source image has an unsupported environment variable")
		}
		out.Env[k] = v
	}
	out.WorkingDir = config.Config.WorkingDir
	if out.WorkingDir == "" {
		out.WorkingDir = "/"
	}
	if !validWorkingDir(out.WorkingDir) {
		return out, errors.New("source image has an unsupported working directory")
	}
	out.Command = append(append([]string(nil), config.Config.Entrypoint...), config.Config.Cmd...)
	if len(out.Command) > 128 {
		return out, errors.New("source startup command has too many arguments")
	}
	for _, arg := range out.Command {
		if len(arg) > 8192 || strings.ContainsRune(arg, 0) {
			return out, errors.New("invalid source startup argument")
		}
	}
	return out, nil
}
