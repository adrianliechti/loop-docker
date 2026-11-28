#!/bin/sh
# Runs inside the unkernel VM. Only /data persists.
set -eu
umask 022
mountpoint -q /data || { echo "unkernel data disk is not mounted" >&2; exit 1; }
base=/data/loop-docker
# BuildKit and crun are part of the guest image. Earlier versions installed
# them on this disk.
rm -rf "$base/tools"

stage_dir=$base/staging
rm -rf "$stage_dir"
mkdir -p "$stage_dir/context" "$stage_dir/result" /run/loop-context /run/loop-result /run/loop-dockerfile
tar -xf /dev/wdc -C "$stage_dir/context"
mount --bind "$stage_dir/context" /run/loop-context
mount -o remount,bind,ro /run/loop-context
mount --bind "$stage_dir/result" /run/loop-result
if [ -f /run/kw-lower/loop-Dockerfile ]; then
    cp /run/kw-lower/loop-Dockerfile /run/loop-dockerfile/Dockerfile
fi
if [ -f /run/kw-lower/loop-ignore ]; then
    cp /run/kw-lower/loop-ignore /run/loop-dockerfile/Dockerfile.dockerignore
fi
export BUILDKIT_HOST=unix:///run/loop-buildkit.sock

# The guest kernel has no device-cgroup BPF. crun can execute a build
# container with its mount/PID namespaces while leaving cgroups to the VM.
printf '%s\n' '#!/bin/sh' 'exec crun --cgroup-manager=disabled "$@"' >/run/loop-crun
chmod 755 /run/loop-crun
cat >/run/loop-buildkit.toml <<'TOML'
[worker.oci]
  max-parallelism = 1
TOML
buildkitd --config /run/loop-buildkit.toml --root "$base/cache" --addr "$BUILDKIT_HOST" \
    --containerd-worker=false --oci-worker=true --oci-worker-net=host \
    --oci-worker-snapshotter=overlayfs --oci-worker-binary=/run/loop-crun \
    --oci-worker-platform linux/arm64 --oci-worker-platform linux/amd64 >/run/loop-buildkit.log 2>&1 &
pid=$!
cleanup() {
    kill "$pid" 2>/dev/null || true
    wait "$pid" || true
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
# Socket creation precedes gRPC readiness, especially on a cold emulated
# worker. Retry the inexpensive RPC while the daemon is still alive.
ready=
deadline=$(( $(date +%s) + 180 ))
while [ "$(date +%s)" -lt "$deadline" ]; do
    if ! kill -0 "$pid" 2>/dev/null; then break; fi
    if [ -S /run/loop-buildkit.sock ] && buildctl --timeout 30 debug workers >/run/loop-workers.log 2>&1; then
        ready=1
        break
    fi
    sleep 1
done
if [ -z "$ready" ]; then
    cat /run/loop-buildkit.log /run/loop-workers.log >&2
    exit 1
fi
cat /run/loop-workers.log >&2
# Only buildctl uses this helper. Its config and the per-boot TLS material
# live outside the build context, image layers and persistent worker cache.
authdir=$(mktemp -d /run/loop-auth.XXXXXX)
printf '%s\n' '{"credsStore":"loop-host"}' >"$authdir/config.json"
cat >"$authdir/docker-credential-loop-host" <<'HELPER'
#!/bin/sh
[ "$1" = get ] || exit 1
exec curl -q --silent --show-error --fail --noproxy '*' --config /run/kw-lower/loop-auth-curl --data-binary @-
HELPER
chmod 700 "$authdir/docker-credential-loop-host"
DOCKER_CONFIG="$authdir" PATH="$authdir:$PATH" buildctl "$@"
tar -cf /dev/wdd -C /run/loop-result .
