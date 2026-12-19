#!/usr/bin/env bash
# Non-root. Observe a running Linux client (ARM64/x64) without launching it:
#   bash scripts/measure-linux.sh --observe <client-directory> [seconds]
# Linux x64 loopback lab. Only use trusted local archives and a test server.
# Usage: bash scripts/measure-linux.sh [release-directory] [server-binary] [idle-seconds]
set -Eeuo pipefail
umask 077
export LC_ALL=C
function same_process {
  [[ $1 =~ ^[1-9][0-9]*$ && -L /proc/$1/exe && $(readlink "/proc/$1/exe") == "$2" ]]
}
function child_of {
  local p
  p=$(pgrep -P "$1" -x syncthing) || return 1
  same_process "$p" "$2/vendor/syncthing" || return 1
  printf '%s\n' "$p"
}
# Use /proc/uptime rather than the wall clock for elapsed time.
function timestamp {
  local t
  read -r t _ < /proc/uptime
  now=$((10#${t/./}))
}
function sample_process {
  local p=$1 key value stat ticks rss=0 pss=0 private=0 hwm=0
  local -a fields
  stat=$(<"/proc/$p/stat")
  read -r -a fields <<< "${stat##*) }"
  # The first remaining field is #3. Include #14 and #15, never child CPU.
  ticks=$((fields[11] + fields[12]))
  while read -r key value _; do
    case "$key" in
      Rss:) rss=$value ;;
      Pss:) pss=$value ;;
      Private_Clean:|Private_Dirty:|Private_Hugetlb:) private=$((private + value)) ;;
    esac
  done < "/proc/$p/smaps_rollup"
  while read -r key value _; do
    if [[ $key == VmHWM: ]]; then hwm=$value; break; fi
  done < "/proc/$p/status"
  (( rss > 0 && pss > 0 && hwm > 0 )) || return 1
  printf ' %d %d %d %d %d' "$ticks" "$rss" "$pss" "$private" "$hwm"
}
function sample_row {
  local client_stats engine_stats
  client_stats=$(sample_process "$cpid") || return 1
  engine_stats=$(sample_process "$engine") || return 1
  printf '%s %d%s%s\n' "$1" "$now" "$client_stats" "$engine_stats"
}
function report {
  awk -v hz="$hz" -v expected="${1:-0}" '
    function row(phase, i, key, elapsed, count) {
      key=phase SUBSEP i
      elapsed=(t1[phase]-t0[phase])/100
      count=n[phase]
      printf "%s %s seconds=%.2f samples=%d cpuCorePct=%.4f rssMeanMiB=%.2f rssSampleMaxMiB=%.2f pssMeanMiB=%.2f pssSampleMaxMiB=%.2f privateMeanMiB=%.2f",phase,label[i],elapsed,count,
        (last[key]-first[key])*100/(hz*elapsed),rss[key]/(count*1024),maxrss[key]/1024,
        pss[key]/(count*1024),maxpss[key]/1024,priv[key]/(count*1024)
      if (i!=3) printf " processHwmMiB=%.2f",hwm[key]/1024
      printf "\n"
    }
    BEGIN {label[1]="client"; label[2]="syncthing"; label[3]="combined"}
    {
      p=$1
      if (!n[p]++) t0[p]=$2
      t1[p]=$2
      for(i=1;i<=3;i++){
        k=p SUBSEP i
        o=i==1?3:8
        a=i==3?$3+$8:$o
        b=i==3?$4+$9:$(o+1)
        c=i==3?$5+$10:$(o+2)
        d=i==3?$6+$11:$(o+3)
        if(n[p]==1) first[k]=a
        last[k]=a; rss[k]+=b; pss[k]+=c; priv[k]+=d
        if(b>maxrss[k]) maxrss[k]=b
        if(c>maxpss[k]) maxpss[k]=c
        if(i!=3) hwm[k]=$(o+4)
      }
    }
    END {
      if(expected>0){
        if(n["observed"]!=expected || t1["observed"]<=t0["observed"]) exit 1
        for(i=1;i<=3;i++) row("observed",i)
        exit 0
      }
      if(n["idle"]!=3 || n["transfer"]<2) exit 1
      for(i=1;i<=3;i++) row("idle",i)
      for(i=1;i<=3;i++) row("transfer",i)
    }'
}

