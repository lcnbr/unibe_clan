#!/usr/bin/env python3
"""Offline, fail-closed checks for this repository's limited Tailscale policy.

This is NOT the Tailscale policy compiler. It does not contact Tailscale, discover
live roles/device tags, or deploy anything. Embedded named-user SSH fixtures are
evaluated as ordinary members; separate synthetic checks cover administrative
roles. An actual user's later promotion can therefore change a fixture's result.
"""

import argparse
import ipaddress
import json
from pathlib import Path
import re
import sys


TAG = "tag:itppeach"
ANDERS = "aellerthomsen@gmail.com"
ANDERS_IDENTITIES = {ANDERS, "lcnbr@github", "valentin.hirschi@gmail.com"}
SHARED_USERS = {"codex", *(f"codex-{i}" for i in range(1, 5))}
DUMMY_USERS = {f"codex-dummy-{i}" for i in range(6)}
SHARED_IDENTITIES = {
    "lcnbr@github", "benruijl@github", "valentin.hirschi@gmail.com",
    "n.fink@bluewin.ch", "seppanenkaapo@gmail.com", "zeno.ca@gmail.com",
    "SecretGmG@github",
}
ADMIN_ROLES = {"autogroup:owner", "autogroup:admin"}
SOURCE_ROLES = ADMIN_ROLES | {"autogroup:members"}
USERNAME = re.compile(r"[a-z_][a-z0-9_-]{0,31}")
# Deliberately exclude glob/domain selectors instead of pretending they are
# literal identities in the local SSH model. Extend only with matching tests.
IDENTITY = re.compile(r"[A-Za-z0-9][A-Za-z0-9._+%-]*@[A-Za-z0-9][A-Za-z0-9.-]*")
TAG_NAME = re.compile(r"tag:[a-z][a-z0-9-]*")


class ValidationError(ValueError):
    """Invalid or unsupported policy, rather than an assumed successful check."""


def require(condition, message):
    if not condition:
        raise ValidationError(message)


def _object(pairs):
    result = {}
    for key, value in pairs:
        require(key not in result, f"duplicate JSON key: {key}")
        result[key] = value
    return result


def _constant(value):
    raise ValidationError(f"non-standard JSON constant: {value}")


def load_json(path):
    """Read strict JSON, including rejection of duplicate keys and NaN/Infinity."""
    try:
        return json.loads(Path(path).read_text(encoding="utf-8"),
                          object_pairs_hook=_object, parse_constant=_constant)
    except (OSError, UnicodeError, json.JSONDecodeError) as error:
        raise ValidationError(f"cannot read strict JSON: {error}") from error


def fields(value, required, optional, where):
    require(isinstance(value, dict), f"{where}: expected an object")
    require(required <= value.keys(), f"{where}: missing required fields")
    require(value.keys() <= required | optional,
            f"{where}: unsupported fields {sorted(value.keys() - required - optional)}")


def strings(value, where, allow_empty=False):
    require(isinstance(value, list), f"{where}: expected an array")
    require(allow_empty or bool(value), f"{where}: empty array")
    require(all(isinstance(item, str) and item for item in value),
            f"{where}: expected nonempty strings")
    require(len(value) == len(set(value)), f"{where}: duplicate entries")
    return set(value)


def username(value):
    return isinstance(value, str) and USERNAME.fullmatch(value) is not None


def identity(value):
    return isinstance(value, str) and IDENTITY.fullmatch(value) is not None


def _selector(value, tags, where):
    if value == "*" or value in SOURCE_ROLES or identity(value):
        return
    if value.startswith("tag:"):
        require(value in tags, f"{where}: undeclared tag {value}")
        return
    try:
        ipaddress.ip_network(value, strict=False)
    except ValueError as error:
        raise ValidationError(f"{where}: unsupported selector {value}") from error


