#!/usr/bin/env python3
"""The few edits Federation makes to the config overlay itself. goatbuilder
federate writes everything else (allocate renders the peering's files, its
admission writes the partner's name and CN on the core).

  gb-declare  the peering's entry in ops/goatbuilder/goatbuilder.yaml
  gb-links    link-subnet placeholders for peerings goatbuilder has no agreement for
  gb-reads    what the partner may read on our core (its own prefix)

Line edits, not a YAML round trip: the files carry comments people rely on.
"""
import argparse
import os
import re
import sys

# The acceptance check and the round-trip responder stage under the set itself,
# shared by every partner: test data only.
ACCEPTANCE_KEYS = ("acceptance", "fedcheck", "fedcheck-ack")


def read(p):
    with open(p, encoding="utf-8") as f:
        return f.read()


def write(p, s):
    os.makedirs(os.path.dirname(p), exist_ok=True)
    with open(p, "w", encoding="utf-8") as f:
        f.write(s)


def q(s):
    return '"' + s + '"'


def plain(s):
    """A key expression as goatbuilder's admission writes it back: plain when
    YAML reads it as the same string, quoted otherwise. Admission rewrites
    peerings.yml in this style, and a byte difference makes phase 10's dry
    run refuse the tree as edited after assembly (GB-064)."""
    return s if re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9/_.*-]*", s) else q(s)


def offered_sets(repo):
    """The release sets we offer, from [data] release in our federation.toml
    (release/<set>/**), so a new partner reads every set we offer."""
    import glob
    sets = []
    for f in sorted(glob.glob(os.path.join(repo, "ops/federation/*/federation.toml"))):
        t = read(f)
        m = re.search(r"^\[data\](.*?)(?=^\[|\Z)", t, re.M | re.S)
        r = re.search(r"^release\s*=\s*\[(.*?)\]", m.group(1), re.M | re.S) if m else None
        for x in re.findall(r'"release/([^/"]+)/\*\*"', r.group(1) if r else ""):
            if x not in sets:
                sets.append(x)
        if sets:
            break
    return sets or ["REL-ALL"]


def partner_reads(us, them, sets):
    """What a partner may read on our core: its own prefix in each set
    (from/<us>/<set>/<them>/**, where the release bridge stages what we send
    it), plus the acceptance keys. Never the whole set: every partner's copy
    lives under it."""
    out = []
    for s in sets:
        base = f"from/{us}/{s}"
        out.append(f"{base}/{them}/**")
        out += [f"{base}/{k}/**" for k in ACCEPTANCE_KEYS]
    return out


def peerings_file(repo, site):
    """Where the core group's zenoh_sovereign_peerings lives. goatbuilder's
    admission writes, and requires, <core group>/peerings.yml (GB-237)."""
    d = os.path.join(repo, "ops/ansible/group_vars", f"{site.replace('-', '_')}_hosts")
    new, old = os.path.join(d, "peerings.yml"), os.path.join(d, "sovereign-peerings.yml")
    return old if os.path.exists(old) and not os.path.exists(new) else new


def gb_declare(a):
    """The peering's entry in goatbuilder.yaml. Edits only the peerings: block
    (never sites:, which goatcore's gen-config drops, goatcore #404)."""
    path = os.path.join(a.repo, "ops/goatbuilder/goatbuilder.yaml")
    gb = read(path)
    if not re.search(r"^\s+sites:", gb, re.M):
        sys.exit("goatbuilder.yaml has no sites: block; restore it before declaring a peering (goatcore #404)")
    if re.search(rf"^- with: {re.escape(a.them)}\s*$", gb, re.M):
        print(f"{a.them} is already declared")
        return
    # deployment: hand, because the rendered half turns SPIRE federation on;
    # gb-halves writes the hand half. federation.toml is rendered from what we
    # offer and the allocated values. cert_dir is Federation's work directory.
    entry = (f"- with: {a.them}\n  environment: {a.gb_environment}\n  site: {a.gb_site}\n  edge_class: edge\n  tunnel: wireguard\n"
             "  deployment: hand\n  federation_toml: rendered\n")
    if a.forwarder:
        entry += f"  forwarder: {{endpoint: {a.forwarder}}}\n"
    entry += f"  values: {{cert_dir: {a.cert_dir}}}\n"
    if re.search(r"^peerings:\s*$", gb, re.M):
        gb = gb.rstrip("\n") + "\n" + entry
    else:
        gb = gb.rstrip("\n") + "\npeerings:\n" + entry
    write(path, gb)
    print(f"declared {a.them}")


