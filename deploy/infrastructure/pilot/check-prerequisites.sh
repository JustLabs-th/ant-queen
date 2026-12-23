#!/usr/bin/env bash
# Reports whether a Linux GPU machine is prepared for a managed model service.
# It only reads: nothing is started, stopped, installed, written or sent elsewhere.
# Run it on the machine, as the account the infrastructure controller uses.
set -u
export LC_ALL=C

usage() {
  cat <<'USAGE'
Usage: check-prerequisites.sh [options]
  --unit NAME         systemd unit that runs the model service
  --start PATH        start wrapper named in the controller configuration
  --stop PATH         stop wrapper named in the controller configuration
  --model PATH        model file or directory
  --endpoint ORIGIN   engine origin without /v1, for example http://127.0.0.1:8000
  --model-id ID       exact model ID the engine must report
Leave out what the site does not have yet: that line is reported as "missing".
Set ENGINE_API_KEY when the engine needs a key. It is never printed.
Exit status: 0 when every line is "ok", 1 otherwise, 2 for wrong usage.
USAGE
}

unit='' start='' stop='' model='' endpoint='' model_id=''
while [ $# -gt 0 ]; do
  case $1 in
    -h | --help) usage; exit 0 ;;
    --unit | --start | --stop | --model | --endpoint | --model-id)
      [ $# -ge 2 ] || { usage >&2; exit 2; }
      name=${1#--}
      printf -v "${name//-/_}" '%s' "$2"
      shift 2
      ;;
    *) usage >&2; exit 2 ;;
  esac
done
case $endpoint in
  '' | http://* | https://*) endpoint=${endpoint%/} ;;
  *) echo 'endpoint must start with http:// or https://' >&2; exit 2 ;;
esac

incomplete=0
report() { # status, check, detail
  [ "$1" = ok ] || incomplete=1
  printf '%-8s %-14s %s\n' "$1" "$2" "$3"
}

check_host() {
  report ok host "$(uname -s) $(uname -r) $(uname -m)"
  local key=/etc/ssh/ssh_host_ed25519_key.pub
  if [ -r "$key" ] && command -v ssh-keygen >/dev/null; then
    report ok host-key "$(ssh-keygen -lf "$key" -E sha256 | awk '{print $2}')"
  else
    report missing host-key "no readable Ed25519 host key; the controller pins this key type"
  fi
}

check_gpu() {
  if ! command -v nvidia-smi >/dev/null; then
    report missing gpu "nvidia-smi is not installed or not on PATH for this account"
    return
  fi
  local rows
  if ! rows=$(nvidia-smi --query-gpu=index,name,uuid,pci.bus_id,driver_version,memory.total --format=csv,noheader 2>/dev/null) || [ -z "$rows" ]; then
    report failed gpu "nvidia-smi returned no GPU"
    return
  fi
  while IFS= read -r row; do report ok gpu "$row"; done <<<"$rows"
}

check_unit() {
  if [ -z "$unit" ]; then report missing unit "no unit given"; return; fi
  if ! command -v systemctl >/dev/null; then report missing unit "systemctl is not available"; return; fi
  local load active pid
  load=$(systemctl show "$unit" --property=LoadState --value 2>/dev/null)
  active=$(systemctl show "$unit" --property=ActiveState --value 2>/dev/null)
  pid=$(systemctl show "$unit" --property=MainPID --value 2>/dev/null)
  if [ "$load" != loaded ]; then report missing unit "$unit is ${load:-unknown}"; return; fi
  report ok unit "$unit is ${active:-unknown}, main process ${pid:-unknown}"
}

check_wrapper() { # label, path
  if [ -z "$2" ]; then report missing "$1" "no wrapper given"; return; fi
  if [ ! -x "$2" ]; then report failed "$1" "$2 is absent or not executable by $(id -un)"; return; fi
  if [ -w "$2" ]; then report failed "$1" "$2 can be changed by $(id -un); only the operator should own it"; return; fi
  report ok "$1" "$2"
}

check_model() {
  if [ -z "$model" ]; then report missing model-files "no path given"; return; fi
  if [ ! -r "$model" ]; then report failed model-files "$model cannot be read by $(id -un)"; return; fi
  report ok model-files "$model, $(df -Ph "$model" | awk 'NR==2 {print $4}') free on its disk"
}

# The key goes in through stdin, so it does not show in the process list.
fetch() {
  local header=''
  [ -z "${ENGINE_API_KEY:-}" ] || header="header = \"Authorization: Bearer $ENGINE_API_KEY\""
  curl --silent --show-error --fail --max-time 5 --config - "$endpoint$1" <<<"$header" 2>/dev/null
}

check_endpoint() {
  if [ -z "$endpoint" ]; then report missing endpoint "no origin given"; return; fi
  if ! command -v curl >/dev/null; then report missing endpoint "curl is not installed"; return; fi
  if fetch /health >/dev/null; then report ok health "$endpoint/health"; else report failed health "$endpoint/health did not answer"; fi

  local models metrics
  if ! models=$(fetch /v1/models); then
    report failed models "$endpoint/v1/models did not answer"
  elif [ -z "$model_id" ]; then
    report missing models "answered, but no --model-id was given to compare"
  elif grep -Fq "\"$model_id\"" <<<"$models"; then
    report ok models "$model_id"
  else
    report failed models "the engine does not report $model_id"
  fi

  # The names internal/infrastructure/engines/registry.go reads to decide that an engine is idle.
  # Kept by hand in step with it.
  metrics=$(fetch /metrics) || metrics=''
  local pair
  for pair in 'vllm:num_requests_running vllm:num_requests_waiting' \
    'tensorfold:requests_running tensorfold:requests_waiting' \
    'sglang:num_running_reqs sglang:num_queue_reqs' \
    'llamacpp:requests_processing llamacpp:requests_deferred'; do
    if grep -q "^${pair% *}[{ ]" <<<"$metrics" && grep -q "^${pair#* }[{ ]" <<<"$metrics"; then
      report ok metrics "$pair"
      return
    fi
  done
  report failed metrics "running and waiting requests are not both reported, so Queen could never stop it"
}

check_host
check_gpu
check_unit
check_wrapper start-wrapper "$start"
check_wrapper stop-wrapper "$stop"
check_model
check_endpoint
exit "$incomplete"
