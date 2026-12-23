#!/usr/bin/env bash
# Runs check-prerequisites.sh against stand-in commands. It proves what the script reports,
# not that any real machine works. Run as an ordinary user in a disposable environment.
set -u
script=$(cd "$(dirname "$0")/.." && pwd)/check-prerequisites.sh
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/bin" "$work/model"
failures=0

stand_in() { printf '#!/bin/sh\n%s\n' "$2" >"$work/bin/$1"; chmod +x "$work/bin/$1"; }
expect() { # name, pattern, output
  if grep -Eq "$2" <<<"$3"; then echo "ok   $1"; else echo "FAIL $1"; echo "$3"; failures=$((failures + 1)); fi
}
run() { PATH="$work/bin:$PATH" bash "$script" "$@" 2>&1; }

stand_in nvidia-smi 'echo "0, NVIDIA RTX, GPU-1234, 00000000:41:00.0, 580.1, 24576 MiB"'
stand_in systemctl 'case "$*" in *LoadState*) echo loaded;; *ActiveState*) echo inactive;; *) echo 0;; esac'
stand_in curl 'cat >"'"$work"'/curl-stdin"; echo "$*" >>"'"$work"'/curl-args"
for url; do :; done
case $url in
  */models) echo "{\"data\":[{\"id\":\"Qwen-8B\"}]}";;
  */metrics) cat "'"$work"'/metrics";;
esac'
stand_in start-model 'touch "'"$work"'/started"'
chmod 555 "$work/bin/start-model"
printf 'vllm:num_requests_running{m="a"} 0\nvllm:num_requests_waiting{m="a"} 0\n' >"$work/metrics"

all=(--unit model.service --start "$work/bin/start-model" --stop "$work/bin/start-model" --model "$work/model" --endpoint http://127.0.0.1:8000 --model-id Qwen-8B)
out=$(ENGINE_API_KEY=very-secret run "${all[@]}")
expect 'reports the GPU identity' '^ok +gpu .*GPU-1234' "$out"
expect 'a stopped unit is still prepared' '^ok +unit .*inactive' "$out"
expect 'accepts the exact model ID' '^ok +models +Qwen-8B$' "$out"
expect 'finds the idle metrics' '^ok +metrics +vllm' "$out"
if [ -e "$work/started" ]; then echo 'FAIL the wrapper was executed'; failures=$((failures + 1)); fi
if grep -q very-secret <<<"$out" || grep -q very-secret "$work/curl-args"; then echo 'FAIL the key leaked'; failures=$((failures + 1)); fi
expect 'the key still reaches the engine' 'Bearer very-secret' "$(cat "$work/curl-stdin")"

expect 'a different model fails' '^failed +models' "$(run "${all[@]}" --model-id Other)"
echo 'vllm:num_requests_running 0' >"$work/metrics"
expect 'half of the idle metrics is not enough' '^failed +metrics' "$(run "${all[@]}")"
chmod 755 "$work/bin/start-model"
expect 'a wrapper the account can change fails' '^failed +start-wrapper' "$(run "${all[@]}")"
expect 'an absent wrapper fails' '^failed +stop-wrapper' "$(run "${all[@]}" --stop /nowhere)"
out=$(run) && { echo 'FAIL missing prerequisites exited 0'; failures=$((failures + 1)); }
expect 'what was not given is missing, not ok' '^missing +unit' "$out"
run --unit >/dev/null; [ $? = 2 ] || { echo 'FAIL wrong usage must exit 2'; failures=$((failures + 1)); }
exit "$failures"