def gb_reads(a):
    """A partner's reads on our core. goatbuilder's admission writes only
    sovereign and cn and keeps the other keys, so the partner's own prefix is
    ours to write: without release_key_exprs the role renders "read NOTHING"."""
    us, them = a.us, a.them
    sp_p = peerings_file(a.repo, a.site)
    sp = read(sp_p) if os.path.exists(sp_p) else "zenoh_sovereign_peerings:\n"
    if re.search(rf"^\s*- sovereign: {re.escape(them)}\s*$", sp, re.M):
        print(f"{them} already has an entry in {os.path.basename(sp_p)}")
        return
    sets = [s for s in a.sets.split(",") if s] or offered_sets(a.repo)
    reads = partner_reads(us, them, sets)
    # goatbuilder's admission (merge_peerings) rewrites the list as serde_yaml
    # emits it: entries at column 0, nested items at their key's indent. A file
    # written any other way differs from what phase 10 writes back, and its dry
    # run refuses the tree (GB-064). An existing list keeps its own indent, so
    # a new entry never parses as part of the partner above it. No comments:
    # admission can't keep them (GB-237).
    m = re.search(r"^(\s*)- sovereign:", sp, re.M)
    i = m.group(1) if m else ""
    def items(xs):
        return "".join(f"{i}  - {plain(x)}\n" for x in xs)
    sp = sp.rstrip("\n") + (
        f"\n{i}- sovereign: {them}\n"
        f"{i}  cn: fed.{them}.{us}.01\n"
        f"{i}  release_key_exprs:\n" + items(reads) +
        f"{i}  release_interest_key_exprs:\n" + items([f"from/{us}/**"]) +
        f"{i}  republisher_cn: fed.{us}.{them}.republisher.01\n"
        f"{i}  republisher_release_key_exprs:\n" + items([f"release/{s}/**" for s in sets])
    )
    write(sp_p, sp)
    print(f"{them}: reads {', '.join(reads)} ({os.path.basename(sp_p)})")


GB_GENERATED = "# GENERATED by `goatbuilder federate allocate`"


def site_core_address(repo, site, core_name):
    """The core's address as goatbuilder reads it: the ansible_host of
    core_name in the first hand-written site inventory (ops/ansible/inventory/
    *.ini in name order, not peering-*.ini or one allocate generated) that
    lists it under <site>_hosts. goatbuilder picks our core router's group by
    matching the peering core's address against these (GB-236), and phase 8
    puts it in the core certificate's SANs. None when no inventory lists it."""
    import glob
    want = f"{site.replace('-', '_')}_hosts"
    for f in sorted(glob.glob(os.path.join(repo, "ops/ansible/inventory/*.ini"))):
        name = os.path.basename(f)
        text = read(f)
        if name.startswith("peering-") or text.startswith(GB_GENERATED):
            continue
        group = None
        for line in text.splitlines():
            line = line.strip()
            if not line or line.startswith(("#", ";")):
                continue
            if line.startswith("["):
                group = line.strip("[]")
                continue
            words = line.split()
            if group == want and words[0] == core_name:
                for w in words[1:]:
                    if w.startswith("ansible_host="):
                        return w.split("=", 1)[1]
                return core_name
    return None


