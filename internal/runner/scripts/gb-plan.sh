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
if ! gb_run "$THEM" --yes --from 6 --to 9 --agreement-digest "$FED_DIGEST"; then
	remint_stale_leaves || gb_die "Phases 6 to 9 stopped. The log names the phase and what to fix."
	gb_run "$THEM" --yes --from 6 --to 9 --agreement-digest "$FED_DIGEST" \
		|| gb_die "Phases 6 to 9 stopped after re-minting. The log names the phase and what to fix."
fi
step "goatbuilder federate plan $THEM"
gb_run plan "$THEM" || gb_die "The plan is blocked: its conflicts and readiness rows are in the log."
h=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["hash"])' "$GBW/plan.json" 2>/dev/null) || h=
[ -n "$h" ] || gb_die "goatbuilder wrote no plan hash."
step "What our core will admit"
# goatbuilder's deploy can't be told to stop at phase 10 (GB-189). Once the
# core admits exactly what's rendered now, phase 10 changes nothing and deploy
# carries on with 11-13. So a peering that is fully deployed under this same
# agreement isn't asked again here: nothing new would be placed.
phases() { python3 -c 'import json,sys; p=json.load(open(sys.argv[1])).get("phases",{}); print(" ".join(n for n in sys.argv[2:] if p.get(n,{}).get("outcome")!="passed"))' "$GBW/state.json" "$@" 2>/dev/null || echo "$*"; }
admitted=$(sed -n 's/^ *Agreement digest: *//p' "$GBW/admission/review.md" 2>/dev/null | head -1) || admitted=
if [ -z "$(phases 10 11 12 13)" ] && [ -n "$admitted" ] && [ "$admitted" = "$FED_DIGEST" ]; then
	show raw_plan_hash "$h"
	summary "plan ${h:0:19}… approved; the core already admits this agreement"
	echo "::note Our core already admits ${FED_NAME:-$THEM} under this agreement. Deploy places nothing new on the core."
	exit 0
fi
rm -rf "$GBW/admission/review.md"
rc=0; gb_run deploy "$THEM" --yes --approve-plan "$h" --review-in-pr || rc=$?
if [ "$rc" -ne 0 ] && place_empty_org_fragment; then
	rc=0; gb_run deploy "$THEM" --yes --approve-plan "$h" --review-in-pr || rc=$?
fi
# Phase 10 was unchanged, or already in place: goatbuilder didn't stop for a
# review and went on with phases 11-13. Only all of them passing is a pass;
# keep what it wrote, and say so.
if ! echo "$GB_OUT" | grep -q "GB-197" && { [ "$rc" -eq 0 ] || echo "$GB_OUT" | grep -qE "^Phase 1[123] · "; }; then
	left=$(phases 10 11 12 13)
	[ -z "$left" ] || gb_die "Our core already had this admission, so goatbuilder went on to deploy, and phase ${left%% *} didn't finish. Open the log, fix what it names, then run Review again."
	git -C "$CFG" fetch -q origin && git -C "$CFG" reset -q --hard origin/main
	tree_to_config
	push_config "Admit $THEM on the core (goatbuilder federate deploy, from Review)"
	# The tree already holds what was just committed: it's still current.
	git -C "$CFG" rev-parse HEAD >"$W/tree.commit"
	show raw_plan_hash "$h"
	summary "plan ${h:0:19}… approved; the core already admitted it, and phases 11-13 have run"
	echo "::note Our core already admitted ${FED_NAME:-$THEM} from an earlier Deploy, so goatbuilder also finished phases 11 to 13. Approve below, then Deploy checks it all again (nothing restarts)."
	exit 0
fi
a=$(echo "$GB_OUT" | grep -oE "approve-admission sha256:[0-9a-f]{64}" | head -1 | awk '{print $2}') || a=
[ -n "$a" ] || a=$(grep -ohE "sha256:[0-9a-f]{64}" "$GBW/admission/review.md" 2>/dev/null | tail -1) || true
[ -n "$a" ] || gb_die "goatbuilder didn't say what our core will admit (exit $rc). Open the log."
show raw_plan_hash "$h"
show raw_admission_digest "$a"
summary "plan ${h:0:19}… approved"
echo "::note Read the plan and the admission, then approve both."
