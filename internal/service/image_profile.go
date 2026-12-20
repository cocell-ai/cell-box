package service

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	api "github.com/cocell-ai/cell-box/api/v1alpha1"
	"github.com/cocell-ai/cell-box/internal/guestapi"
	"github.com/cocell-ai/cell-box/internal/image"
)

func (s *Service) creationProfile(client, id string) (Profile, error) {
	if id == "" {
		id = s.config.DefaultProfileID
	}
	if id == "" && len(s.config.Profiles) == 1 {
		id = s.config.Profiles[0].ID
	}
	if id == "" {
		return Profile{}, apiError("INVALID_REQUEST", "profileId is required when no default profile is configured")
	}
	return s.profile(client, id)
}

func (a Archive) imageReference() string {
	if a.Image != "" {
		return a.Image
	}
	return a.ImageID
}

func (s *Service) prepareBoxImage(ctx context.Context, ref string, profile Profile, source Archive, acceptImageChange bool) (string, Profile, error) {
	cfg := s.config.ImageBuild
	if _, err := image.ParseRegistryReference(ref, cfg.InsecureRegistry); err != nil {
		return "", Profile{}, apiError("INVALID_REQUEST", err.Error())
	}
	if s.config.PrepareImage != nil {
		return s.config.PrepareImage(ctx, ref, profile, source)
	}
	// A capture pins both its source image and the actual execution image. The
	// latter already contains the Guest where the provider needs one installed.
	needsGuestLayer := !profile.MountGuest && profile.Provider != "local-runsc"
	canReuseArchiveRuntime := source.ID != "" && source.ProfileID == profile.ID && image.ValidRegistryImage(source.ImageID)
	pinned := canReuseArchiveRuntime && ref == source.imageReference() && (needsGuestLayer || source.ImageID == ref)
	resolve := ref
	if pinned {
		resolve = source.ImageID
	}
	resolved, err := image.ResolveRegistryImage(ctx, resolve, "linux/amd64", cfg.InsecureRegistry)
	if err != nil {
		return "", Profile{}, apiError("IMAGE_RESOLUTION_FAILED", err.Error())
	}
	base := resolved.Source
	if pinned {
		base = source.imageReference()
	}
	if source.ID != "" && base != source.imageReference() && !(source.Portable && acceptImageChange) {
		return "", Profile{}, apiError("ARCHIVE_INCOMPATIBLE", "Archive image differs from target image")
	}
	runtimeImage := resolved.Source
	if !pinned && needsGuestLayer && canReuseArchiveRuntime && base == source.imageReference() {
		// A tag that resolves to the archived source can reuse the captured
		// execution image, whose only derived layer installs the Guest.
		runtimeImage = source.ImageID
		pinned = true
	}
	if !pinned && needsGuestLayer {
		if cfg.Address == "" {
			return "", Profile{}, apiError("UNSUPPORTED_CAPABILITY", "This profile requires an image builder to install the Guest")
		}
		prepared, err := image.PrepareBuildKit(ctx, image.BuildKitOptions{
			Address: cfg.Address, Repository: cfg.Repository, GuestBinary: cfg.GuestBinary,
			Binary: cfg.BuildctlBinary, Base: resolved.Source, Platform: "linux/amd64",
		})
		if err != nil {
			return "", Profile{}, apiError("IMAGE_PREPARATION_FAILED", "Could not prepare the image with the Cellbox Guest")
		}
		runtimeImage = prepared.Image
	}
	return base, applyImageConfiguration(profile, runtimeImage, resolved.Command, resolved.WorkingDir, resolved.Env), nil
}

func applyImageConfiguration(profile Profile, imageRef string, command []string, commandDir string, imageEnv map[string]string) Profile {
	data, err := json.Marshal(profile)
	if err != nil {
		return Profile{}
	}
	var out Profile
	if json.Unmarshal(data, &out) != nil {
		return Profile{}
	}
	out.Image = imageRef
	out.Guest.Command = append([]string(nil), command...)
	out.Guest.CommandDir = commandDir
	out.Guest.Env = maps.Clone(imageEnv)
	delete(out.Guest.Env, guestapi.GuestUpdateKeyEnv)
	if out.Guest.Env == nil {
		out.Guest.Env = map[string]string{}
	}
	if out.AutoTrustImportedImages {
		for _, images := range []*[]string{&out.TrustedToolImages, &out.MountedToolRuntimeImages, &out.DebugHomeImages} {
			if !slices.Contains(*images, imageRef) {
				*images = append(*images, imageRef)
			}
		}
	}
	if !slices.Contains(out.TrustedToolImages, imageRef) {
		out.Guest.Tools = nil
		out.Guest.CredentialSources = nil
		out.SharedReadOnlyHostPath = ""
	}
	out.DebugReadOnlyHostPath = ""
	if !profileCapabilities(out).MountedDebugHome {
		out.DebugReadWriteHostPath = ""
	}
	for key, value := range profile.Guest.Env {
		if out.SharedReadOnlyHostPath == "" && key == guestapi.GuestUpdateKeyEnv {
			continue
		}
		if out.SharedReadOnlyHostPath == "" && (value == api.SharedMountPath || strings.HasPrefix(value, api.SharedMountPath+"/")) {
			continue
		}
		out.Guest.Env[key] = value
	}
	return out
}
