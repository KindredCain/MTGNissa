#!/bin/sh
set -eu
umask 022

/bin/busybox mkdir -p /data/card-data /data/exports /data/logs

if [ "$(/bin/busybox id -u)" = 0 ]; then
    /bin/busybox chown nissa:nissa /data/card-data /data/exports /data/logs
    exec /bin/busybox chpst -u nissa:nissa /mtgnissa "$@"
fi

exec /mtgnissa "$@"
