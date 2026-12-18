#!/usr/bin/env bash
# Phase 14: our half of acceptance. The verdict is read from the evidence:
# `test` exits 1 for anything but PASS, INCOMPLETE included.
. "$FED_SCRIPTS/lib.sh"
STEPS=1
setup_home
use_plan_tree
# Every other peering is checked for leaks too: name their work directories.
others=()
for d in "$FED_STATE"/gb/* "$FED_STATE"/work/*; do
	[ -f "$d/agreement.json" ] && [ "$(basename "$d")" != "$THEM" ] && others+=("$d")
done
# Our responder answers the partner's round-trip probes (from/<them>/<set>/fedcheck/…)
# by staging an ack under our release set; without it their phase 14 can't pass.
# goatbuilder 0.18 starts one on our core in phase 14 and leaves it running. If
# its run says it didn't, the app starts its own (one systemd unit per partner).
own_responder() {
	rt=$TREE/ops/federation/roundtrip/responder.py
	[ -f "$rt" ] || die "The tree has no ops/federation/roundtrip/responder.py."
	set1=$(sed -n 's/^release *= *\[ *"release\/\([^/"]*\)\/\*\*".*/\1/p' "$TREE"/ops/federation/*/federation.toml 2>/dev/null | head -1) || set1=
	set1=${set1:-REL-ALL}
	scp -q "$rt" "$CORE:/tmp/fed-responder-$THEM.py" || die "Couldn't copy the responder to the core."
	ssh_core "set -e
sudo install -D -m 0644 /tmp/fed-responder-$THEM.py /opt/federation/responder.py && rm -f /tmp/fed-responder-$THEM.py
sudo systemctl stop fed-responder-$THEM 2>/dev/null || true
sudo systemctl reset-failed fed-responder-$THEM 2>/dev/null || true
sudo systemd-run --quiet --unit fed-responder-$THEM --collect -p DynamicUser=yes -p Restart=on-failure -p RestartSec=5 \\
  /usr/bin/python3 /opt/federation/responder.py from/$THEM release/$set1
sleep 2
systemctl is-active --quiet fed-responder-$THEM" || die "Our responder for ${FED_NAME:-$THEM} didn't start on the core (unit fed-responder-$THEM). Its journal says why."
	show responder "fed-responder-$THEM running (answers from/$THEM, acks on release/$set1)"
}
# One responder per partner: stop the app's own (and an older nohup one) so
# goatbuilder's is the only one answering.
ssh_core "pid=\$(cat /tmp/responder-$THEM.pid 2>/dev/null || true); [ -n \"\$pid\" ] && sudo kill \"\$pid\" 2>/dev/null || true
sudo systemctl stop fed-responder-$THEM 2>/dev/null || true" || true

step "goatbuilder federate test $THEM: phase 14"
r=$GBW/evidence/acceptance/result.json
rm -f "$r"
FED_EXISTING_WORKS=$(IFS=:; echo "${others[*]:-}") gb_run test "$THEM" --yes || true
[ -f "$r" ] || gb_die "Acceptance didn't write a result. Open the log."
# goatbuilder's responder runs under the name goat-fed-responder.py:from/<them>:<sha>.
if ssh_core "pgrep -f '^goat-fed-responder.py:from/$THEM:' >/dev/null"; then
	show responder "goatbuilder's responder running (answers from/$THEM)"
else
	step "Our round-trip responder for $THEM on the core"; own_responder
