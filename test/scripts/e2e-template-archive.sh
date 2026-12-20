#!/bin/bash
# SOURCE_IMAGE starts a process that writes image-import-ok to imported-proof.txt in the workspace.
set -euo pipefail
[[ $# == 3 ]] || { echo "Usage: $0 API_URL PROFILE_ID SOURCE_IMAGE" >&2; exit 2; }
uv run python - "$@" <<'PY'
import json
import os
import sys
import time
import urllib.error
import urllib.request
import uuid

base, profile, source = sys.argv[1:]
base = base.rstrip('/')
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
boxes, archives = [], []
volumes = set()

def call(method, path, data=None):
    headers = {}
    if os.environ.get('CELLBOX_CLIENT_TOKEN'):
        headers['Authorization'] = 'Bearer ' + os.environ['CELLBOX_CLIENT_TOKEN']
    if os.environ.get('CELLBOX_CLIENT_ID'):
        headers['X-Cellbox-Client-ID'] = os.environ['CELLBOX_CLIENT_ID']
    if data is not None:
        headers['Content-Type'] = 'application/json'
        data = json.dumps(data).encode()
    request = urllib.request.Request(base + path, method=method, data=data, headers=headers)
    try:
        with opener.open(request, timeout=60) as response:
            payload = response.read()
            if 'application/json' in response.headers.get('Content-Type', ''):
                return json.loads(payload)
            return payload
    except urllib.error.HTTPError as error:
        raise RuntimeError(f'{method} {path}: HTTP {error.code}: {error.read().decode()}') from None

def wait(op):
    deadline = time.monotonic() + 900
    while op['status'] in ('queued', 'running'):
        if time.monotonic() >= deadline:
            raise RuntimeError('Operation timed out: ' + op['id'])
        time.sleep(1)
        op = call('GET', '/v1/operations/' + op['id'])
    if op['status'] != 'succeeded':
        raise RuntimeError('Operation failed: ' + json.dumps(op))
    return op

def create(path, body):
    op = call('POST', path, body)
    boxes.append(op['targetId'])
    box_id = wait(op)['targetId']
    record = call('GET', '/v1/boxes/' + box_id)
    if record.get('homeVolumeId'):
        volumes.add(record['homeVolumeId'])
    volumes.update(m['volumeId'] for m in record.get('mounts', []) if m.get('volumeId'))
    return box_id

try:
    configured = next(p for p in call('GET', '/v1/profiles') if p['id'] == profile)
    workspace = configured['workspace']
    box_id = create('/v1/boxes', {'image': source, 'profileId': profile, 'ownerKey': 'image-archive-e2e-' + str(uuid.uuid4())})
    box = call('GET', '/v1/boxes/' + box_id)
    assert '@sha256:' in box['image'] and box['profileId'] == profile
    source_digest = box['image']
    print('PASS: source image resolved and Box created', flush=True)

    if box['capabilities']['archives'] != 'stopped-workspace' or box['capabilities']['suspend'] != 'same-node-checkpoint':
        raise RuntimeError('archive E2E requires a persistent-HOME Kubernetes profile with checkpoint support')
    for _ in range(30):
        try:
            if call('GET', f'/v1/boxes/{box_id}/files?path=imported-proof.txt') == b'image-import-ok':
                break
        except RuntimeError:
            pass
        time.sleep(1)
    else:
        raise RuntimeError('Imported startup command did not create its proof file')
    box = call('GET', '/v1/boxes/' + box_id)
    assert box['image'] == source_digest
    execution = wait(call('POST', f'/v1/boxes/{box_id}/execs', {'argv': ['/bin/cat', workspace + '/imported-proof.txt'], 'expectedGeneration': box['generation']}))
    result = call('GET', '/v1/execs/' + execution['result']['execId'])['result']
    assert result['exitCode'] == 0 and result['stdout'] == 'image-import-ok'
    print('PASS: imported command runs; exec and file APIs work', flush=True)

    if box['capabilities']['suspend'] == 'same-node-checkpoint':
        wait(call('POST', f'/v1/boxes/{box_id}:suspend'))
        assert call('GET', '/v1/boxes/' + box_id)['phase'] == 'suspended'
        wait(call('POST', f'/v1/boxes/{box_id}:resume'))
        assert call('GET', f'/v1/boxes/{box_id}/files?path=imported-proof.txt') == b'image-import-ok'
        print('PASS: imported sandbox suspends and resumes', flush=True)

    wait(call('POST', f'/v1/boxes/{box_id}:suspend'))
    archive = wait(call('POST', f'/v1/boxes/{box_id}/archives'))['result']['archiveId']
    archives.append(archive)
    # Free the source's resources so restoration also works on a small test node.
    wait(call('POST', f'/v1/boxes/{box_id}:destroy'))
    boxes.remove(box_id)
    restored_id = create('/v1/boxes:restore', {'ownerKey': 'image-import-restore-' + str(uuid.uuid4()), 'archiveId': archive})
    restored = call('GET', '/v1/boxes/' + restored_id)
    assert restored['phase'] == 'staged' and restored['image'] == source_digest
    assert call('GET', f'/v1/boxes/{restored_id}/files?path=imported-proof.txt') == b'image-import-ok'
    wait(call('POST', f'/v1/boxes/{restored_id}:activate'))
    restored = call('GET', '/v1/boxes/' + restored_id)
    print('PASS: archive restore reuses imported image and activation succeeds', flush=True)
finally:
    failed = False
    for box_id in reversed(boxes):
        try:
            record = call('GET', '/v1/boxes/' + box_id)
            if record.get('homeVolumeId'):
                volumes.add(record['homeVolumeId'])
            volumes.update(m['volumeId'] for m in record.get('mounts', []) if m.get('volumeId'))
            wait(call('POST', f'/v1/boxes/{box_id}:destroy'))
        except Exception as error:
            failed = True
            print(f'Could not destroy test sandbox {box_id}: {error}', file=sys.stderr)
    for archive in archives:
        try:
            call('DELETE', '/v1/archives/' + archive)
        except Exception as error:
            failed = True
            print(f'Could not delete test archive {archive}: {error}', file=sys.stderr)
    for volume_id in sorted(volumes):
        try:
            volume = call('GET', '/v1/volumes/' + volume_id)
            if volume['phase'] != 'deleted':
                wait(call('DELETE', '/v1/volumes/' + volume_id))
        except Exception as error:
            failed = True
            print(f'Could not delete test volume {volume_id}: {error}', file=sys.stderr)
    if failed:
        raise RuntimeError('Test resource cleanup incomplete; inspect the IDs above')
print('PASS: image Box and archive E2E completed; test sandboxes and archives removed')
PY
