# Local quick start (no Kubernetes)

Run Cellbox on one Linux machine with the `local-runsc` provider: a single `cellbox-server` service starts gVisor sandboxes directly, with no cluster and no containerd. Use it to try Cellbox, for development, or on a small single host. For the Kubernetes deployment, with the warm pool and the fast resume path, see [node installation](node-installation.md) and [deployment](deployment.md).

## What you get

The same REST API as the Kubernetes deployment, backed by local gVisor sandboxes:

- create Boxes directly from OCI images, run commands, read and write files, proxy HTTP to ports in a Box;
- suspend a Box to a checkpoint on this machine and resume it with process memory intact;
- persistent HOME volumes.

What it does not have: the warm pool (a resume restores a checkpoint without a prepared slot, so the figure in [Resume on Kubernetes](resume-on-kubernetes.md) does not apply), multiple nodes, and archives unless you also configure object storage. Resume timing on this provider has not been measured.

## Requirements

- Linux x86_64 (Ubuntu or Debian with systemd for the installer), and root.
- Outbound access to the registry that holds your base image. If `runsc` is not installed, the installer also downloads gVisor from `storage.googleapis.com`.
- The installer installs these packages with `apt-get` if they are missing: `skopeo`, `umoci`, `iproute2`, `iptables`, `curl`, `jq`, `bzip2`, `procps`.
- No `/dev/kvm` is needed; the default platform is `systrap`. Use `--platform kvm` only on a host with `/dev/kvm`.
- This provider uses upstream gVisor. The Cellbox gVisor build described in [node installation](node-installation.md) is only needed for the Kubernetes warm path.

The sandbox network uses addresses from `10.231.0.0/16`. Avoid a host network that overlaps it.

## Install

Download `cellbox-local-runsc-linux-amd64.tar.gz` and its `.sha256` file from the same [Cellbox release](https://github.com/cocell-ai/cell-box/releases/latest). On the Linux host, verify and unpack the archive, then run the installer:

```sh
sha256sum --check cellbox-local-runsc-linux-amd64.tar.gz.sha256
tar -xzf cellbox-local-runsc-linux-amd64.tar.gz
sudo bash cellbox-local-runsc/install-local-runsc.sh
```

For development, `make local-package` builds the same bundle under `dist/`. From a source checkout, `bash scripts/install-local-runsc.sh --ssh my-host` builds and installs it over SSH.

Options:

| Option | Meaning |
| --- | --- |
| `--image REPOSITORY@sha256:DIGEST` | Base image for the first profile. It must be an immutable digest reference and reachable from the host. Used only when no configuration exists yet |
| `--platform systrap\|kvm` | gVisor platform, default `systrap` |
| `--port PORT` | Loopback port of the API, default `8090`. Used only for a new configuration |
| `--skip-smoke` | Skip the smoke test at the end |

The default image in the sample configuration is a public Alpine image from Docker Hub. If your host cannot reach Docker Hub, pass an image from a registry it can reach.

### What the installer does

1. Checks the bundle's checksums and the host (Linux x86_64, root, systemd).
2. Installs missing packages and, if `runsc` is absent, downloads the latest upstream gVisor into `/opt/cellbox-local/runtime`.
3. Creates `/etc/cellbox-local/config.json` (mode `0600`) from [`config/local-runsc.sample.json`](../config/local-runsc.sample.json). An existing file is kept.
4. Installs the binaries into `/opt/cellbox-local/releases/<hash>/` and points `/opt/cellbox-local/current` at them. Data lives in `/var/lib/cellbox-local`.
5. Enables IPv4 forwarding (`/etc/sysctl.d/90-cellbox-local.conf`) and writes and starts `cellbox-local.service`.
6. Runs a smoke test unless skipped: it creates a Box directly from the configured image, runs a command, suspends and resumes it, checks that state survived, and cleans up.

The API listens on `127.0.0.1` only, and the installer requires a loopback address.

A successful run ends like this:

```text
Checkpoint/resume: restored the process and tmpfs token, generation 2

Installed: cellbox-local.service
API: http://127.0.0.1:8090
```

## Use it

The API has no authentication and listens on loopback. To reach it from your own machine, forward the port:

```sh
ssh -N -L 8090:127.0.0.1:8090 my-host
export CELLBOX_API_URL=http://127.0.0.1:8090
```

Set `CELLBOX_CLIENT_ID=local` and follow the [REST quick start](rest-quickstart.md) to create a Box from an image, query it, and run a command. For a native MCP client, add `$CELLBOX_API_URL/mcp` as a Streamable HTTP server. Use the same client namespace via the `X-Cellbox-Client-ID` header when overriding the server default.

Check the service with `systemctl status cellbox-local` and `journalctl -u cellbox-local`.

## Upgrade and roll back

Run the installer again with the new version. It keeps the configuration and the data, adds a new release directory, restarts the service and repeats the smoke test. The API is unavailable while the service restarts. I did not check how sandboxes that are running at that moment behave across a restart (the host used for the test had none), so list the Boxes first and suspend or finish them if the host is in use.

To roll back, point `current` at an older release and restart:

```sh
ln -sfn /opt/cellbox-local/releases/<previous-hash> /opt/cellbox-local/current
systemctl restart cellbox-local
```

Before upgrading, copy `/etc/cellbox-local` and the unit file `/etc/systemd/system/cellbox-local.service`.

## Remove

There is no uninstall script. The installer created: the service `cellbox-local.service`, `/opt/cellbox-local`, `/etc/cellbox-local`, `/var/lib/cellbox-local` (all Box data and volumes) and `/etc/sysctl.d/90-cellbox-local.conf`. Stop and disable the service before deleting them, and copy anything you need out of `/var/lib/cellbox-local` first.
