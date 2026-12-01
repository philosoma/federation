#!/usr/bin/env bash
# What we accept from a partner: set its accepted topics in the release file,
# commit it, and restart the release bridge on the core with it. FED_ACCEPT is
# the <set>/<app> items to accept (space-separated, possibly empty). Each is
# copied from from/<them>/<set>/<us>/<app>/** into the partner's pseudo-slot
# (md5 of "fed:<them>"). Touches nothing else: no router restart, no other partner.
. "$FED_SCRIPTS/lib.sh"
: "${FED_ACCEPT?}"
: "${FED_RELEASE_FILE:=ops/release-bridge/release-bridge.json}"
STEPS=3
setup_home

step "Updating the release file"
mkdir -p "$REPOS"
if [ -d "$CFG/.git" ]; then git -C "$CFG" fetch -q origin; else git clone -q "$FED_CONFIG_REPO" "$CFG"; fi
git -C "$CFG" checkout -q -B main origin/main
git -C "$CFG" reset -q --hard origin/main
git -C "$CFG" clean -qfdx
RF=$CFG/$FED_RELEASE_FILE
summary=$(python3 - "$RF" "$THEM" "$US" "$FED_ACCEPT" 2>&1 <<'PY'
import json, os, re, sys
path, them, us, want = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4].split()
item = re.compile(r"[A-Za-z0-9][A-Za-z0-9_-]{0,63}/[A-Za-z0-9][A-Za-z0-9_.-]{0,63}")
bad = [w for w in want if not item.fullmatch(w)]
if bad:
    sys.exit("not a <set>/<app>: " + ", ".join(bad))
if os.path.exists(path):
    cfg = json.load(open(path))
else:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    cfg = {"rest": "http://127.0.0.1:8000", "set": "REL-ALL", "topics": [], "send": {}}
if cfg.get("map"):
    sys.exit("the release file still has the old shared 'map' list: move it to topics and send first")
cfg["us"] = us
acc = cfg.setdefault("accept", {})
before = acc.get(them, [])
acc[them] = sorted(set(want))
if not acc[them]:
    del acc[them]
cfg["accept"] = dict(sorted(acc.items()))
with open(path, "w") as f:
    json.dump(cfg, f, indent=2, ensure_ascii=False)
    f.write("\n")
names = lambda xs: ", ".join(x.split("/", 1)[1] for x in xs) or "nothing"
print(f"{names(before)} -> {names(want)}")
PY
) || die "Couldn't update the release file: $summary"
echo "$THEM: $summary"
push_config "Release: accept from ${FED_NAME:-$THEM} ${summary#* -> }"

install_release_bridge "$RF"
show accepting "${summary#* -> }"
