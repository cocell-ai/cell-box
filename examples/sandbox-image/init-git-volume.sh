#!/bin/sh
# Run on the volume node with an empty, offline project volume.
set -eu
umask 077
if [ "$#" -ne 3 ]; then
    echo "Usage: $0 VOLUME_DATA_DIR PRIVATE_KEY VERIFIED_KNOWN_HOSTS" >&2
    exit 2
fi
dir=$1
[ -d "$dir" ] && [ ! -L "$dir" ] && [ "$(stat -c %a -- "$dir")" = 700 ] && [ -z "$(ls -A -- "$dir")" ] || {
    echo 'Expected an empty Git volume directory (0700)' >&2
    exit 1
}
ssh-keygen -y -P '' -f "$2" >/dev/null
ssh-keygen -l -f "$3" >/dev/null
# Match the UID/GID assigned by the Cellbox profile, including custom profiles.
owner=$(stat -c '%u:%g' -- "$dir")
stage=$(mktemp -d "$dir/.init.XXXXXXXX")
cleanup() {
    for file in "$stage/identity" "$stage/known_hosts"; do
        if [ -f "$file" ]; then unlink "$file"; fi
    done
    rmdir "$stage"
}
trap cleanup EXIT
install -m 0400 -- "$2" "$stage/identity"
install -m 0400 -- "$3" "$stage/known_hosts"
chown "$owner" "$stage/identity" "$stage/known_hosts"
ln -T -- "$stage/known_hosts" "$dir/known_hosts"
ln -T -- "$stage/identity" "$dir/identity"