def gb_inventory(a):
    """The peering's two groups in the hand inventory goatbuilder reads. Each
    peering gets its own inventory names for the same two machines: a host that
    sat in two peerings' groups would take both peerings' variables."""
    path = os.path.join(a.repo, "ops/ansible/inventory/peering-edges.ini")
    inv = read(path) if os.path.exists(path) else ""
    them = a.them
    if re.search(rf"^\[{re.escape(them)}_edge\]", inv, re.M):
        print(f"{them}'s groups are already in the inventory")
        return
    core_host = site_core_address(a.repo, a.site, a.core_name) or a.core_host
    if core_host != a.core_host:
        print(f"{them}_core: {core_host}, the address the site inventory gives {a.core_name} (goatbuilder matches the core by it)")
    block = (
        f"# {them.upper()} peering (Federation).\n"
        f"[{them}_edge]\n{a.edge_name}-{them} ansible_host={a.edge_host} ansible_user={a.edge_user} ansible_python_interpreter=/usr/bin/python3\n\n"
        f"[{them}_core]\n{a.core_name}-{them} ansible_host={core_host} ansible_user={a.core_user} ansible_python_interpreter=/usr/bin/python3\n\n"
    )
    for group, member in (("peering_edges", f"{them}_edge"), ("peering_cores", f"{them}_core")):
        head = f"[{group}:children]"
        if head in inv:
            inv = inv.replace(head, head + "\n" + member, 1)
        else:
            inv = inv.rstrip("\n") + f"\n\n{head}\n{member}\n"
    # Before the first :children section, so host groups stay together.
    m = re.search(r"^\[peering_edges:children\]", inv, re.M)
    inv = inv[: m.start()] + block + inv[m.start():]
    write(path, inv)
    print(f"added {them}_edge and {them}_core to the inventory")


def site_value(repo, site, key):
    """A site value as it is written in the config: from the core group's
    federation-site.yml, else its generated pins.yml (images are governed
    pins), else another peering's half (the edge router's image lives there)."""
    import glob
    gv = os.path.join(repo, "ops/ansible/group_vars")
    core = os.path.join(gv, f"{site.replace('-', '_')}_hosts")
    files = [os.path.join(core, "federation-site.yml"), os.path.join(core, "pins.yml")]
    files += sorted(glob.glob(os.path.join(gv, "*_edge", "vars.yml")) + glob.glob(os.path.join(gv, "*_core", "vars.yml")))
    for f in files:
        m = re.search(rf"^{key}:\s*(.+)$", read(f), re.M) if os.path.exists(f) else None
        if m:
            return m.group(1).strip()
    sys.exit(f"{key} isn't set anywhere in the config: add it to group_vars/{site.replace('-', '_')}_hosts/federation-site.yml (see the README)")


