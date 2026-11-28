mountpoint -q /data
mkdir -p /data/container/rootfs /run/loop-runtime
cd /data/container
tar --numeric-owner -xf /dev/wdc -C rootfs
cp /run/kw-lower/loop-spec config.json
if [ "$arch" = amd64 ]; then
    mountpoint -q /proc/sys/fs/binfmt_misc || mount -t binfmt_misc binfmt_misc /proc/sys/fs/binfmt_misc
    printf '%s' ':loop-amd64:M::\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x3e\x00:\xff\xff\xff\xff\xff\xff\xff\x00\x00\x00\x00\x00\x00\x00\x00\x00\xfe\xff\xff\xff:/usr/local/bin/buildkit-qemu-x86_64:F' >/proc/sys/fs/binfmt_misc/register
fi
if [ -e /proc/self/fd/7 ]; then
    # The container has its own devpts mount. Its stdin identifies the slave.
    (
        while [ ! -s /run/loop-runtime/pid ]; do sleep 0.05; done
        pid=$(cat /run/loop-runtime/pid)
        while read -r rows cols <&7; do
            stty rows "$rows" cols "$cols" <"/proc/$pid/fd/0" || break
        done
    ) 3>&- 4>&- 5>&- 6>&- &
    resize_pid=$!
fi
status=0
crun --root /run/loop-runtime/state --cgroup-manager=disabled run --pid-file /run/loop-runtime/pid --bundle /data/container loop <&6 >&3 2>&4 3>&- 4>&- 5>&- 6>&- 7>&- || status=$?
if [ -n "${resize_pid:-}" ]; then kill "$resize_pid" 2>/dev/null || true; wait "$resize_pid" 2>/dev/null || true; fi
exec 3>&- 4>&- 6>&- 7>&-
printf 'EXIT %d\n' "$status" >&5
read -r reply <&5
[ "$reply" = OK ]
