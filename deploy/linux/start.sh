#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")"
if [ ! -x ./client ] || [ ! -x ./vendor/syncthing ]; then
    printf '%s\n' '请完整解压对应平台的 tar.gz，并确认 client 和 vendor/syncthing 可执行。' >&2
    exit 1
fi
exec ./client "$@"
