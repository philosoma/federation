#!/usr/bin/env bash
# Phase 6: compose the agreement against the keys confirmed on the call. Stops
# with the digest both operators read aloud.
. "$FED_SCRIPTS/lib.sh"
STEPS=3
: "${FED_THEIR_CA:?Run the exchange step first}"
setup_home
sync_repos
assemble
step "goatbuilder federate $THEM: phase 6"
# Phases 5 and 6 only. Phases 1 and 2 are never skipped, so a run from phase 1
# would redo the edge's Ansible (minutes) for nothing. Phase 5 is cheap: it
# binds their key as the exchange showed it (a partner may have rotated it) and
# places their CA; phase 6 composes and stops with the digest to read aloud.
if [ -n "${FED_THEIR_KEY:-}" ]; then
	rc=0; gb_run "$THEM" --yes --from 5 --to 6 --partner-key "$FED_THEIR_KEY" --partner-ca-fingerprint "$FED_THEIR_CA" || rc=$?
else
	rc=0; gb_run "$THEM" --yes --from 6 --to 6 --confirm || rc=$?
fi
# Only a digest goatbuilder printed for this run counts: an agreement.json left
# by an earlier run may be stale.
d=$(echo "$GB_OUT" | grep -oE "read sha256:[0-9a-f]{64}" | head -1 | sed 's/^read //') || d=
if [ -n "$d" ]; then
	# An agreement can compose and still federate nothing: check what it carries
	# before anyone reads its digest.
	verdict=$(python3 "$FED_SCRIPTS/offers.py" agreement "$GBW/agreement.json" "$US" "$THEM" "${FED_NAME:-$THEM}") || verdict=
	echo "$verdict"
	case $verdict in
	fail*) die "${verdict#fail }" ;;
	esac
	warn=$(echo "$verdict" | sed -n 's/^warn //p' | head -1)
	terms=$(echo "$verdict" | sed -n 's/^ok //p' | head -1)
	[ -n "$terms" ] && show terms "$terms"
	[ -n "$warn" ] && echo "::note $warn"
	show digest "$(groups "${d#sha256:}")"
	show raw_digest "$d"
	exp=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("expires",""))' "$GBW/agreement.json" 2>/dev/null) || exp=
	[ -n "$exp" ] && show expires "$exp"
	summary "agreement ${d:0:19}…${exp:+, ends $exp}"
	exit 0
fi
echo "$GB_OUT" | grep -q "accept-partner-package" && gb_die "${FED_NAME:-$THEM} published a new package since the exchange. Run Exchange again to compare its digest with them, then run Agree."
echo "$GB_OUT" | grep -q "GB-191" && gb_die "Their package doesn't match what was confirmed: their key or CA fingerprint differs from it, or it isn't the package confirmed at the exchange. Check with ${FED_NAME:-$THEM}, then run the exchange step again."
echo "$GB_OUT" | grep -q "GB-193" && gb_die "Their key doesn't verify their package. Check it with ${FED_NAME:-$THEM} and run the exchange step again."
gb_die "goatbuilder stopped without an agreement (exit $rc). The log names the phase and what to fix."
