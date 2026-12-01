#!/usr/bin/env bash
# Phases 10-13: carry out the approved plan.
. "$FED_SCRIPTS/lib.sh"
STEPS=3
: "${FED_PLAN_HASH:?Approve the plan first}"
# The admission approved at Review; without one (the core already admitted
# it), --review-in-pr: goatbuilder finds it in place and goes on, or, if it
# changed, writes it for review and stops (caught below).
adm=(--review-in-pr); [ -n "${FED_ADMISSION_DIGEST:-}" ] && adm=(--approve-admission "$FED_ADMISSION_DIGEST")
setup_home
use_plan_tree
plan_tree_current
step "goatbuilder federate deploy $THEM: phases 10 to 13"
rc=0; gb_run deploy "$THEM" --yes --approve-plan "$FED_PLAN_HASH" "${adm[@]}" || rc=$?
if [ $rc -ne 0 ] && place_empty_org_fragment; then
	rc=0; gb_run deploy "$THEM" --yes --approve-plan "$FED_PLAN_HASH" "${adm[@]}" || rc=$?
fi
if [ $rc -ne 0 ]; then
	echo "$GB_OUT" | grep -qE "GB-18[678]|GB-190|GB-20[012]" && gb_die "Something the plan was made from has changed since you approved it. Run \"Review the plan\" again and approve the new one."
	echo "$GB_OUT" | grep -q "waiting for the admission to be approved" && gb_die "What our core admits has changed since it was approved. Run \"Review the plan\" again: it shows the new admission."
	gb_die "Deploy stopped (exit $rc). Nothing after the failed phase ran; the log names it. It's safe to try again."
fi
# goatbuilder stops with exit 0 at a step a person must do (phase 10 waiting
# for the admission, say). Only phases 10-13 all passed is a deploy.
notdone=$(python3 -c '
import json,sys
p=json.load(open(sys.argv[1])).get("phases",{})
print(" ".join(n for n in ("10","11","12","13") if p.get(n,{}).get("outcome")!="passed"))' "$GBW/state.json" 2>/dev/null) || notdone="10 11 12 13"
if [ -n "$notdone" ]; then
	echo "$GB_OUT" | grep -qE "OPERATOR STEP|GB-19[27]" && gb_die "What our core admits has changed since it was approved (a new agreement, say). Run \"Review the plan\" again: it shows the new admission to approve."
	gb_die "goatbuilder stopped before phase ${notdone%% *} finished. The log says why."
fi
step "Committing what goatbuilder admitted"
git -C "$CFG" fetch -q origin && git -C "$CFG" reset -q --hard origin/main
tree_to_config
push_config "Admit $THEM on the core (goatbuilder federate deploy)"
summary "deployed: core admitted, tunnel open, edge and republisher running"
