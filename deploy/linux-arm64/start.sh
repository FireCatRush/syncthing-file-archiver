#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")"
if [ "$(uname -m)" != "aarch64" ] && [ "$(uname -m)" != "arm64" ]; then
    echo "This package requires a Linux ARM64 OS. Check uname -m."
    exit 1
fi
chmod u+x ./send ./vendor/syncthing
if [ "$#" -gt 1 ]; then
    echo "Usage: sh start.sh [/absolute/source/folder]"
    exit 1
fi
if [ "$#" -eq 1 ]; then
    case "$1" in
        /*) exec ./send -source "$1" ;;
        *) echo "Use an absolute directory path."; exit 1 ;;
    esac
fi
exec ./send
