# Sourced on the deployment gateway over SSH. Input names are set by the Go adapter.
set -eo pipefail
umask 077
source "$RR_ENV" >/dev/null
set -u
export PATH="$JAVA_HOME/bin:$PATH" LC_ALL=en_US.utf8
export RR_DRIVER_HOST=${RR_DRIVER_HOST:-$(awk '{print $3}' <<<"$SSH_CONNECTION")}
[[ $job =~ ^g_[a-f0-9]{32}$ && $attempt =~ ^a_[a-f0-9]{32}$ ]]
base="$HOME/.readyrec-studio-graphs"
mkdir -p "$base"
[[ ! -L $base && -O $base && $(stat -c '%a' "$base") == 700 ]]
cd "$base"
dir="$job/$attempt"
if [[ $mode == submit ]]; then
    temp=$(mktemp -d "$base/staging.XXXXXXXX")
    trap 'if [[ -d $temp && ! -L $temp ]]; then rm -rf -- "$temp"; fi' EXIT
    unpack "$temp"
    mkdir -p "$job"
    [[ ! -L $job && -O $job && $(stat -c '%a' "$job") == 700 ]]
    (
        flock -x 9
        if [[ ! -e $dir ]]; then
            mv "$temp" "$dir"
            cd "$dir"
            nohup bash worker.sh "$job" "$attempt" "$phase" "$executors" "$cores" "$memory" "$budget" "$code" \
                </dev/null >gateway.log 2>&1 9>&- &
            echo $! > launcher
        fi
    ) 9>"$job/launch.lock"
fi
if [[ ! -e $dir ]]; then echo MISSING; exit 0; fi
if [[ ! -s "$dir/launcher" ]]; then echo UNKNOWN; exit 0; fi
cd "$dir"
if [[ $mode == cancel && $phase != deliver && ! -f done ]]; then
    touch cancel
fi
if [[ -s app ]]; then printf 'APP '; cat app; fi
if [[ -f done ]]; then
    printf 'RESULT '
    cat result.json
    echo
elif [[ -s failed ]]; then
    status=$(cat failed)
    if [[ $status == unknown && -s app && $phase != deliver ]]; then
        # Cancellation/timeout interrupted YARN status reporting. Only release
        # the local slot after a matching terminal report, never by elapsed time.
        id=$(cat app)
        [[ $id =~ ^application_[0-9]+_[0-9]+$ ]] || exit 1
        report=$("$HADOOP_HOME/bin/yarn" application -status "$id" 2>/dev/null || true)
        if grep -Eq "Application-Id[[:space:]]*:[[:space:]]*$id[[:space:]]*$" <<<"$report" &&
           grep -Eq '^[[:space:]]*State[[:space:]]*:[[:space:]]*(KILLED|FINISHED|FAILED)[[:space:]]*$' <<<"$report"; then
            if [[ -f cancel ]]; then status=cancelled; else status=timeout; fi
        fi
    fi
    printf 'STOP %s\n' "$status"
elif ! kill -0 "$(cat launcher)" 2>/dev/null; then
    echo UNKNOWN
else
    echo RUNNING
    if [[ -s step ]]; then
        printf 'STEP %s\n' "$(cat step)"
    fi
    if [[ -s bridge && ! -f torch-done.json && ! -f torch-failed ]]; then printf 'BRIDGE %s\n' "$(cat bridge)"; fi
    if [[ -f progress.json ]]; then printf 'PROGRESS '; cat progress.json; echo; fi
fi