# The observer returns before any lab setup, traps, log reads or signals.
# Only count our own exact pair. A restarted/exited process invalidates the
# window, even if its PID was reused by another instance in the same directory.
function start_ticks {
  local stat
  local -a fields
  stat=$(<"/proc/$1/stat") || return 1
  read -r -a fields <<< "${stat##*) }"
  printf '%s' "${fields[19]}"
}
function observe {
  local cli seconds cpid= engine pid before after now remaining interval row
  local -a data=()
  [[ $# -ge 1 && $# -le 2 ]] || { echo 'Usage: --observe <client-directory> [10..900 seconds]' >&2; return 2; }
  seconds=${2:-200}
  [[ $seconds =~ ^[1-9][0-9]{1,2}$ && $seconds -le 900 ]] || { echo 'Choose 10 to 900 seconds.' >&2; return 2; }
  cli=$(realpath -e -- "$1" 2>/dev/null) || { echo 'Client directory unavailable.' >&2; return 1; }
  [[ -f $cli/client && -f $cli/vendor/syncthing ]] || { echo 'Expected an unpacked client directory.' >&2; return 1; }
  while read -r pid; do
    if same_process "$pid" "$cli/client"; then
      [[ -z $cpid ]] || { echo 'Ambiguous client processes.' >&2; return 1; }
      cpid=$pid
    fi
  done < <(pgrep -u "$(id -u)" -x client)
  [[ -n $cpid ]] || { echo 'No running client for this account and directory.' >&2; return 1; }
  engine=$(child_of "$cpid" "$cli") || { echo 'Expected one Syncthing child.' >&2; return 1; }
  before="$(start_ticks "$cpid")/$(start_ticks "$engine")"
  [[ $before =~ ^[0-9]+/[0-9]+$ ]] || return 1
  remaining=$seconds
  while :; do
    timestamp
    row=$(sample_row observed) || { echo 'Cannot read process counters.' >&2; return 1; }
    after="$(start_ticks "$cpid")/$(start_ticks "$engine")"
    if [[ $before != "$after" ]] || ! same_process "$cpid" "$cli/client" ||
       ! same_process "$engine" "$cli/vendor/syncthing"; then
      echo 'Process changed during observation. No result.' >&2
      return 1
    fi
    data+=("$row")
    if (( remaining == 0 )); then break; fi
    interval=$((remaining > 10 ? 10 : remaining))
    sleep "$interval"
    remaining=$((remaining - interval))
  done
  printf '%s\n' "${data[@]}" | report "${#data[@]}"
}

[[ $EUID -ne 0 && -r /proc/self/smaps_rollup ]] || { echo 'Use a non-root Linux account with smaps_rollup access.' >&2; exit 1; }
hz=$(getconf CLK_TCK)
if [[ ${1:-} == --observe ]]; then
  shift
  observe "$@"
  exit 0
fi

# The remaining path is the disposable loopback benchmark.
repo=$(cd "$(dirname "$0")/.." && pwd -P)
dir=$(realpath -e "${1:-$repo/build/preview}" 2>/dev/null) || { echo 'Release directory missing.' >&2; exit 1; }
harness=$(realpath -e "${2:-$repo/build/rc3-linux-server}" 2>/dev/null) || { echo 'Test server missing.' >&2; exit 1; }
idle=${3:-200}
[[ $# -le 3 && $idle =~ ^[1-9][0-9]{1,2}$ && $idle -le 900 ]]
[[ $(uname -m) == x86_64 && -f $harness ]]
[[ $(df -B1 --output=avail /tmp | tail -1) -ge 536870912 ]]
version=$(tr -d '\r\n' < "$repo/VERSION")
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$ ]]
pkg="sfa-client-linux-amd64-v$version.tar.gz"
digest=$(awk -v name="$pkg" '$2 == name { print $1 }' "$dir/SHA256SUMS")
[[ $digest =~ ^[0-9a-f]{64}$ ]]
(cd "$dir"; printf '%s  %s\n' "$digest" "$pkg" | sha256sum --check --status -)

lab=$(mktemp -d /tmp/sfa-linux-perf.XXXXXXXX)
cli="$lab/sfa-client-linux-amd64"
srv="$lab/server"
env_cmd=(env -i "HOME=$lab" "TMPDIR=$lab" PATH=/usr/bin:/bin LC_ALL=C)
cpid= spid= engine= receiver=
function stop_owner {
  local owner=$1 exe=$2 child=$3 i
  [[ -n $owner ]] || return 0
  if same_process "$owner" "$exe"; then
    timeout 15 "${env_cmd[@]}" "$exe" stop >/dev/null 2>&1
  fi
  for ((i=0; i<100; i++)); do
    if ! same_process "$owner" "$exe" && ! same_process "$child" "${exe%/*}/vendor/syncthing"; then
      wait "$owner" 2>/dev/null || :
      return 0
    fi
    if (( i == 50 )); then
      if same_process "$owner" "$exe"; then kill -TERM "$owner"; fi
      if same_process "$child" "${exe%/*}/vendor/syncthing"; then kill -TERM "$child"; fi
    fi
    sleep .1
  done
  return 1
}
function cleanup {
  local code=$? stopped=1
  trap - EXIT ERR
  set +e
  stop_owner "$cpid" "$cli/client" "$engine" || stopped=0
  stop_owner "$spid" "$srv/server" "$receiver" || stopped=0
  if [[ $stopped == 1 && $lab =~ ^/tmp/sfa-linux-perf\.[A-Za-z0-9]{8}$ &&
        -O $lab && ! -L $lab && $(realpath -e "$lab") == "$lab" ]]; then
    find "$lab" -xdev -depth -delete || exit 1
    [[ ! -e $lab ]] || exit 1
    echo 'Temporary test processes stopped and samples removed.'
  else
    echo 'Failed to verify shutdown or temporary directory. Test data retained.' >&2
    exit 1
  fi
  exit "$code"
}
trap cleanup EXIT
trap 'printf "Linux benchmark failed at line %d.\n" "$LINENO" >&2' ERR
trap 'exit 130' INT
trap 'exit 143' TERM

function wait_ready {
  local exe=$1 owner=$2 paired=$3 v i
  for ((i=0; i<120; i++)); do
    if v=$("${env_cmd[@]}" "$exe" status --json 2>/dev/null) && [[ $v == *'"engine":"ready"'* &&
          $v == *"\"pid\":$owner,"* && $v == *'"runtime":"foreground"'* &&
          $v == *'"mode":"direct"'* && $v == *"\"address\":\"$addr\""* &&
          $v == *'"cleanup":false'* && ( $paired == 0 || $v == *'"connected":true'* ) ]]; then
      same_process "$owner" "$exe"
      return
    fi
    sleep .5
  done
  echo 'Timed out waiting for loopback test endpoints.' >&2
  return 1
}
function check_pair {
  same_process "$cpid" "$cli/client"
  same_process "$spid" "$srv/server"
  [[ $(child_of "$cpid" "$cli") == "$engine" && $(child_of "$spid" "$srv") == "$receiver" ]]
}

function sample {
  timestamp
  sample_row "$1" >> "$lab/counters"
}

tar -xzf "$dir/$pkg" -C "$lab"
mkdir -p "$srv/vendor"
install -m 700 "$harness" "$srv/server"
install -m 700 "$cli/vendor/syncthing" "$srv/vendor/syncthing"
port=$(shuf -i 32000-59000 -n 1)
[[ -z $(ss -H -ltn "sport = :$port") ]]
addr="127.0.0.1:$port"
"${env_cmd[@]}" "$srv/server" --headless --mode direct --address "$addr" >"$lab/server.log" 2>&1 &
spid=$!
wait_ready "$srv/server" "$spid" 0
server_id=$("${env_cmd[@]}" "$srv/server" id)
"${env_cmd[@]}" "$cli/client" setup --invite "SFA3/$addr/$server_id" >/dev/null
client_id=$("${env_cmd[@]}" "$cli/client" id)
"${env_cmd[@]}" "$srv/server" add "$client_id" sample-site >/dev/null
"${env_cmd[@]}" "$cli/client" --headless >"$lab/client.log" 2>&1 &
cpid=$!
wait_ready "$cli/client" "$cpid" 1
wait_ready "$srv/server" "$spid" 1
engine=$(child_of "$cpid" "$cli")
receiver=$(child_of "$spid" "$srv")
printf 'Linux x64 version=%s hz=%s archiveSHA256=%s\n' "$version" "$hz" "$digest"
for f in "$cli/client" "$cli/vendor/syncthing" "$srv/server"; do
  printf '%sSHA256=%s\n' "${f##*/}" "$(sha256sum < "$f" | cut -d' ' -f1)"
done

# Create real, non-sparse data and a reference digest outside both windows.
dd if=/dev/urandom of="$lab/source.part" bs=1M count=64 iflag=fullblock status=none
reference=$(sha256sum < "$lab/source.part" | cut -d' ' -f1)
echo "Connected on loopback. Settling for 15 seconds, then sampling $idle seconds idle."
sleep 15
check_pair
sample idle
sleep "$((idle/2))"
sample idle
sleep "$((idle-idle/2))"
sample idle
check_pair

echo 'Measuring delivery of 64 MiB through the normal Drop path.'
log="$cli/state/activity.log"
source_file="$cli/Drop/sample.bin"
archive="$srv/Archive/sample-site/sample.bin"
sample transfer
start=$now
queued=0
touch -m "$lab/source.part"
mv -- "$lab/source.part" "$source_file"
while :; do
  sleep .2
  sample transfer
  (( now-start <= 18000 ))
  [[ -f $log ]] || continue
  events=$(<"$log")
  if [[ $queued == 0 && $events == *'"stage":"QUEUED"'* ]]; then queued=$now; fi
  if [[ $events == *'"stage":"KEEP"'* ]]; then break; fi
done
finish=$now
check_pair
[[ $queued -gt 0 && -f $source_file && -f $archive && ! $source_file -ef $archive ]]
[[ $(stat -c %s "$source_file") == 67108864 ]]
[[ $(sha256sum < "$source_file" | cut -d' ' -f1) == "$reference" ]]
[[ $(sha256sum < "$archive" | cut -d' ' -f1) == "$reference" ]]
stages=$(sed -n '/"file":"sample\.bin"/s/.*"stage":"\([A-Z]*\)".*/\1/p' "$log" | paste -sd,)
mapfile -t ids < <(sed -n '/"file":"sample\.bin"/s/.*"id":"\([0-9a-f]*\)".*/\1/p' "$log")
[[ $stages == QUEUED,ACK,KEEP && ${#ids[@]} == 3 && ${ids[0]} =~ ^[0-9a-f]{64}$ &&
   ${ids[0]} == "${ids[1]}" && ${ids[0]} == "${ids[2]}" ]]
report < "$lab/counters"
printf 'bytes=67108864 stages=%s queueMs=%d keepMs=%d sha256=%s\n' \
  "$stages" "$(((queued-start)*10))" "$(((finish-start)*10))" "$reference"
