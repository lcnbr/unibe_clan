# Canonical tailnet policy

`../tailscale/policy.json` is the only authoritative tailnet policy in this
repository. It replaces the older `docs/tailscale-policy.json` draft. It is
strict JSON, accepted by Tailscale's HuJSON policy editor. Keep this repository
private: the policy contains users' email addresses and access relationships.

## Provenance and scope

The baseline is the complete JSON supplied by the administrator on
2026-10-20, including the other agent's access changes. The source attachment
before import had SHA-256:

```text
bdc75e612993dda7e928e0146241f42fb011a15496d7f6341483e87be5299762
```

All original ACLs, SSH rules, node attributes, tag owners, and SSH assertions
are preserved. The runtime additions are the explicitly authorized `anders`
grants for `aellerthomsen@gmail.com`, `lcnbr@github` (Lucien), and
`valentin.hirschi@gmail.com` (Valentin). The original personal-account rules
remain unchanged; the dedicated `anders` rule lists those three identities.
Lucien and Valentin's existing SSH tests now accept `anders`; all other
existing named-member tests deny it. A new Anders test accepts only `anders`
and denies other non-dummy accounts. Dummies remain role-dependent, rather
than adding a fixed Anders dummy denial.

This file is tailnet-wide, not a host's NixOS SSH configuration. The shared
server rules target `tag:itppeach`, which itphlies currently carries; they apply
to every device carrying that tag. A policy grant never creates a Unix account.
Anders exists on itphlies only. `autogroup:self` remains unchanged for people's
own untagged devices; it does not grant root access to tagged shared servers.

## Preserved access

Shared `codex` and `codex-1` through `codex-4` access is limited to these seven
named identities, not all tailnet members:

- `lcnbr@github`
- `benruijl@github`
- `valentin.hirschi@gmail.com`
- `n.fink@bluewin.ch`
- `seppanenkaapo@gmail.com`
- `zeno.ca@gmail.com`
- `SecretGmG@github`

The personal/project grants below are in addition to that shared Codex access
where eligible. The deliberate cross-account grants from the supplied policy
have not been reduced to an older own-account-only draft.

| Tailscale identity | Personal/project Unix accounts |
| --- | --- |
| `lcnbr@github` | `lcnbr`, `ben`, `vhirschi`, `external`, `anders` |
| `benruijl@github` | `ben`, `vhirschi`, `lcnbr` |
| `valentin.hirschi@gmail.com` | `vhirschi`, `external`, `ben`, `lcnbr`, `lattice`, `anders` |
| `n.fink@bluewin.ch` | `nfink` |
| `seppanenkaapo@gmail.com` | `kaapo` |
| `zeno.ca@gmail.com` | `zeno` |
| `SecretGmG@github` | `cedric` |
| `kaelingre@gmail.com` | `external` |
| `lukas.simon125@gmail.com` | `external` |
| `erdissshaw@gmail.com` | `external` |
| `45grrj4j8m@privaterelay.appleid.com` | `lattice` |
| `aellerthomsen@gmail.com` | `anders` |

`codex-dummy-0` through `codex-dummy-5` are available only through the
`autogroup:owner` / `autogroup:admin` rule, not ordinary member, Network admin,
or Billing admin roles. These are Tailscale roles, not Unix sudo groups.
Anders is not added to the shared Codex allowlist or given Unix sudo access.
Only the three identities listed above can use `anders`; an administrative
role alone does not grant access to that account. Connecting as `anders`
allows Lucien and Valentin to act with that account's permissions and access
its files, including any credentials stored there.

The unrestricted network ACL and both Funnel node-attribute entries are
unchanged. These SSH rules restrict Tailscale SSH, not ordinary OpenSSH keys,
Unix permissions, sudo, or shared `/common` data. No root or mercury login is
granted on tagged servers. Tag ownership remains `autogroup:admin`.

## Offline validation

From the checkout containing the canonical policy, run:

```console
nix run path:.#tailscale-policy-check
nix build path:.#checks.x86_64-linux.tailscale-policy
```

The first command checks the canonical file (or one explicit JSON argument).
The second additionally runs the validator's regression tests. The flake
also exports this check for Linux ARM64 and Apple Silicon macOS. The pinned
Nixpkgs release no longer supports Intel macOS. `just check-tailscale-policy`
is a convenience wrapper for the first command.

The checker has no networking, credential lookup, or deployment code. Nix may
fetch its pinned build dependencies on first use; the check itself runs offline
in the Nix sandbox. It verifies:

- Strict JSON, including duplicate-key and non-standard constant rejection.
- The supported policy structure and explicit tagged-server username grants.
- Granted usernames against the itphlies account list.
- Every embedded SSH assertion, using synthetic ordinary-member identities.
- Anders's own-account-only grant and denials for other configured accounts.
- Required `anders` access for Anders, Lucien, and Valentin, with all other
  identities and role-based Anders grants rejected.
- The seven-person shared Codex allowlist and admin/owner-only dummy access.

This is deliberately a limited repository-specific model, not Tailscale's
policy compiler. Unsupported matchers, actions, and fields fail with an error
instead of being silently interpreted. Extend the model and tests deliberately
before adopting new syntax. It does not discover live identities or roles,
simulate the network ACL, or establish that a user/device can actually connect.
Always perform authoritative Tailscale validation before a manual policy save.

`sshTests` are validation assertions, not runtime deny rules. The supplied
external/lattice tests contain fixed dummy-account denials; those assertions
can fail if those identities later become Owner/Admin. They are preserved
from the baseline, not silently rewritten. Local named-user fixtures assume
ordinary members, with separate synthetic role checks for the dummy rules.

## Manual deployment only

Nothing uploads or applies this policy automatically. There is no deployment
service, activation hook, timer, CI apply job, or write-capable API wrapper.
`clan machines update` and NixOS rebuilds continue to configure Tailscale peers
but do not change the global policy from this file. The existing peer auth key
is only for enrollment and is not repurposed for policy management.

To apply a reviewed change manually:

1. Run both offline checks above and review the policy diff.
2. Compare with the current policy in Tailscale's admin console. Reconcile any
   newer external edits instead of overwriting them with an older checkout.
3. Keep an independently authenticated administrative session open and save a
   private copy of the current live policy for rollback.
4. Paste the entire canonical JSON into the access-control editor. Inspect
   Tailscale's validation and all `sshTests` before saving. The authoritative
   validator may require that Anders's identity has joined the tailnet first.
5. From Anders's client, test `tailscale ssh anders@itphlies`; verify a different
   personal account is denied. Verify Lucien and Valentin can also connect as
   `anders`, while another ordinary member cannot. Check existing allowed
   human and shared Codex logins and admin/non-admin dummy access from the
   appropriate identities.

Saving the policy changes live access. No host rebuild, reboot, or agent
restart is required. Anders's local account and profile are already deployed;
the three new Tailscale SSH grants remain pending until an administrator saves
them.

If API/GitOps deployment is added later, use a separately approved, scoped
policy-management credential stored via Clan secrets or the CI secret store,
never plaintext in the policy. Deployment remains manual until explicitly changed.

Sources:

- [Tailscale policy syntax](https://tailscale.com/docs/reference/syntax/policy-file)
- [SSH policy tests](https://tailscale.com/docs/reference/syntax/policy-file#ssh-tests)
- [Tailscale GitOps](https://tailscale.com/docs/integrations/github/gitops)
