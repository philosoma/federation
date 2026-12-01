#!/usr/bin/env bash
# Readiness: everything the run depends on, checked before anything changes.
# Each line is one condition from "Before you start" in the operator guide.
. "$FED_SCRIPTS/lib.sh"
STEPS=4
setup_home

step "Our tools and keys"
v=$(goatbuilder --version 2>/dev/null) && check ok "goatbuilder" "$v" || check fail "goatbuilder" "not installed in this image"
[ -r "$SEED" ] && check ok "Signing key" "present" || check fail "Signing key" "missing: Federation's deploy installs it"
[ -r "$CA_KEY" ] && check ok "Our CA key" "present (mints the peering certificates)" || check fail "Our CA key" "missing: Federation's deploy installs it"

step "The config"
if { if [ -d "$CFG/.git" ]; then git -C "$CFG" fetch -q origin; else mkdir -p "$REPOS" && git clone -q "$FED_CONFIG_REPO" "$CFG"; fi; } 2>/dev/null; then
	git -C "$CFG" checkout -q -B main origin/main && git -C "$CFG" reset -q --hard origin/main && git -C "$CFG" clean -qfdx
	check ok "Config repo" "main at $(git -C "$CFG" rev-parse --short HEAD)"
	if git -C "$CFG" push -q --dry-run origin HEAD:main 2>/dev/null; then check ok "Can commit to the config" "deploy key has write access"
	else check fail "Can commit to the config" "the deploy key can't push: add it to the config repo with write access"; fi
	decl=ops/federation/$FED_GB_ENVIRONMENT/federation.toml
	if [ -f "$CFG/$decl" ]; then
		rel=$(sed -n 's/^release *= *//p' "$CFG/$decl" | head -1)
		check ok "What we offer" "${rel:-declared} ($decl)"
	else
		# goatbuilder.yaml's environment isn't always the site id (gbr2's is
		# efdi_gbr2): name the one that is declared, and the setting to change.
		others=$(cd "$CFG" && ls -d ops/federation/*/federation.toml 2>/dev/null | cut -d/ -f3 | paste -sd, | sed 's/,/, /g') || others=
		if [ -n "$others" ]; then check fail "What we offer" "no $decl, but ops/federation/{$others}/federation.toml exists: this node's goatbuilder environment is \"$FED_GB_ENVIRONMENT\". Set federation_gb_environment (and federation_gb_site) in the federation role to the environment and site goatbuilder.yaml declares, then redeploy the app"
		else check fail "What we offer" "no $decl: declare sovereign_id, term_days, cut_contact and [data] release there"; fi
	fi
	if ! grep -qE "^\s*-?\s*name: $FED_GB_ENVIRONMENT\s*$" "$CFG/ops/goatbuilder/goatbuilder.yaml" 2>/dev/null; then
		check fail "goatbuilder environment" "goatbuilder.yaml declares no environment \"$FED_GB_ENVIRONMENT\" (GB-025): set federation_gb_environment and federation_gb_site in the federation role to the ones it declares"
	fi
	gby=$CFG/ops/goatbuilder/goatbuilder.yaml
	grep -qE '^\s+sites:' "$gby" 2>/dev/null && check ok "goatbuilder.yaml" "sites declared" || check fail "goatbuilder.yaml" "no sites: block (goatcore #404 drops it): restore it"
	grep -q 'peering_directory:' "$gby" 2>/dev/null && check ok "Directory declared" "$(sed -n 's/^ *url: *//p' "$gby" | head -1)" || check warn "Directory declared" "not in goatbuilder.yaml: using $FED_DIRECTORY_URL"
else
	check fail "Config repo" "can't fetch $FED_CONFIG_REPO"
fi

step "The directory and their side"
if curl -fsS -m 15 "$FED_DIRECTORY_URL/healthz" >/dev/null 2>&1; then
	check ok "Directory" "$FED_DIRECTORY_URL answers"
	if curl -fsS -m 15 "$FED_DIRECTORY_URL/v1/parties/$THEM" >/dev/null 2>&1; then check ok "${FED_NAME:-$THEM} on the directory" "they've published a package"
	else
		# A typo ("gbt" for "gbr") reads the same as a partner who hasn't
		# published yet: name the ids on the directory that are close to it.
		near=$(curl -fsS -m 15 "$FED_DIRECTORY_URL/v1/parties" 2>/dev/null | python3 -c '
import difflib, json, sys
ids = [p.get("sovereign_id", "") for p in json.load(sys.stdin).get("parties", [])]
print(", ".join(difflib.get_close_matches(sys.argv[1], ids, n=3, cutoff=0.6)))' "$THEM" 2>/dev/null) || near=
		if [ -n "$near" ]; then check warn "${FED_NAME:-$THEM} on the directory" "nothing published as \"$THEM\". Close ids that have published: $near. If the partner id is misspelt, delete this peering and add it again with the right id"
		else check warn "${FED_NAME:-$THEM} on the directory" "nothing published as $THEM yet: the exchange step waits until they run theirs"; fi
	fi
else
	check fail "Directory" "$FED_DIRECTORY_URL doesn't answer"
fi
[ -z "${FED_OTHERS_EXCHANGING:-}" ] && check ok "One exchange at a time" "no other exchange is open" \
	|| check warn "One exchange at a time" "open with: $FED_OTHERS_EXCHANGING. The directory holds one package of ours: finish that agreement first, or its package is replaced"

step "Our hosts"
if o=$(ssh_edge "sudo -n true && echo ok" 2>&1) && [ "$o" = ok ]; then
	check ok "Edge host" "$FED_EDGE_NAME: SSH and sudo work"
	# The edge's zenoh router and republisher run in docker (phase 11).
	if o=$(ssh_edge "command -v docker >/dev/null || { echo missing; exit 0; }; sudo -n docker ps -q >/dev/null && echo ok" 2>&1) && [ "$o" = ok ]; then check ok "Docker on the edge" "running"
	elif [ "$o" = missing ]; then check fail "Docker on the edge" "not installed on $FED_EDGE_NAME: the peering's edge router runs in docker. Install it (goatcore's docker-engine role), then check again"
	else check fail "Docker on the edge" "$FED_EDGE_NAME: docker doesn't answer: ${o:-no reply}"; fi
else check fail "Edge host" "$FED_EDGE_NAME ($FED_EDGE_HOST): ${o:-unreachable}"; fi
if o=$(ssh_core "sudo -n docker inspect -f '{{.State.Health.Status}}' $FED_SITE-zenoh-router" 2>&1) && [ "$o" = healthy ]; then check ok "Core router" "$FED_CORE_NAME: healthy"
else check fail "Core router" "$FED_CORE_NAME: ${o:-unreachable}"; fi
if [ "$FED_WE_LISTEN" = true ]; then
	if [ -n "$FED_PUBLIC_NAME" ] && getent hosts "$FED_PUBLIC_NAME" >/dev/null 2>&1; then check ok "They dial" "$FED_PUBLIC_NAME ($(getent hosts "$FED_PUBLIC_NAME" | awk '{print $1; exit}'))"
	else check fail "They dial" "we listen, but the forwarder's public name isn't set or doesn't resolve (federation_public_name)"; fi
	if python3 -c 'import boto3; boto3.client("sts").get_caller_identity()' >/dev/null 2>&1; then check ok "Forwarder access" "AWS credentials work"
	else check warn "Forwarder access" "couldn't confirm AWS access for the forwarder from here"; fi
else
	check ok "They listen" "our edge dials them: no forwarder needed"
fi

if [ "${FED_SPIRE:-false}" = true ]; then
	# Phase 13 needs our SPIRE server to serve its bundle endpoint where the edge
	# can reach it, and their bundle on the directory.
	if o=$(ssh_edge "timeout 5 bash -c 'exec 3<>/dev/tcp/$FED_CORE_HOST/8443' 2>&1 && echo ok") && [ "$o" = ok ]; then check ok "Our SPIRE bundle endpoint" "the edge reaches $FED_CORE_HOST:8443"
	else check fail "Our SPIRE bundle endpoint" "the edge can't reach $FED_CORE_HOST:8443: SPIRE federation must be on at our server, its endpoint published on the mesh, and the mesh must let the edge reach it"; fi
	if curl -fsS -m 15 "$FED_DIRECTORY_URL/v1/parties/$THEM/spiffe-bundle" >/dev/null 2>&1; then check ok "${FED_NAME:-$THEM}'s SPIRE bundle" "published on the directory"
	else check warn "${FED_NAME:-$THEM}'s SPIRE bundle" "not on the directory: phase 13 needs it. Ask them to turn SPIRE federation on and run their exchange"; fi
else
	check ok "Identity (SPIRE)" "not federated for this peering: phase 13 reports NOT DONE"
fi

[ "$CHECK_FAILED" -eq 0 ] || die "$CHECK_FAILED check(s) failed. Fix them, then check again."
summary "all $CHECK_N checks passed"
