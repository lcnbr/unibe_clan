# Restricted shared-server Tailscale SSH policy (draft)

`tailscale-policy.json` is a complete replacement for the policy supplied in
chat on 2026-10-15. It is plain JSON, which the Tailscale HuJSON editor accepts.
It is documentation only: nothing imports, uploads, or activates this file.

## Scope and access

The shared-server rules target `tag:itppeach`. The running `itphlies` node was
confirmed to carry that tag; the same restrictions apply to every other node
carrying it. No broad `members -> tagged -> nonroot` or
`members -> tag:itppeach -> nonroot` server rule remains.

Personal/project server access is limited to these explicit mappings. The user
explicitly confirmed `lcnbr@github -> lcnbr` and the `external` and `lattice`
mappings on 2026-10-15. The other six personal-account mappings are proposed
based on current Tailscale login/display names and existing Unix account names;
confirm them before saving, since matching names are not proof of ownership.

| Tailscale identity | Unix account |
| --- | --- |
| `lcnbr@github` | `lcnbr` |
| `benruijl@github` | `ben` |
| `valentin.hirschi@gmail.com` | `vhirschi` |
| `n.fink@bluewin.ch` | `nfink` |
| `seppanenkaapo@gmail.com` | `kaapo` |
| `zeno.ca@gmail.com` | `zeno` |
| `SecretGmG@github` | `cedric` |
| `kaelingre@gmail.com` (Gregor Kälin) | `external` |
| `lukas.simon125@gmail.com` (Lukas Simon) | `external` |
| `45grrj4j8m@privaterelay.appleid.com` (Victor Granados) | `lattice` |

`external` is deliberately shared by Gregor and Lukas; only Victor is assigned
`lattice`. Neither assignment grants access to the other project account or
anyone else's personal account. Both project accounts are currently local to
`itphlies`; this policy does not create them on other servers.

All tailnet members retain shared access to five explicitly named Codex
accounts: `codex` and `codex-1` through `codex-4`.
The four explicitly named people in the original policy remain
included, so a person using a shared node rather than tailnet membership does
not lose their existing Codex access. A policy grant never creates an absent
Unix account; host-local Codex accounts remain unavailable on hosts without them.

The six `codex-dummy-0` through `codex-dummy-5` accounts are **admin-only** on
tagged shared servers. A separate rule grants them only to the tailnet's Owner
and Admin roles (`autogroup:owner`, `autogroup:admin`), not ordinary members,
invited collaborators, or other administrative roles such as Network admin or
Billing admin. The personal-account rules do not grant dummy access.

This uses Tailscale roles, not Unix sudo membership. Confirm the intended
administrator's Tailscale role before saving; matching the `lcnbr` Unix account
does not itself confer access to the dummy accounts. No administrator roles or
Unix privileges are changed by preparing this policy.

No one is granted direct server login as `root`, `mercury`, or any other
unassigned account. `lcnbr` retains its existing sudo permissions;
this policy does not change Unix privileges, SSH keys, passwords, filesystem
permissions, or shared workspace access. Shared Codex sessions and credentials
are still shared by design.

The original `autogroup:self` rule is deliberately preserved. On their own
**untagged personal devices**, people can still log in as root or any non-root
account. This exception does not match tagged shared servers. Removing that
rule would also disable their existing personal-device Tailscale SSH access.

Network ACLs and both Funnel node-attribute entries are unchanged. Other network
services and ordinary OpenSSH authentication are not restricted by the new
server SSH rules. SSH actions remain `accept` to avoid introducing interactive
reauthentication into existing app connections.

Tag assignment is tightened from all members to `autogroup:admin`. Tailscale's
Owner/Admin/Network-admin roles have implicit tag ownership regardless of this
list. Existing tagged devices and tagged credentials are not revoked.

## Additional mappings: do not guess

All ten human identities observed in local Tailscale status have a personal or
project-account mapping in this draft. Any other person not represented above
needs an explicit identity-to-account rule before personal server access will
work. Local Tailscale status is not a complete tailnet roster. Unknown tailnet
members retain shared Codex access, but no personal/project account is inferred.
They do not receive dummy-account access unless assigned an Owner or Admin role.

When adding a mapping, add a matching `ssh` accept rule and `sshTests` entry;
remove only that person's own username from their deny assertions. Do not restore
an `autogroup:nonroot` rule for shared servers. `sshTests` are validation
assertions, not runtime deny rules.

The embedded tests no longer assert general access to dummy accounts. Their
role-dependent allow/deny behavior is checked locally using synthetic ordinary
member, Admin, Owner, and other-role fixtures. Fixed per-person dummy deny tests
would be incorrect without confirming that person's Tailscale role: promoting
them to Admin should intentionally grant dummy access.

## Review and manual rollout

1. Review the remaining proposed identity mappings and resolve any missing
   personal-account assignments needed before the cutover. The administrator's
   login mapping `lcnbr@github -> lcnbr` is confirmed; separately confirm the
   intended dummy-account administrator has the tailnet Owner or Admin role.
2. Keep an independently authenticated administrative session open. Save a copy
   of the current tailnet policy for rollback.
3. Replace the **entire** policy in Tailscale's access-control editor with this
   file, rather than appending its SSH rules to the permissive existing ones.
4. Inspect the editor's validation and all `sshTests` before saving. Local JSON
   parsing and the limited policy checks do not replace Tailscale validation.
5. From the administrator's client, test a fresh `tailscale ssh lcnbr@itphlies`
   session. From a collaborator's client, test their own account and a Codex
   account, then verify another person's account is rejected. Repeat for any
   other shared server. Also verify a non-admin cannot log in as any dummy
   account and an Owner/Admin can. No host rebuild, reboot, or agent restart is
   required.

Sources:

- [Tailscale policy syntax](https://tailscale.com/docs/reference/syntax/policy-file)
- [SSH policy tests](https://tailscale.com/docs/reference/syntax/policy-file#ssh-tests)
- [Tailscale SSH](https://tailscale.com/docs/features/tailscale-ssh)
- [Tag ownership](https://tailscale.com/docs/features/tags)
