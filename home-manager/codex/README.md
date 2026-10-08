# Shared Codex homes

`home.nix` is the common Home Manager source for the ten `codex*` accounts
on itphlies. The deployed shared checkout is `/common/nix/clan`, so every user
in the `users` group can edit:

```text
/common/nix/clan/home-manager/codex/home.nix
```

`nh home switch` automatically selects the caller's entry from the shared
flake and updates that account. A Clan/NixOS deployment applies the same source
to all ten accounts. The `.codex` authentication directory is intentionally
outside Home Manager and is never copied into the repository.

## Updating Codex

The CLI and code-mode host come from the `SecBear/codex-nix` input. Both the
Clan deployment and the standalone Home Manager flake pin that input, so update
the two locks together from the shared workspace:

```console
cd /common/nix/clan
nix develop path:. -c just update-codex
```

Review and build the resulting change before running
`nix develop path:. -c just update-phlies`. The dashboard deliberately keeps an
explicit tested Codex version in `service-modules/codex-usage-dashboard.nix`;
bump it only after validating the new CLI's app-server protocol.

## Claude Code and Remote Control

All ten accounts also receive the pinned `claude-code` package. Its native
binary and runtime dependencies live in the shared Nix store, not ten copies
in the users' home quotas. Nix manages updates; Claude's self-updater is off.

Activation merges `"remoteControlAtStartup": true` into each account's writable
`~/.claude/settings.json`, preserving all other settings. An existing file is
backed up once as `settings.json.before-claude-remote-control`. Malformed JSON,
symlinks, or files owned by a different user are rejected without replacing
the settings. Authentication, permissions, workspace trust, and the one-time
Remote Control confirmation are not automatically approved or changed.

Each account must sign in separately with an eligible Claude subscription:

```console
claude auth login
cd /path/to/your/project
claude
```

Accept the workspace-trust and Remote Control confirmation when prompted.
Interactive sessions then auto-connect; they appear in that login's session
list at <https://claude.ai/code> and in the Claude mobile app. To start a
dedicated server instead, run `claude remote-control` from a trusted project
directory and keep the process running, for example inside `zellij`.

Remote Control uses outbound HTTPS only; no inbound port or SSH tunnel is
needed. API keys and inference-only `claude setup-token` tokens cannot enable
Remote Control. Team/Enterprise owners must also enable it in the organization
settings. A project-level `remoteControlAtStartup: false` can opt that project
out. See the [official Remote Control documentation](https://code.claude.com/docs/en/remote-control).

Build one standalone activation with:

```console
nix build path:./home-manager/codex#homeConfigurations.codex.activationPackage
```

A Clan deployment activates the same module for all ten accounts; no restart
of existing Codex sessions is necessary.
