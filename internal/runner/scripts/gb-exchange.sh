#!/usr/bin/env bash
# Phases 1-5: check, measure, sign, exchange through the directory. Stops at
# phase 5 with the codes both operators read aloud.
. "$FED_SCRIPTS/lib.sh"
STEPS=3
setup_home
sync_repos
assemble
# The directory, for the operator to look at: their entry, and any problem with it.
show directory "$FED_DIRECTORY_URL/"
show directory_entry "$FED_DIRECTORY_URL/v1/parties/$THEM"
step "goatbuilder federate $THEM: phases 1 to 5"
# A partner that published only one shared package (a pointer) gets it held
# back until it's confirmed on the call. The last run showed its digest; running
# Exchange again after the call places it.
pointer=()
[ -s "$W/pointer.digest" ] && pointer=(--place-pointer-package "$(cat "$W/pointer.digest")")
rc=0; gb_run "$THEM" --yes --confirm "${pointer[@]}" || rc=$?
rm -f "$W/pointer.digest"
if pd=$(echo "$GB_OUT" | grep -oE "then pass --place-pointer-package sha256:[0-9a-f]{64}" | head -1 | awk '{print $NF}') && [ -n "$pd" ]; then
	echo "$pd" >"$W/pointer.digest"
	show their_package "$(groups "${pd#sha256:}")"
	waiting "${FED_NAME:-$THEM} published one package for every partner, not one for us. On the call, read this package digest with them. If it matches theirs, run Exchange again: it takes that package."
fi
# goatbuilder keeps the partner package it first took and only warns when the
# directory serves a different one. Take the new one: their key and CA are
# checked again below, and the agreement is composed again at the next step.
if echo "$GB_OUT" | grep -q "theirs.canonical.json differs from the package"; then
	echo "${FED_NAME:-$THEM} published a new package: taking it. The agreement is composed again at the next step."
	ts=$(date -u +%Y%m%dT%H%M%S)
	mv "$GBW/theirs.canonical.json" "$GBW/theirs.canonical.json.replaced-$ts"
	[ -f "$GBW/agreement.json" ] && mv "$GBW/agreement.json" "$GBW/agreement.json.replaced-$ts"
	# Their key and CA may have changed with it: unbind them, so the new ones are
	# shown and read back on the call.
	for f in theirs-ca.pem theirs.spiffe-bundle; do [ -f "$GBW/$f" ] && mv "$GBW/$f" "$GBW/$f.replaced-$ts"; done
	[ -f "$GBW/keys.txt" ] && sed -i "/^$THEM=/d" "$GBW/keys.txt"
	rc=0; gb_run "$THEM" --yes --confirm || rc=$?
	echo "::note ${FED_NAME:-$THEM} published a new package since the last exchange. Check their key again, then run Agree again: the digest has changed."
fi
# Phase 2 may have made this peering's carrier keys: keep them in the config.
save_carrier_keys
git -C "$CFG" add -A && git -C "$CFG" diff --cached --quiet || push_config "Carrier public keys for the $THEM peering"
# goatbuilder prints our two codes already grouped for the read-back.
pick() { echo "$GB_OUT" | sed -n "s/.*$1//p" | head -1 | sed -E 's/^[0-9]+ groups: //; s/[[:space:]]*$//'; }
our_key=$(pick 'our verifying key, to read aloud: ')
our_ca=$(pick 'our CA fingerprint, to read aloud: ')
[ -n "$our_key" ] && show our_key "$our_key"
[ -n "$our_ca" ] && show our_ca "$our_ca"
if echo "$GB_OUT" | grep -q "GB-192"; then
	their_ca=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["identity"]["ca_fingerprint"])' "$GBW/theirs.canonical.json" 2>/dev/null) || their_ca=
	[ -n "$their_ca" ] || waiting "Our package is published. ${FED_NAME:-$THEM}'s isn't on the directory yet: ask them to run their exchange, then run this again."
	[ -n "$our_key" ] && [ -n "$our_ca" ] || gb_die "goatbuilder stopped for the read-back but didn't print our codes. Open the log."
	# A package that lacks its transport or data offer composes into an agreement
	# that federates nothing: say so now, while they're on the call.
	lacks=$(python3 "$FED_SCRIPTS/offers.py" package "$GBW/theirs.canonical.json" "${FED_NAME:-$THEM}" | tr '\n' ' ') || lacks=
	[ -n "$lacks" ] && echo "::note Their package is incomplete. $lacks Ask them to declare [transport] and [data] in their federation.toml and run their exchange again, then run this again."
	# Their key as the directory has it, to compare while they read it out.
	their_key=$(pick 'their verifying key[^:]*: ')
	[ -n "$their_key" ] && show their_key "$their_key" && show raw_their_key "$(echo "$their_key" | tr -d ' ')"
	show their_ca "$(groups "${their_ca#sha256:}")"
	show raw_their_ca "$their_ca"
	if echo "$GB_OUT" | grep -qE '^ +FAIL '; then echo "::note The compatibility report has a FAIL row: read it in the log before you confirm anything."; fi
	summary "packages exchanged; codes confirmed on the call"
	exit 0
fi
if echo "$GB_OUT" | grep -qE "no entry for|HTTP 404"; then waiting "Our package is published. ${FED_NAME:-$THEM}'s isn't on the directory yet: ask them to run their exchange, then run this again."; fi
gb_die "goatbuilder stopped before the exchange finished (exit $rc). The log names the phase and what to fix."
