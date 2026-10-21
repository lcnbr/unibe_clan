# Amp on itphlies

The Clan `amp-runner` instance installs the pinned Amp CLI for every account on
itphlies. The pin is `packages/amp/version.json`; nixpkgs and other agent pins
are unchanged. This is `amp-cli`, not the unrelated `amp` text editor package.
The wrapper sets `AMP_SKIP_UPDATE_CHECK=1`, so Nix manages updates, including
runner updates. Personal Amp settings and credentials are not overwritten.

## Per-account runners

Each normal user gets a private `/shared/<user>/amp` workspace and access to
the opt-in `amp-runner.service` user unit. Its runner name is `itphlies-<user>`
(underscores in future usernames become hyphens; collisions are rejected).
Accounts, sign-ins, and runner identities are not shared or copied between users.

As the intended Unix user:

```console
amp login
systemctl --user daemon-reload
systemctl --user enable --now amp-runner.service
systemctl --user status amp-runner.service
journalctl --user -u amp-runner.service -n 30 --no-pager
```

Authenticate in your own browser with your own Amp account. Never paste tokens
into this repository, the Nix store, unit files, or chat. Credentials remain in
the account's private Amp state. Installing the CLI does not authenticate an
account, consume inference credits, share a runner, or register a live runner.
Runner services are initially disabled; users explicitly opt in after login.

For a runner that survives logout and starts on boot, an administrator can
enable lingering for that specific account after it opts in:

```console
sudo loginctl enable-linger USERNAME
```

No additional lingering is enabled automatically. `codex` already has lingering
for its separately configured Claude service. For other accounts, a normal
user manager can stop after logout unless lingering is enabled.

The runner starts only in the selected user's `/shared/<user>/amp`, using
`--no-serve-cwd --dir` explicitly. Use `amp runner dirs add /another/project`
if you deliberately want additional starting directories. This is not needed
to let a running agent navigate to other paths it can already access.

## Security boundary

Served directories select where new threads start; they are **not a sandbox**.
Amp can execute commands and access files with the runner account's permissions,
including its credentials and shared files. Amp tools do not request approval
by default. In particular, administrative accounts such as `lcnbr` carry much
more authority than an ordinary project account. Enable their runners only if
you trust Amp with that account and its accessible data. `NoNewPrivileges` is
defense in depth, not a claim of complete isolation from a privileged account.

The provided unit does not opt users into runner sharing, a remote terminal or
desktop, browser/network sharing, or cloud Secrets & Env Vars injection. It
preserves personal and workspace settings, which can independently enable
features such as `amp.runner.env.enabled`; review those before starting a runner.
It opens no additional firewall ports and
does not alter SSH/Tailscale policy or existing Codex/Claude sessions. Any later
runner sharing must be an explicit, separately reviewed action.

The launcher refuses root/system users, unknown identities, mismatched home
mounts, symlinked/foreign-owned workspaces, and incorrect working directories.
Workspaces must remain mode `0700`. They use the existing `/shared` dataset;
no new quotas, datasets or retention rules are introduced.

## Checks and updates

```console
nix build path:.#amp-cli
nix build path:.#checks.x86_64-linux.amp-runner-module
```

Run `amp --version` to verify the installed version. Package builds verify the
fixed archive hash, the publisher's raw executable checksum before patching,
and the CLI's version using an isolated home. No sign-in or live runner is
required for these checks.

When updating, review the versioned official release and update both archive
and raw-binary hashes in `packages/amp/version.json`. Review the local flake
diff and build/tests before deployment. Active runners should be restarted
only when their work can be interrupted; package installation itself is not
permission to interrupt users' active work.

Sources:

- [Amp CLI and sign-in](https://ampcode.com/docs/cli)
- [Runners, directory selection and sharing](https://ampcode.com/docs/cli/runners)
- [Configuration and updater controls](https://ampcode.com/docs/cli/settings)
- [Default tool permissions](https://ampcode.com/news/neo)
