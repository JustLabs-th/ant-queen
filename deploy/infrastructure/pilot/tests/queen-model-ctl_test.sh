#!/usr/bin/env bash
# Runs queen-model-ctl against stand-ins for systemctl, nvidia-smi and the cgroup tree. It
# proves the script's own logic, not that any real machine works. Run as root in a disposable
# container: it writes to /etc/queen, /usr/sbin and a temporary directory.
set -u
[ -f /.dockerenv ] || { echo 'run this in a disposable container' >&2; exit 2; }
here=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
failures=0
stand_in() { printf '#!/bin/sh\n%s\n' "$2" >"/usr/sbin/$1"; chmod +x "/usr/sbin/$1"; }
check() { if [ "$2" = "$3" ]; then echo "ok   $1"; else printf 'FAIL %s\n--- want\n%s\n--- got\n%s\n' "$1" "$2" "$3"; failures=$((failures + 1)); fi; }

mkdir -p /etc/queen/models "$work/cg/worker"
echo 'MODEL_REVISION=r7' >/etc/queen/models/coding.env
printf '100\n' >"$work/cg/cgroup.procs"
printf '101\n102\n' >"$work/cg/worker/cgroup.procs"
# /sys is read-only here, so read the control group from a copy of the script that points at $work.
sed "s#/sys/fs/cgroup#$work#g" "$here/queen-model-ctl" >"$work/ctl"
chmod +x "$work/ctl"
for action in start stop status reboot; do ln -s ctl "$work/$action-coding"; done
ln -s ctl "$work/status-other"

stand_in systemctl 'echo "$*" >>'"$work"'/calls
case "$*" in
  *LoadState*) case "$*" in *other*) echo not-found;; *) echo loaded;; esac;;
  *ActiveState*) cat '"$work"'/state;;
  *MainPID*) cat '"$work"'/pid;;
  *ControlGroup*) cat '"$work"'/group;;
esac'
echo active >"$work/state"; echo 100 >"$work/pid"; echo /cg >"$work/group"
stand_in nvidia-smi 'cat '"$work"'/apps'
printf '101, GPU-aaaa\n102, GPU-aaaa\n102, GPU-bbbb\n900, GPU-cccc\n' >"$work/apps"

check 'every process of the unit counts, and others are told apart' \
  $'unit=queen-model@coding.service\nstate=active\npid=100\nrevision=r7\ngpu=GPU-aaaa\ngpu=GPU-bbbb\nother_gpu=GPU-cccc' "$("$work/status-coding")"

echo inactive >"$work/state"; echo 0 >"$work/pid"; : >"$work/group"; printf '102, GPU-aaaa\n' >"$work/apps"
check 'a process left behind by a stopped unit is not hidden' \
  $'unit=queen-model@coding.service\nstate=inactive\npid=0\nrevision=r7\nother_gpu=GPU-aaaa' "$("$work/status-coding")"

: >"$work/apps"
check 'an idle GPU prints no device' \
  $'unit=queen-model@coding.service\nstate=inactive\npid=0\nrevision=r7' "$("$work/status-coding")"

stand_in nvidia-smi 'exit 9'
"$work/status-coding" >/dev/null 2>&1; check 'an unreadable GPU list fails instead of looking free' 2 $?
"$work/status-other" >/dev/null 2>&1; check 'a unit that is not installed fails' 2 $?

: >"$work/calls"
"$work/start-coding"; "$work/stop-coding"
check 'start and stop reach only their unit' $'start queen-model@coding.service\nstop queen-model@coding.service' "$(cat "$work/calls")"
: >"$work/calls"
"$work/start-coding" other.service 2>/dev/null; check 'an argument is refused' 2 $?
"$work/reboot-coding" 2>/dev/null; check 'another action is refused' 2 $?
"$work/ctl" 2>/dev/null; check 'the script itself does nothing without a link' 2 $?
check 'nothing refused reached systemd' '' "$(cat "$work/calls")"
exit "$failures"
