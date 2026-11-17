#!/usr/bin/env bash
# Phases 6-9 with the confirmed digest, then the bounded plan and what our
# core will admit. Changes no host.
. "$FED_SCRIPTS/lib.sh"
STEPS=5
: "${FED_DIGEST:?Confirm the digest first}"
setup_home
sync_repos
step "What $THEM may read on our core: its own prefix and the acceptance keys"
python3 "$FED_SCRIPTS/fedcfg.py" gb-reads --repo "$CFG" --them "$THEM" --us "$US" --site "$FED_SITE" || die "Couldn't write $THEM's reads to the config."
push_config "What $THEM reads on our core: its own prefix (Federation)"
assemble
# Deploy refuses a plan whose host-allocation check was skipped (GB-188).
python3 "$FED_SCRIPTS/fedcfg.py" gb-links --repo "$CFG" --them "$THEM" --gb "$FED_STATE/gb" || die "Couldn't write the other peerings' link subnets for goatbuilder."
step "goatbuilder federate $THEM: phases 6 to 9"
# From phase 6: phases 1 and 2 are never skipped, so starting at 1 would redo
# the edge's Ansible (minutes) for nothing. Phase 6 takes the confirmed digest.
gb_run "$THEM" --yes --from 6 --to 9 --agreement-digest "$FED_DIGEST" \
	|| gb_die "Phases 6 to 9 stopped. The log names the phase and what to fix."
step "goatbuilder federate plan $THEM"
gb_run plan "$THEM" || gb_die "The plan is blocked: its conflicts and readiness rows are in the log."
h=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["hash"])' "$GBW/plan.json" 2>/dev/null) || h=
[ -n "$h" ] || gb_die "goatbuilder wrote no plan hash."
step "What our core will admit"
rm -rf "$GBW/admission/review.md"
# goatbuilder's deploy can't be told to stop at phase 10 (GB-189), and once
# phase 10 has passed it skips an unchanged phase 10 and goes on to 11-13 on
# the edge. So a peering whose admission already passed doesn't ask here: Deploy
# shows a changed admission and stops for it.
p10=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("phases",{}).get("10",{}).get("outcome",""))' "$GBW/state.json" 2>/dev/null) || p10=
if [ "$p10" = passed ]; then
	show raw_plan_hash "$h"
	summary "plan ${h:0:19}… approved; the core already admits this peering"
	echo "::note Our core already admits ${FED_NAME:-$THEM}. Deploy checks the admission again and stops if it has changed."
	exit 0
fi
rc=0; gb_run deploy "$THEM" --yes --approve-plan "$h" --review-in-pr || rc=$?
if echo "$GB_OUT" | grep -q "phase 10 unchanged since it passed"; then
	show raw_plan_hash "$h"
	summary "plan ${h:0:19}… already admitted"
	echo "::note The core already admits exactly this. Nothing to approve; Deploy has nothing new to place on the core."
	exit 0
fi
a=$(echo "$GB_OUT" | grep -oE "approve-admission sha256:[0-9a-f]{64}" | head -1 | awk '{print $2}') || a=
[ -n "$a" ] || a=$(grep -ohE "sha256:[0-9a-f]{64}" "$GBW/admission/review.md" 2>/dev/null | tail -1) || true
[ -n "$a" ] || gb_die "goatbuilder didn't say what our core will admit (exit $rc). Open the log."
show raw_plan_hash "$h"
show raw_admission_digest "$a"
summary "plan ${h:0:19}… approved"
echo "::note Read the plan and the admission, then approve both."