fi
# The verdict for this partner only. goatbuilder also re-checks every other
# peering ("existing/<partner>/…"), so one that is down would fail this run
# too. Those rows stay in the log and the evidence but don't decide this step.
read -r verdict pass fail other blocked others_failed warned < <(python3 -c '
import json, sys
r = json.load(open(sys.argv[1])); them = sys.argv[2]
mine, theirs = [], []
for c in r.get("checks", []):
    n = c.get("name", "")
    (theirs if n.startswith("existing/") and n.split("/")[1:2] != [them] else mine).append(c)
v = [c.get("verdict") for c in mine]
# A failed row the check marks severity:warn is recorded as WARN (goatbuilder
# 0.14 and later): a warning, not a failure and not a check still to run.
p, f, w = v.count("PASS"), v.count("FAIL"), v.count("WARN")
o = len(v) - p - f - w
verdict = "FAIL" if f else ("PASS" if p and not o else "INCOMPLETE")
bad = sorted({c["name"].split("/")[1] for c in theirs if c.get("verdict") == "FAIL"})
print(verdict, p, f, o, v.count("BLOCKED"), ",".join(bad) or "-", w)' "$r" "$THEM")
also=
# Checks that need the partner's REST endpoint (FED_THEIRS_REST) are BLOCKED
# on every run without one: say so, so "pass 1, 10 blocked" doesn't read as a fault.
blk=
[ "$blocked" -gt 0 ] && blk=" $blocked of them are BLOCKED because we don't call the partner's REST endpoint (no FED_THEIRS_REST): they stay blocked on every run and need nothing from you."
# The tunnel as the edge sees it: a round trip that fails with no handshake, or
# no bytes in, is the network (a firewall on the path), not the config.
tunnel() {
	local ifc o
	ifc=$(sed -n 's/^peering_wg_interface: *//p' "$TREE/ops/ansible/group_vars/${THEM}_edge/peering-values.yml" 2>/dev/null | tr -d '"' | head -1) || ifc=
	[ -n "$ifc" ] || return 0
	o=$(ssh_edge "sudo -n wg show '$ifc' latest-handshakes; sudo -n wg show '$ifc' transfer" 2>/dev/null) || return 0
	python3 -c '
import sys, time
hs, rx, tx = 0, 0, 0
for l in sys.stdin.read().splitlines():
    w = l.split()
    if len(w) == 2: hs = max(hs, int(w[1]))
    elif len(w) == 3: rx += int(w[1]); tx += int(w[2])
age = "never" if hs == 0 else f"{int(time.time()) - hs}s ago"
print(f"{sys.argv[1]}: last handshake {age}, {rx} bytes in, {tx} bytes out")' "$ifc" <<<"$o"
}
wn=
[ "${warned:-0}" -gt 0 ] && wn=", $warned warning$([ "$warned" -gt 1 ] && echo s)"
[ "${warned:-0}" -gt 0 ] && also=" $warned check$([ "$warned" -gt 1 ] && echo s) only warned: read $([ "$warned" -gt 1 ] && echo them || echo it) in the log."
[ "$others_failed" != "-" ] && also+=" Other peerings failed their re-check (${others_failed//,/, }): see the log; they don't decide this step."
case $verdict in
PASS)
	summary "PASS: $pass checks passed$wn"
	[ -n "$also" ] && echo "::note${also}"
	;;
INCOMPLETE)
	if [ "$blocked" -gt 0 ] && [ "$blocked" -eq "$other" ]; then summary "our half: $pass passed$wn, $blocked blocked (no partner REST)"
	elif [ "$blocked" -gt 0 ]; then summary "our half: $pass passed$wn, $other not run yet ($blocked of them blocked: no partner REST)"
	else summary "our half: $pass passed$wn, $other not run yet"; fi
	echo "::note Our checks for ${FED_NAME:-$THEM} ran: $pass passed, none failed, $other couldn't run yet (they need probes or the partner's half).${blk} Compare with ${FED_NAME:-$THEM}, then confirm.${also}"
	;;
*)
	t=$(tunnel) || t=
	[ -n "$t" ] && show tunnel "$t"
	gb_die "Acceptance for ${FED_NAME:-$THEM}: $fail failed. The table shows which check; the reason is read on the receiving side's router log.${t:+ The tunnel on our edge: $t. No handshake, or no bytes in, means something on the path (a firewall, say) blocks it.}${also}" ;;
esac
