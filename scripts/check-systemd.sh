#!/usr/bin/env bash
set -euo pipefail
umask 077
repo="$(cd "$(dirname "$0")/.." && pwd -P)"
# Local Linux x64 check. This runs a temporary user unit, never installs
# or enables it. A Linux receiver is a test harness only.
[[ "$(uname -m)" == x86_64 && "$EUID" -ne 0 && -d /run/systemd/system ]]
version=$(tr -d '\r\n' < "$repo/VERSION")
pkg="sfa-client-linux-amd64-v$version.tar.gz"
dir=$(realpath -e "${1:-$repo/build/preview}")
cd "$repo"
(cd "$dir"; grep -F "  $pkg" SHA256SUMS | sha256sum -c -)
systemctl --user show-environment >/dev/null
lab=$(mktemp -d /tmp/sfa-svc-test.XXXXXXXX)
unit="$(basename "$lab").service"
cli="$lab/sfa-client-linux-amd64"
srv="$lab/server"
spid=
function cleanup {
  local code=$?
  trap - EXIT
  set +e
  systemctl --user stop "$unit" >/dev/null 2>&1
  if [[ -n "$spid" ]] && kill -0 "$spid" 2>/dev/null; then
    "$srv/server" stop >/dev/null 2>&1
    if [[ "$(readlink /proc/"$spid"/exe)" == "$srv/server" ]]; then kill -TERM "$spid" 2>/dev/null; fi
    wait "$spid" 2>/dev/null
  fi
  if systemctl --user is-active --quiet "$unit"; then echo "Unit still active"; exit 1; fi
  if [[ "$(realpath -e "$lab")" == "$lab" && "$lab" =~ ^/tmp/sfa-svc-test\.[A-Za-z0-9]{8}$ && -O "$lab" && ! -L "$lab" ]]; then
    find "$lab" -xdev -depth -delete || exit 1
    [[ ! -e "$lab" ]] || exit 1
    echo "Temporary unit stopped and isolated sample data removed."
  fi
  exit "$code"
}
trap cleanup EXIT
trap 'echo "Failure at line $LINENO" >&2' ERR
tar -xzf "$dir/$pkg" -C "$lab"
mkdir -p "$srv/vendor"
if [[ -n "${SFA_TEST_SERVER:-}" ]]; then
  install -m 700 "$SFA_TEST_SERVER" "$srv/server"
else
  go build -trimpath -o "$srv/server" ./cmd/server
fi
install -m 700 "$cli/vendor/syncthing" "$srv/vendor/syncthing"
port=$(shuf -i 32000-59000 -n 1)
if [[ -n "$(ss -H -ltn "sport = :$port")" ]]; then echo "Busy"; exit 1; fi
function until_state {
  local i
  for i in $(seq 1 110); do
    if "$1" status --json 2>/dev/null | grep -qF "$2"; then return 0; fi
    sleep .4
  done
  echo "Timeout waiting for $2"
  return 1
}
function boot_receiver {
  "$srv/server" --headless --mode direct --address "127.0.0.1:$port" >>"$lab/receiver.log" 2>&1 &
  spid=$!
  until_state "$srv/server" '"engine":"ready"'
}
function run_service {
  systemd-run --user --no-ask-password --quiet --collect --unit="$unit" --working-directory="$cli" \
    -p Type=simple -p Restart=on-failure -p RestartSec=5 -p RuntimeMaxSec=420 -p TimeoutStopSec=45 \
    -p UMask=0077 -p NoNewPrivileges=yes -p KillMode=mixed -p StandardOutput=null -p StandardError=null \
    "$cli/client" service run
  until_state "$cli/client" '"engine":"ready"'
}
function unit_pid { systemctl --user show -p MainPID --value "$unit"; }
function logged {
  local i
  for i in $(seq 1 110); do
    if grep -F "\"stage\":\"$1\"" "$cli/state/activity.log" 2>/dev/null | grep -qF "\"file\":\"$2\""; then return 0; fi
    sleep .4
  done
  echo "Missing event: $1"
  return 1
}
boot_receiver
server_id=$("$srv/server" id)
"$cli/client" setup --invite "SFA3/127.0.0.1:$port/$server_id" >/dev/null
"$cli/client" service print > "$lab/system.service"
"$cli/client" service print --user > "$lab/user.service"
systemd-analyze verify "$lab/system.service"
systemd-analyze --user verify "$lab/user.service"
echo "Verified generated system and user units without installing them."
client_id=$("$cli/client" id)
"$srv/server" add "$client_id" lab-site >/dev/null
run_service
until_state "$cli/client" '"runtime":"systemd"'
until_state "$cli/client" "\"pid\":$(unit_pid),"
until_state "$cli/client" '"connected":true'
echo "Initial pairing and loopback connection passed."
if command -v pgrep >/dev/null && [[ -r /proc/self/smaps_rollup ]]; then
  owner=$(unit_pid)
  bash "$repo/scripts/measure-linux.sh" --observe "$cli" 10 > "$lab/observed.txt"
  [[ "$(unit_pid)" == "$owner" && $(wc -l < "$lab/observed.txt") == 3 ]]
  for name in client syncthing combined; do
    grep -Eq "^observed $name seconds=[0-9.]+ samples=2 cpuCorePct=[0-9.]+ rssMeanMiB=" "$lab/observed.txt"
  done
  if grep -F -e "$client_id" -e "$server_id" -e "$cli" "$lab/observed.txt"; then exit 1; fi
  echo "Observer reported both processes without identity or path; service stayed up."