def gb_halves(a):
    """The hand half of each side: what goatbuilder's allocate doesn't render.
    Idempotent: only keys that are missing are added, so a half written before
    is completed, never rewritten."""
    them, d = a.them, f"/etc/goat-zenoh-edge-{a.them}/tls"
    edge = [
        ("peering_wg_fips_required", "true"),
        ("peering_wg_fips_waived_reason", q(a.waiver)),
        ("peering_spire_enabled", "false   # our SPIRE federation is off (phase 13 reports NOT DONE)"),
        ("peering_spire_server_host", f"{a.core_name}   # unused while SPIRE is off; delegate_to is evaluated before `when`"),
        ("goat_zenoh_edge_image", site_value(a.repo, a.site, "goat_zenoh_edge_image")),
        ("goat_zenoh_edge_trust_mode", "fragment"),
        ("goat_zenoh_edge_our_ca_path", f"{d}/our-ca.pem"),
        ("goat_zenoh_edge_core_endpoints", f"\n  - \"tls/{a.core_host}:7447#root_ca_certificate_file={d}/our-ca.pem\""),
        ("goat_zenoh_edge_core_interface", "wt0"),
        ("goat_zenoh_edge_partner_interface", '"{{ peering_wg_interface }}"'),
        ("goat_zenoh_edge_core_cn", site_value(a.repo, a.site, "goat_zenoh_edge_core_cn")),
        ("goat_zenoh_edge_install_certs", "true"),
    ]
    core = [
        ("goat_fed_republisher_image", site_value(a.repo, a.site, "goat_fed_republisher_image")),
        ("goat_fed_republisher_core_endpoint", f"\"tls/{a.core_host}:7447\""),
        ("goat_fed_republisher_core_ca_src", f"\"{{{{ playbook_dir }}}}/../enrollment/ca/{a.site}/root-cert.pem\""),
    ]
    for half, keys in (("edge", edge), ("core", core)):
        path = os.path.join(a.repo, "ops/ansible/group_vars", f"{them}_{half}", "vars.yml")
        s = read(path) if os.path.exists(path) else (
            f"# {them.upper()} peering, {half} half. Written by Federation. Interface, ports and\n"
            "# certificate paths are in peering-values.yml (goatbuilder federate allocate).\n")
        added = []
        for k, v in keys:
            if not re.search(rf"^{k}:", s, re.M):
                s = s.rstrip("\n") + f"\n{k}: {v}".replace(": \n", ":\n") + "\n"
                added.append(k)
        write(path, s)
        print(f"{them}_{half}: " + (f"added {', '.join(added)}" if added else "complete"))


def set_line(text, key, value):
    """Set `key: value` in a YAML file kept as text: replace its line, or append
    one. value None removes the line."""
    pat = re.compile(rf"^{re.escape(key)}:.*\n?", re.M)
    if value is None:
        return pat.sub("", text)
    line = f"{key}: {value}\n"
    if pat.search(text):
        return pat.sub(lambda _: line, text, count=1)
    return text.rstrip("\n") + "\n" + line


def gb_spire(a):
    """SPIRE federation (phase 13) on or off in the edge's hand half. On: the
    role federates the two trust domains and forwards the bundle endpoints
    through the tunnel, which needs the bundle port open inside it."""
    path = os.path.join(a.repo, "ops/ansible/group_vars", f"{a.them}_edge", "vars.yml")
    s = read(path)
    on = a.on == "true"
    s = set_line(s, "peering_spire_enabled", ("true   # phase 13 federates the SPIRE trust domains" if on
                                               else "false   # our SPIRE federation is off for this peering (phase 13 reports NOT DONE)"))
    s = set_line(s, "peering_spire_server_host", f"{a.server_host}   # the inventory name of the host running spire-server")
    # A literal address: the edge's tunnel firewall and forward units need a number.
    s = set_line(s, "peering_spire_server_addr", q(a.server_addr) if on else None)
    s = set_line(s, "peering_wg_extra_ports", "[8443]   # the bundle endpoint, inside the tunnel" if on else None)
    write(path, s)
    print(f"{a.them}_edge: SPIRE federation {'on' if on else 'off'}")


def endpoint(a):
    """The address the partner dials when we listen, from the rendered
    federation.toml. Prints nothing when we don't listen."""
    import glob
    for f in glob.glob(os.path.join(a.repo, "ops/federation/*/peerings", a.them, "federation.toml")):
        t = read(f)
        m = re.search(r'^endpoint\s*=\s*"([^"]+)"', t, re.M)
        if m and re.search(r"^listener\s*=\s*true", t, re.M):
            print(m.group(1))
        return


