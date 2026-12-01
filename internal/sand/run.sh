# run.sh runs an agent on the box as a systemd --user unit. The Mac sends it on stdin with every
# call (`sh -s -- <verb> ...`), so the box has nothing installed and nothing to go stale.
#
#   start <unit> <checkout> <run dir> <lock> <ticket> <argv...>   start the run, return at once
#                                                        (ticket is a Jira key, or - for none)
#   follow <unit> <run dir>                              print the log until the run ends
#
# Exit codes are the contract with the Mac (agent.go): 111 lock taken, 112 no checkout, 113 no
# flock, 114 no harness, 115 no systemd user manager. follow exits with the harness's own status,
# or 120 stopped, 121 lost, 122 killed by a signal, 123 still running when the watching stopped.
set -u
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
PATH="$HOME/.local/bin:$HOME/bin:$HOME/go/bin:$PATH"
verb=$1
shift

case $verb in
start)
	unit=$1 dir=$2 run=$3 lock=$4 ticket=$5
	shift 5
	command -v flock >/dev/null 2>&1 || { echo "sand: no flock on $(hostname); install util-linux" >&2; exit 113; }
	command -v systemd-run >/dev/null 2>&1 || { echo "sand: no systemd-run on $(hostname)" >&2; exit 115; }
	command -v "$1" >/dev/null 2>&1 || { echo "sand: $1 is not on PATH over ssh on $(hostname) (PATH=$PATH)" >&2; exit 114; }
	cd "$dir" 2>/dev/null || { echo "sand: no checkout at $dir on $(hostname)" >&2; exit 112; }
	mkdir -p "$run" "$(dirname "$lock")"
	# Asked here so a taken lock is an answer now, not a run that ends at once. The unit takes
	# it again for real, and loses a race the same way.
	flock -n "$lock" true || exit 111
	: >>"$run/log"
	# end.sh is written per run because ExecStopPost runs after this ssh is gone.
	cat >"$run/end.sh" <<'END'
r=$1
case $EXIT_CODE:$EXIT_STATUS in
exited:0) o=finished c=0 ;;
exited:*) o=failed c=$EXIT_STATUS ;;
killed:TERM) if [ "$SERVICE_RESULT" = success ]; then o=stopped; else o=failed; fi; c=-1 ;;
*) o=failed c=-1 ;;
esac
printf -- '---\noutcome: %s\nexit_code: %s\nended_at: %s\nevidence: "result=%s code=%s status=%s"\n---\n' \
	"$o" "$c" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$SERVICE_RESULT" "$EXIT_CODE" "$EXIT_STATUS" >"$r/end.md.new"
mv "$r/end.md.new" "$r/end.md"
# Every run ending is the event the next step waits on, so the box's sand dispatches now: help
# requests and audits move without a clock or the Mac (ADR 0002). Its own unit, so this hook
# returns at once. <base>/<owner>/<repo>/runs/<id> is where this run lives.
b=$(cd "$r/../../../.." && pwd)
# The Mac hears of it as a run.ended event (ADR 0003); `box events` checks it before sending.
n=$(date +%s%N)
mkdir -p "$b/events"
printf '{"v":1,"id":"%s","type":"run.ended","repo":"%s/%s","run":"%s"}\n' "$n" \
	"$(basename "$(dirname "$(dirname "$(dirname "$r")")")")" "$(basename "$(dirname "$(dirname "$r")")")" "$(basename "$r")" \
	>"$b/events/.$n.tmp" && mv "$b/events/.$n.tmp" "$b/events/$n.json"
if [ -x "$HOME/.sand/bin/sand" ]; then
	systemd-run --user --quiet --collect --unit="sand-dispatch-$(date +%s%N)" \
		-- "$HOME/.sand/bin/sand" box dispatch --remote-dir "$b" >/dev/null 2>&1 || true
fi
END
	systemctl --user show-environment >/dev/null 2>&1 || { echo "sand: no systemd user manager on $(hostname); loginctl enable-linger $(id -un)" >&2; exit 115; }
	# The ticket is a property of the unit, which only systemd holds: run.md is the agent's to
	# rewrite, and the run board finds an assignment's runs to stop them on a withdrawal.
	# A Jira key, or a bare number for a one-off task.
	case $ticket in
	-) ;;
	*[!0-9]*) case $ticket in *[!A-Z0-9-]* | [!A-Z]* | *[!0-9]) echo "sand: $ticket is not a ticket key" >&2; exit 2 ;; esac ;;
	esac
	props=
	[ "$ticket" != - ] && props="Environment=SAND_TICKET=$ticket"
	exec systemd-run --user --quiet --collect --unit="$unit" \
		--description="sand $unit${props:+ ($ticket)}" \
		${props:+-p "$props"} \
		-p WorkingDirectory="$dir" \
		-p StandardOutput=append:"$run/log" -p StandardError=append:"$run/log" \
		-p "ExecStopPost=/bin/sh \"$run/end.sh\" \"$run\"" \
		--setenv=PATH="$PATH" \
		-- flock -n -E 111 "$lock" "$@"
	;;
follow)
	unit=$1 run=$2
	state() { systemctl --user show -p ActiveState --value "$unit" 2>/dev/null; }
	# The waiter lives until the run's end is recorded or systemd says the unit is gone, and tail
	# follows it rather than the agent: an agent's last lines land just before it exits, and a
	# tail that stopped at that exit could miss them. ExecStopPost writes end.md after the exit.
	(
		unknown=0
		while [ ! -e "$run/end.md" ]; do
			case $(state) in
			inactive | failed) break ;;
			"") unknown=$((unknown + 1)); [ $unknown -gt 25 ] && break ;;
			esac
			sleep 0.2
		done
	) &
	waiter=$!
	tail -n +1 -s 0.2 -f --pid=$waiter "$run/log"
	# Tail also stops when the Mac goes away: the ssh closes, and tail's next write fails. The
	# agent goes on, so nothing is recorded unless systemd says the unit is gone.
	if [ ! -e "$run/end.md" ]; then
		kill $waiter 2>/dev/null
		case $(state) in
		inactive | failed) ;;
		*) exit 123 ;;
		esac
		i=0
		while [ ! -e "$run/end.md" ] && [ $i -lt 10 ]; do sleep 0.2; i=$((i + 1)); done
	fi
	if [ ! -e "$run/end.md" ]; then
		printf -- '---\noutcome: lost\nexit_code: -1\nended_at: %s\nevidence: "unit gone with no end recorded"\n---\n' \
			"$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$run/end.md"
	fi
	o=$(sed -n 's/^outcome: //p' "$run/end.md")
	c=$(sed -n 's/^exit_code: //p' "$run/end.md")
	case $o in
	finished) exit 0 ;;
	stopped) exit 120 ;;
	lost) exit 121 ;;
	esac
	[ "$c" -ge 0 ] 2>/dev/null && exit "$c"
	exit 122
	;;
*)
	echo "sand: unknown run verb $verb" >&2
	exit 2
	;;
esac