fi
systemctl --user stop "$unit"
if bash "$repo/scripts/measure-linux.sh" --observe "$cli" 10 >/dev/null 2>&1; then
  echo "Observer unexpectedly reported a stopped client."
  exit 1
fi
sleep 1
run_service
until_state "$cli/client" '"connected":true'
[[ "$("$cli/client" id)" == "$client_id" ]]
echo "Paired client started without terminal input, retained original identity."
"$cli/client" doctor > "$lab/diagnostic.txt"
if grep -F -e "$client_id" -e "$server_id" -e "$cli" "$lab/diagnostic.txt"; then exit 1; fi
"$cli/client" probe --wait | grep -F 'ACK → KEEP'
until_state "$cli/client" '"stage":"KEEP"'
probe=$(find "$cli/Drop" -maxdepth 1 -type f -name 'SFA-test-*.txt' -printf '%f')
[[ "$probe" == SFA-test-*.txt ]]
cmp "$cli/Drop/$probe" "$srv/Archive/lab-site/$probe"
echo "First sample archived, acknowledged, original retained and byte compared."
"$srv/server" stop >/dev/null
wait "$spid"
spid=
until_state "$cli/client" '"connected":false'
printf '%s\n' 'Offline sample for isolated service test' > "$cli/Drop/offline.txt"
logged QUEUED offline.txt
until_state "$cli/client" '"pending":1'
before=$(unit_pid)
[[ "$before" =~ ^[1-9][0-9]+$ && "$(readlink "/proc/$before/exe")" == "$cli/client" ]]
echo "One pending file. Simulating unexpected exit of the temporary service only."
systemctl --user kill --kill-whom=main --signal=SIGKILL "$unit"
sleep 6
until_state "$cli/client" '"engine":"ready"'
after=$(unit_pid)
[[ "$before" != "$after" && "$(readlink "/proc/$after/exe")" == "$cli/client" ]]
[[ "$(systemctl --user show "$unit" --value -p NRestarts)" == 1 ]]
[[ "$("$cli/client" id)" == "$client_id" && -f "$cli/Drop/offline.txt" ]]
until_state "$cli/client" '"pending":1'
echo "systemd recovered the client and the pending original survived."
boot_receiver
until_state "$cli/client" '"connected":true'
until_state "$cli/client" '"pending":0'
cmp "$cli/Drop/offline.txt" "$srv/Archive/lab-site/offline.txt"
grep -F '"stage":"ACK"' "$cli/state/activity.log" | grep -qF '"file":"offline.txt"'
echo "Receiver returned, pending sample archived and acknowledged with matching bytes."
[[ "$cli" == "$lab/sfa-client-linux-amd64" && "$lab" =~ ^/tmp/sfa-svc-test\.[A-Za-z0-9]{8}$ ]]
"$cli/client" cleanup on --confirm DELETE >/dev/null
"$srv/server" stop >/dev/null
wait "$spid"
spid=
until_state "$cli/client" '"connected":false'
printf '%s\n' 'Isolated synthetic test after cleanup turned on' > "$lab/reference.txt"
cp "$lab/reference.txt" "$cli/Drop/final.txt"
logged QUEUED final.txt
systemctl --user restart "$unit"
until_state "$cli/client" '"engine":"ready"'
until_state "$cli/client" '"cleanup":true'
until_state "$cli/client" '"pending":1'
cmp "$lab/reference.txt" "$cli/Drop/final.txt"
boot_receiver
logged ACK final.txt
logged DELETED final.txt
[[ ! -e "$cli/Drop/final.txt" ]]
cmp "$lab/reference.txt" "$srv/Archive/lab-site/final.txt"
cmp "$cli/Drop/$probe" "$srv/Archive/lab-site/$probe"
cmp "$cli/Drop/offline.txt" "$srv/Archive/lab-site/offline.txt"
"$cli/client" cleanup off >/dev/null
echo "New sample stayed until ACK across restart and was then cleaned. Earlier retained files and all archives match."
systemctl --user stop "$unit"
sleep 6
if systemctl --user is-active --quiet "$unit" || [[ -e "$cli/state/session.json" ]]; then exit 1; fi
echo "Explicit stop respected beyond restart delay."