def allowed_users(policy, source, role="member"):
    """Model only a member connecting to TAG, not the own-device exception."""
    selectors = {source, "autogroup:members", f"autogroup:{role}"}
    return {user for rule in policy["ssh"]
            if TAG in rule["dst"] and selectors.intersection(rule["src"])
            for user in rule["users"]}


def validate(policy, configured_users=None):
    """Validate schema, tagged-server invariants, and every embedded SSH test."""
    fields(policy, {"acls", "ssh", "nodeAttrs", "tagOwners", "sshTests"}, set(), "policy")
    configured = None
    if configured_users is not None:
        configured = strings(configured_users, "configured users")
        require(all(username(user) for user in configured), "invalid configured Unix username")
        require("anders" in configured, "configured users must include anders")

    tags = policy["tagOwners"]
    require(isinstance(tags, dict) and bool(tags), "tagOwners: expected nonempty object")
    require(TAG in tags, f"tagOwners: missing {TAG}")
    for tag, owners in tags.items():
        require(TAG_NAME.fullmatch(tag) is not None, f"invalid tag: {tag}")
        owners = strings(owners, f"tagOwners.{tag}")
        require(all(owner in ADMIN_ROLES or identity(owner) for owner in owners),
                f"tagOwners.{tag}: unsupported owner selector")
        if tag == TAG:
            require(owners <= ADMIN_ROLES, f"{TAG} ownership must remain administrative")

    require(isinstance(policy["acls"], list) and policy["acls"], "acls: expected nonempty array")
    for index, rule in enumerate(policy["acls"]):
        where = f"acls[{index}]"
        fields(rule, {"action", "src", "dst"}, set(), where)
        require(rule["action"] == "accept", f"{where}: only accept is supported")
        for selector in strings(rule["src"], f"{where}.src"):
            _selector(selector, tags, where)
        for destination in strings(rule["dst"], f"{where}.dst"):
            host, separator, ports = destination.rpartition(":")
            require(separator and (ports == "*" or re.fullmatch(r"[0-9]{1,5}", ports)),
                    f"{where}: unsupported destination/port {destination}")
            require(ports == "*" or 1 <= int(ports) <= 65535, f"{where}: invalid port")
            _selector(host, tags, where)

    require(isinstance(policy["nodeAttrs"], list), "nodeAttrs: expected array")
    for index, rule in enumerate(policy["nodeAttrs"]):
        where = f"nodeAttrs[{index}]"
        fields(rule, {"target", "attr"}, set(), where)
        require(strings(rule["attr"], f"{where}.attr") == {"funnel"},
                f"{where}: only the existing funnel attribute is modeled")
        for target in strings(rule["target"], f"{where}.target"):
            _selector(target, tags, where)

    named_sources, tagged_users = set(), set()
    require(isinstance(policy["ssh"], list) and policy["ssh"], "ssh: expected nonempty array")
    for index, rule in enumerate(policy["ssh"]):
        where = f"ssh[{index}]"
        fields(rule, {"action", "src", "dst", "users"}, set(), where)
        require(rule["action"] == "accept", f"{where}: only accept is modeled")
        sources = strings(rule["src"], f"{where}.src")
        destinations = strings(rule["dst"], f"{where}.dst")
        users = strings(rule["users"], f"{where}.users")
        if destinations == {"autogroup:self"}:
            require(sources == {"autogroup:members"}
                    and users == {"autogroup:nonroot", "root"},
                    f"{where}: unsupported own-device exception")
            continue
        require(destinations == {TAG}, f"{where}: only {TAG} or the own-device rule is modeled")
        require(all(identity(source) or source in ADMIN_ROLES for source in sources),
                f"{where}: tagged SSH requires named identities or admin/owner roles")
        require(all(username(user) for user in users), f"{where}: explicit Unix users required")
        require(not users.intersection({"root", "mercury"}), f"{where}: privileged login forbidden")
        if configured is not None:
            require(users <= configured, f"{where}: nonexistent configured users {sorted(users - configured)}")
        if users & DUMMY_USERS:
            require(sources <= ADMIN_ROLES, f"{where}: dummy accounts are administrator-only")
        if users & SHARED_USERS:
            require(sources <= SHARED_IDENTITIES, f"{where}: shared Codex identity outside allowlist")
        if "anders" in users:
            require(sources <= ANDERS_IDENTITIES,
                    f"{where}: anders is restricted to its three authorized identities")
        if ANDERS in sources:
            require(users == {"anders"}, f"{where}: Anders may only use anders")
        if sources & ADMIN_ROLES:
            require(users <= DUMMY_USERS, f"{where}: role-based grants may only target dummy accounts")
        named_sources |= {source for source in sources if identity(source)}
        tagged_users |= users

    # A regression fixture for each named source is mandatory. Dummies are checked
    # by role below rather than imposing a fixed denial on future administrators.
    minimum_coverage = (tagged_users - DUMMY_USERS) | {"root", "mercury"}
    seen = set()
    require(isinstance(policy["sshTests"], list), "sshTests: expected array")
    for index, fixture in enumerate(policy["sshTests"]):
        where = f"sshTests[{index}]"
        fields(fixture, {"src", "dst"}, {"accept", "deny"}, where)
        source = fixture["src"]
        require(identity(source), f"{where}: fixtures require a named member identity")
        require(source not in seen, f"{where}: duplicate source fixture")
        seen.add(source)
        require(strings(fixture["dst"], f"{where}.dst") == {TAG}, f"{where}: unsupported target")
        accepted = strings(fixture.get("accept", []), f"{where}.accept", allow_empty=True)
        denied = strings(fixture.get("deny", []), f"{where}.deny", allow_empty=True)
        require(all(username(user) for user in accepted | denied), f"{where}: invalid Unix username")
        require(not accepted & denied, f"{where}: overlapping accept and deny")
        require(minimum_coverage <= accepted | denied, f"{where}: incomplete account coverage")
        actual = allowed_users(policy, source)
        require(accepted <= actual, f"{where}: accepted users are not granted {sorted(accepted - actual)}")
        require(not denied & actual, f"{where}: denied users are granted {sorted(denied & actual)}")
        if source == ANDERS:
            required = ((configured or tagged_users) - DUMMY_USERS - {"anders"}) | {"root", "mercury"}
            require(accepted == {"anders"} and required <= denied,
                    f"{where}: Anders requires only anders and denials for all other normal accounts")
    require(named_sources <= seen, f"sshTests: missing sources {sorted(named_sources - seen)}")
    require(ANDERS in named_sources, "missing Anders grant and fixture")

    anonymous = "offline-unlisted-member@example.invalid"
    require(not allowed_users(policy, anonymous), "unlisted members may not access tagged accounts")
    for role in ("owner", "admin", "network-admin", "billing-admin", "member"):
        actual = allowed_users(policy, anonymous, role)
        expected = DUMMY_USERS if f"autogroup:{role}" in ADMIN_ROLES else set()
        require(actual == expected, f"synthetic {role} role has incorrect dummy access")
    for source in SHARED_IDENTITIES:
        require(SHARED_USERS <= allowed_users(policy, source), f"missing shared Codex grant for {source}")
    for source in ANDERS_IDENTITIES:
        require("anders" in allowed_users(policy, source), f"missing anders grant for {source}")

    return {"ssh_rules": len(policy["ssh"]), "ssh_tests": len(policy["sshTests"])}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("policy", type=Path)
    parser.add_argument("--users-file", type=Path, help="strict JSON array of configured Unix usernames")
    args = parser.parse_args(argv)
    try:
        result = validate(load_json(args.policy), load_json(args.users_file) if args.users_file else None)
    except ValidationError as error:
        print(f"Offline policy validation failed: {error}", file=sys.stderr)
        return 1
    print(f"Offline policy validation passed ({result['ssh_rules']} SSH rules, "
          f"{result['ssh_tests']} named-member fixtures). Live Tailscale validation is still required.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
