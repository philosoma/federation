#!/usr/bin/env bash
# Phase 14: our half of acceptance. The verdict is read from the evidence:
# `test` exits 1 for anything but PASS, INCOMPLETE included.
. "$FED_SCRIPTS/lib.sh"
STEPS=3
setup_home
use_plan_tree
# Every other peering is checked for leaks too: name their work directories.
others=()
for d in "$FED_STATE"/gb/* "$FED_STATE"/work/*; do
	[ -f "$d/agreement.json" ] && [ "$(basename "$d")" != "$THEM" ] && others+=("$d")
done
# Our responder answers the partner's round-trip probes (from/<them>/<set>/fedcheck/…)
# by staging an ack under our release set; without it their phase 14 can't pass.
# One systemd unit per partner on the core: it replaces any earlier one, survives
# this session, and keeps running after the test, since the partner usually runs
# theirs after ours.
step "Our round-trip responder for $THEM on the core"
rt=$TREE/ops/federation/roundtrip/responder.py
[ -f "$rt" ] || die "The tree has no ops/federation/roundtrip/responder.py."
set1=$(sed -n 's/^release *= *\[ *"release\/\([^/"]*\)\/\*\*".*/\1/p' "$TREE"/ops/federation/*/federation.toml 2>/dev/null | head -1) || set1=
set1=${set1:-REL-ALL}
scp -q "$rt" "$CORE:/tmp/fed-responder-$THEM.py" || die "Couldn't copy the responder to the core."
ssh_core "set -e
sudo install -D -m 0644 /tmp/fed-responder-$THEM.py /opt/federation/responder.py && rm -f /tmp/fed-responder-$THEM.py
# An older nohup responder for this partner, from before the unit.
pid=\$(cat /tmp/responder-$THEM.pid 2>/dev/null || true); [ -n \"\$pid\" ] && sudo kill \"\$pid\" 2>/dev/null || true
sudo systemctl stop fed-responder-$THEM 2>/dev/null || true
sudo systemctl reset-failed fed-responder-$THEM 2>/dev/null || true
sudo systemd-run --quiet --unit fed-responder-$THEM --collect -p DynamicUser=yes -p Restart=on-failure -p RestartSec=5 \\
  /usr/bin/python3 /opt/federation/responder.py from/$THEM release/$set1
sleep 2
systemctl is-active --quiet fed-responder-$THEM" || die "Our responder for ${FED_NAME:-$THEM} didn't start on the core (unit fed-responder-$THEM). Its journal says why."
echo "responder running: fed-responder-$THEM answers from/$THEM with release/$set1"
show responder "fed-responder-$THEM running (answers from/$THEM, acks on release/$set1)"

step "goatbuilder federate test $THEM: phase 14"
r=$GBW/evidence/acceptance/result.json
rm -f "$r"
FED_EXISTING_WORKS=$(IFS=:; echo "${others[*]:-}") gb_run test "$THEM" --yes || true
[ -f "$r" ] || gb_die "Acceptance didn't write a result. Open the log."
# The verdict for this partner only. goatbuilder also re-checks every other
# peering ("existing/<partner>/…"), so one that is down would fail this run
# too. Those rows stay in the log and the evidence but don't decide this step.
read -r verdict pass fail other others_failed < <(python3 -c '
import json, sys
r = json.load(open(sys.argv[1])); them = sys.argv[2]
mine, theirs = [], []
for c in r.get("checks", []):
    n = c.get("name", "")
    (theirs if n.startswith("existing/") and n.split("/")[1:2] != [them] else mine).append(c)
v = [c.get("verdict") for c in mine]
p, f = v.count("PASS"), v.count("FAIL")
o = len(v) - p - f
verdict = "FAIL" if f else ("PASS" if p and not o else "INCOMPLETE")
bad = sorted({c["name"].split("/")[1] for c in theirs if c.get("verdict") == "FAIL"})
print(verdict, p, f, o, ",".join(bad) or "-")' "$r" "$THEM")
also=
[ "$others_failed" != "-" ] && also=" Other peerings failed their re-check (${others_failed//,/, }): see the log; they don't decide this step."
case $verdict in
PASS)
	summary "PASS: $pass checks passed"
	[ -n "$also" ] && echo "::note${also}"
	;;
INCOMPLETE)
	summary "our half: $pass passed, $other not run yet"
	echo "::note Our checks for ${FED_NAME:-$THEM} ran: $pass passed, none failed, $other couldn't run yet (they need probes or the partner's half). Compare with ${FED_NAME:-$THEM}, then confirm.${also}"
	;;
*) gb_die "Acceptance for ${FED_NAME:-$THEM}: $fail failed. The table shows which check; the reason is read on the receiving side's router log.${also}" ;;
esac
