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
# A new package from them, signed by the key already bound (goatbuilder 0.9 and
# later): phase 5 holds it back until its digest is compared on the call. The
# last run showed that digest; running Exchange again places it. Stop at
# phase 5: with their keys unchanged goatbuilder would otherwise go on to 6.
accept=()
[ -s "$W/partner-package.digest" ] && accept=(--accept-partner-package "$(cat "$W/partner-package.digest")" --to 5)
# A new package under a NEW signing key (goatbuilder 0.11.1 and later): phase 5
# binds the new key only with both values read on the call. The last run showed
# them; running Exchange again binds them.
if [ -s "$W/rekey.digest" ] && [ -s "$W/rekey.key" ]; then
	accept=(--partner-key "$(cat "$W/rekey.key")" --accept-partner-package "$(cat "$W/rekey.digest")" --to 5)
fi
rc=0; gb_run "$THEM" --yes --confirm "${pointer[@]}" "${accept[@]}" || rc=$?
rm -f "$W/pointer.digest" "$W/partner-package.digest" "$W/rekey.digest" "$W/rekey.key"
if pd=$(echo "$GB_OUT" | grep -oE "then pass --place-pointer-package sha256:[0-9a-f]{64}" | head -1 | awk '{print $NF}') && [ -n "$pd" ]; then
	echo "$pd" >"$W/pointer.digest"
	show their_package "$(groups "${pd#sha256:}")"
	waiting "${FED_NAME:-$THEM} published one package for every partner, not one for us. On the call, read this package digest with them. If it matches theirs, run Exchange again: it takes that package."
fi
# They published a new package since the last exchange. goatbuilder keeps the
# one it has until a person compares the new one's digest on the call.
if nd=$(echo "$GB_OUT" | grep -oE "then pass --accept-partner-package (sha256:)?[0-9a-f]{64}" | head -1 | awk '{print $NF}') && [ -n "$nd" ]; then
	echo "$nd" >"$W/partner-package.digest"
	show their_new_package "$(groups "${nd#sha256:}")"
	changed=$(echo "$GB_OUT" | sed -n 's/^ *changed: *//p' | head -1)
	[ -n "$changed" ] && show what_changed "$changed"
	waiting "${FED_NAME:-$THEM} published a new package. On the call, read this package digest with them. If it matches theirs, run Exchange again: it takes the new package, and Agree must then be run again."
fi
# They changed the key that signs their package. goatbuilder saved the package
# and the key it is signed by, and places nothing until both are read on the call.
if rd=$(echo "$GB_OUT" | grep -oE -- "--partner-key <their new key> --accept-partner-package (sha256:)?[0-9a-f]{64}" | head -1 | awk '{print $NF}') && [ -n "$rd" ]; then
	rk=$(tr -d '[:space:]' <"$GBW/theirs.rekey.json.key" 2>/dev/null) || rk=
	[ -n "$rk" ] || gb_die "${FED_NAME:-$THEM} signed a new package with a new key, but goatbuilder saved no key beside it. Open the log."
	echo "$rd" >"$W/rekey.digest"; echo "$rk" >"$W/rekey.key"
	show their_new_key "$(groups "$rk")"
	show their_new_package "$(groups "${rd#sha256:}")"
	changed=$(echo "$GB_OUT" | sed -n 's/^ *changed: *//p' | head -1)
	[ -n "$changed" ] && show what_changed "$changed"
	waiting "${FED_NAME:-$THEM} changed their signing key. On the call, read their new key and this package digest with them. If both match, run Exchange again: it binds the new key, and Agree must then be run again."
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
# Their new package was taken and their key and CA are the ones already
# confirmed: show them again for the tick, and run Agree again.
if [ ${#accept[@]} -gt 0 ] && [ "$rc" -eq 0 ]; then
	their_ca=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["identity"]["ca_fingerprint"])' "$GBW/theirs.canonical.json" 2>/dev/null) || their_ca=
	# The keyring names them by the sovereign id in their package, which may
	# differ from this peering's name.
	their_id=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["sovereign_id"])' "$GBW/theirs.canonical.json" 2>/dev/null) || their_id=
	their_key=
	[ -n "$their_id" ] && their_key=$(sed -n "s/^$their_id=//p" "$GBW/keys.txt" 2>/dev/null | tail -1)
	[ -n "$their_ca" ] && [ -n "$their_key" ] || gb_die "goatbuilder took their new package but their key or CA can't be read back. Open the log."
	show their_key "$(groups "$their_key")" && show raw_their_key "$their_key"
	show their_ca "$(groups "${their_ca#sha256:}")"
	show raw_their_ca "$their_ca"
	if [ "${accept[0]}" = --partner-key ]; then
		echo "::note Their new signing key is bound and their new package is in place. Run Agree again: the agreement changes with it."
		summary "their new signing key bound; new package taken"
	else
		echo "::note Their new package is in place with the same key and CA as before. Run Agree again: the agreement changes with it."
		summary "their new package taken; key and CA unchanged"
	fi
	exit 0
fi
if echo "$GB_OUT" | grep -qE "no entry for|HTTP 404"; then waiting "Our package is published. ${FED_NAME:-$THEM}'s isn't on the directory yet: ask them to run their exchange, then run this again."; fi
gb_die "goatbuilder stopped before the exchange finished (exit $rc). The log names the phase and what to fix."