def gb_links(a):
    """goatbuilder's host-allocation check compares link subnets across the
    peerings on our edge, and reads each from an agreement.json in that
    peering's work directory. One that predates goatbuilder, or hasn't agreed
    yet, has none, the check is SKIP, and deploy refuses the plan (GB-188). Write
    a placeholder holding only the link subnet the config gives that peering.
    A composed agreement is never touched."""
    import json
    gb = read(os.path.join(a.repo, "ops/goatbuilder/goatbuilder.yaml"))
    subnets = {}
    for m in re.finditer(r"^- with: (\S+)\s*$(.*?)(?=^- with: |\Z)", gb, re.M | re.S):
        s = re.search(r"link_subnet:\s*([0-9a-fA-F.:/]+)", m.group(2))
        subnets[m.group(1)] = s.group(1) if s else None
    vals = os.path.join(a.repo, "ops/goatbuilder/peering-values.yaml")
    if os.path.exists(vals):
        for m in re.finditer(r"^  [^\s/]+/(\S+):\s*$(.*?)(?=^  \S|\Z)", read(vals), re.M | re.S):
            s = re.search(r"^\s+link_subnet:\s*([0-9a-fA-F.:/]+)", m.group(2), re.M)
            if s and not subnets.get(m.group(1)):
                subnets[m.group(1)] = s.group(1)
    for with_, subnet in sorted(subnets.items()):
        if with_ == a.them or not re.fullmatch(r"[a-z0-9][a-z0-9-]{1,15}", with_):
            continue
        d = os.path.join(a.gb, with_)
        f = os.path.join(d, "agreement.json")
        try:
            have = json.load(open(f))
        except (OSError, ValueError):
            have = None
        if have and (have.get("transport") or {}).get("link_subnet") and not have.get("placeholder"):
            continue
        if not subnet:
            print(f"{with_}: no link subnet in the config; host-allocation stays unverified")
            continue
        if have and not have.get("placeholder"):
            os.replace(f, f + ".no-transport")   # an agreement that federates nothing
        os.makedirs(d, mode=0o700, exist_ok=True)
        with open(f, "w") as out:
            json.dump({"spec": "federation-agreement/v1", "placeholder": True,
                       "note": "Written by Federation: only the link subnet this peering holds on our edge, so "
                               "goatbuilder's host-allocation check can compare it. Not a composed agreement.",
                       "transport": {"kind": "wireguard", "link_subnet": subnet}}, out)
        os.chmod(f, 0o600)
        print(f"{with_}: link subnet {subnet}")


def main():
    ap = argparse.ArgumentParser()
    sub = ap.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("gb-declare")
    for k in ("repo", "them", "gb-environment", "gb-site"):
        p.add_argument("--" + k, required=True)
    p.add_argument("--forwarder", default="")
    p.add_argument("--cert-dir", required=True)
    p = sub.add_parser("gb-inventory")
    for k in ("repo", "them", "site", "edge-name", "edge-host", "edge-user", "core-name", "core-host", "core-user"):
        p.add_argument("--" + k, required=True)
    p = sub.add_parser("gb-halves")
    for k in ("repo", "them", "site", "core-name", "core-host", "waiver"):
        p.add_argument("--" + k, required=True)
    p = sub.add_parser("gb-spire")
    for k in ("repo", "them", "on", "server-host", "server-addr"):
        p.add_argument("--" + k, required=True)
    p = sub.add_parser("endpoint")
    for k in ("repo", "them"):
        p.add_argument("--" + k, required=True)
    p = sub.add_parser("gb-links")
    for k in ("repo", "them", "gb"):
        p.add_argument("--" + k, required=True)
    p = sub.add_parser("gb-reads")
    for k in ("repo", "them", "us", "site"):
        p.add_argument("--" + k, required=True)
    p.add_argument("--sets", default="")
    a = ap.parse_args()
    if not re.fullmatch(r"[a-z0-9][a-z0-9-]{1,15}", a.them):
        sys.exit("bad sovereign id")
    {"gb-declare": gb_declare, "gb-reads": gb_reads, "gb-inventory": gb_inventory, "gb-halves": gb_halves, "gb-spire": gb_spire,
     "gb-links": gb_links, "endpoint": endpoint}[a.cmd](a)


if __name__ == "__main__":
    main()
