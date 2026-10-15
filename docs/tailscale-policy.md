# Restricted shared-server Tailscale SSH policy (draft)

`tailscale-policy.json` is a complete replacement for the policy supplied in
chat on 2026-10-15. It is plain JSON, which the Tailscale HuJSON editor accepts.
It is documentation only: nothing imports, uploads, or activates this file.

## Scope and access

The shared-server rules target `tag:itppeach`. The running `itphlies` node was
confirmed to carry that tag; the same restrictions apply to every other node
carrying it. No broad `members -> tagged -> nonroot` or
`members -> tag:itppeach -> nonroot` server rule remains.

Personal server access is limited to these explicit proposed mappings, based on
the current Tailscale login/display names and existing Unix account names.
Confirm them before saving; matching names are not proof of account ownership.

| Tailscale identity | Unix account |
| --- | --- |
| `lcnbr@github` | `lcnbr` |
| `benruijl@github` | `ben` |
| `valentin.hirschi@gmail.com` | `vhirschi` |
| `n.fink@bluewin.ch` | `nfink` |
| `seppanenkaapo@gmail.com` | `kaapo` |
| `zeno.ca@gmail.com` | `zeno` |
| `SecretGmG@github` | `cedric` |

All tailnet members retain shared access to the eleven explicitly named Codex
accounts: `codex`, `codex-1` through `codex-4`, and `codex-dummy-0` through
`codex-dummy-5`. The four explicitly named people in the original policy remain
included, so a person using a shared node rather than tailnet membership does
not lose their existing Codex access. A policy grant never creates an absent
Unix account; host-local Codex accounts remain unavailable on hosts without them.

No one is granted direct server login as `root`, `mercury`, `external`, `lattice`,
or any other unassigned account. `lcnbr` retains its existing sudo permissions;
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

## Missing mappings: do not guess

These visible Tailscale users retain shared Codex access but have no personal
server account assigned in this draft:

| Person | Tailscale identity | Required information |
| --- | --- | --- |
| Gregor Kälin | `kaelingre@gmail.com` | Unix username |
| Lukas Simon | `lukas.simon125@gmail.com` | Unix username |
| Victor Granados | `45grrj4j8m@privaterelay.appleid.com` | Unix username |

The owners of `external` and `lattice` also need confirmation. Any other person
not represented above needs an explicit identity-to-account rule before personal
server access will work. Local Tailscale status is not a complete tailnet roster.

When adding a mapping, add a matching `ssh` accept rule and `sshTests` entry;
remove only that person's own username from their deny assertions. Do not restore
an `autogroup:nonroot` rule for shared servers. `sshTests` are validation
assertions, not runtime deny rules.

## Review and manual rollout

1. Confirm the identity mappings, especially `lcnbr@github -> lcnbr`, and resolve
   any missing personal-account assignments needed before the cutover.
2. Keep an independently authenticated administrative session open. Save a copy
   of the current tailnet policy for rollback.
3. Replace the **entire** policy in Tailscale's access-control editor with this
   file, rather than appending its SSH rules to the permissive existing ones.
4. Inspect the editor's validation and all `sshTests` before saving. Local JSON
   parsing and the limited policy checks do not replace Tailscale validation.
5. From the administrator's client, test a fresh `tailscale ssh lcnbr@itphlies`
   session. From a collaborator's client, test their own account and a Codex
   account, then verify another person's account is rejected. Repeat for any
   other shared server. No host rebuild, reboot, or agent restart is required.

Sources:

- [Tailscale policy syntax](https://tailscale.com/docs/reference/syntax/policy-file)
- [SSH policy tests](https://tailscale.com/docs/reference/syntax/policy-file#ssh-tests)
- [Tailscale SSH](https://tailscale.com/docs/features/tailscale-ssh)
- [Tag ownership](https://tailscale.com/docs/features/tags)
