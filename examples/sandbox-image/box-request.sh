#!/bin/sh
# Render POST /v1/boxes. Volume IDs must belong to the same owner/profile.
set -eu
: "${PROJECT_ID:?}" "${REVISION_ID:?}" "${HOME_VOLUME_ID:?}" "${WORKSPACE_VOLUME_ID:?}" "${GIT_VOLUME_ID:?}"
jq -n --arg owner "$PROJECT_ID" --arg revision "$REVISION_ID" \
    --arg home "$HOME_VOLUME_ID" --arg workspace "$WORKSPACE_VOLUME_ID" --arg git "$GIT_VOLUME_ID" '
    if ([$home,$workspace,$git]|unique|length) != 3 then error("Expected three distinct volumes") else
    {ownerKey: $owner, revisionId: $revision,
     mounts: [
        {volumeId: $home, mountPath: "/home/agent"},
        {volumeId: $workspace, mountPath: "/home/agent/workspace"},
        {volumeId: $git, mountPath: "/etc/cellbox/git-ssh", readOnly: true}
     ]} end'
