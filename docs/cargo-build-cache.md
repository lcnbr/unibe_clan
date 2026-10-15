# itphlies Rust build caches

Every account's Home Manager flake imports the local `cargo-build-cache.nix`
companion. This manages only Cargo's user-level `build.build-dir`; it does not
install or upgrade a compiler, set `CARGO_TARGET_DIR`, change `CARGO_HOME`, edit
project files, migrate old targets, or start automatic cache deletion.

Cargo >= 1.91 places intermediate compiler artifacts in:

```
/common/build-cache/<account>/{workspace-path-hash}/
```

Cargo expands the template from the workspace manifest's canonical path. Each
checkout/jj workspace gets its own cache; workspace member crates share it;
switching revisions in the same directory reuses it. Moving a checkout changes
its hash. Final executables and documentation keep their usual `target/` paths.

The cache is a separate child ZFS dataset, `zroot/local/common/build-cache`,
with `com.sun:auto-snapshot=false`, `devices=off`, `setuid=off`, and `overlay=off`.
The additive `cargo-build-cache.service` checks the exact parent and cache
mounts before preparing a root-owned mode-0755 volume and owner-only mode-0700
account directories. It refuses symlinks, mount collisions, nonempty covered
directories, and unexpected existing ownership/permissions. It never destroys
datasets, moves targets, or recursively changes account files.

Only reproducible outputs belong here. Keep source, inputs, research results
and any executables that must survive cache cleanup in the snapshotted project
tree. A cold first build can temporarily increase storage use while old target
artifacts and their snapshots remain. Existing snapshot-held blocks are not
freed by changing future output locations. Cache bytes are outside home quotas;
there are currently no new cache quotas or automatic expiration rules.

Because it is a child dataset, its usage rolls into the `/common` dataset's
total. The existing Duc index deliberately does not cross filesystem boundaries,
so its directory breakdown does not index this separate cache dataset. Do not
remove the scanner's filesystem-boundary protection to hide that distinction.

## Local configuration and overrides

The module is stored inside each standalone Home Manager flake so pure
evaluation does not depend on an absolute `/etc` import. Managed Codex accounts
also receive it through the system's Home Manager integration. New itphlies
starters receive the same companion; other hosts receive a no-op companion.
No project `.cargo/config.toml`, `.envrc`, `flake.nix`, source or ignore file is
modified. Only infrastructure/personal Home Manager configuration changes.
Managed accounts' default `nh home switch` uses their self-contained deployed
local flake, so it cannot silently drop the policy by reading an older shared
working copy. Personal-flake rollout applies only the Cargo file, not unrelated
packages. Its small Home Manager files artifact is pinned in
`/nix/var/nix/gcroots/itphlies-cargo-build-cache/<account>` until normal Home
Manager adoption; no project cache itself is a garbage-collection root.

The module uses a default that users can override in their Home Manager config:

```nix
unibe.cargoBuildCache.buildDirectory = "/another/local/cache";
```

Set `unibe.cargoBuildCache.enable = false` before managing a custom Cargo config
with `programs.cargo` or another module. The tiny generated config intentionally
does not require a TOML formatter or pull compiler dependencies from old pins.

Keep the normal `CARGO_HOME`. Project recipes intentionally using a different
Cargo home do not read this user config and remain isolated. Cargo older than
1.91 does not implement `build.build-dir`; do not silently replace pinned
toolchains to enable this feature. Do not set one global `CARGO_TARGET_DIR`
across projects as a workaround: that moves final binaries and can break scripts.

## Audit boundary (2026-10-15)

The bounded audit inspected 652 Cargo manifest/root candidates (including nested
crates and scratch trees, not 652 distinct active projects), root Cargo and
toolchain configuration, flake lock pins and representative host-side scripts.
Concrete project pins checked were Cargo 1.94.0--1.98.1; explicit toolchain
files included pyamplicol 1.97.1 and hyperbolica 1.96.0. Cargo.toml `rust-version`
is a minimum supported version, not evidence of the actual compiler in use.

Valentin's personal rustup Cargo 1.89 is intentionally preserved as an exception
by the administrator's choice. A concurrent, separate update changed his profile
Cargo to 1.98.0 during this rollout; those edits were preserved rather than
overwritten, and his old rustup toolchain remains unchanged. Zeno has rustup
Cargo 1.92 and Home Manager Cargo 1.98.1. The other accounts normally obtain Cargo
from project development shells.

Pyamplicol's isolated/offline just recipes intentionally override both
`CARGO_HOME` and `CARGO_TARGET_DIR`; those do not inherit this setting. The
checked gammaloop launchers rely on final `target/<profile>/gammaloop` binaries,
which retain their paths. Temporary-workspace recipes get different cache hashes
and may reuse fewer intermediates. No arbitrary research-script compatibility
guarantee is implied by the bounded audit.

## Rollout verification

All 26 accounts passed exact Cargo config, immutable-store link, companion
import, ownership and private cache-directory checks. The 15 personal flakes
received only the companion/import and generated Cargo file, not full profile
activation. Their original flakes were backed up beside the live files. NFink's
approved lock repair changed only the stale local input's hash and timestamp;
package and toolchain pins were preserved.

Real config-only evaluation passed for lcnbr, Zeno, NFink and codex-4. Tiny
offline builds under lcnbr and codex-4 used their actual Cargo homes and proved
distinct intermediate caches for separate checkouts while keeping normal final
`target/debug` binaries. Synthetic tests also covered Cargo 1.92 and the fact
that Cargo 1.89 silently ignores the new key. No real project was rebuilt.

A pre-existing missing comma in codex-2's Claude settings initially interrupted
its Home Manager activation. With explicit approval, only that comma was added;
all settings and mode 0600 were verified unchanged. The original remains at
`/home/codex-2/.claude/settings.json.before-cargo-cache-json-repair-20261015`.
The full system activation subsequently completed successfully with no failed
services. No agent restart or reboot was requested or performed.

Sources: [Cargo build directories](https://doc.rust-lang.org/cargo/reference/build-cache.html),
[Cargo configuration](https://doc.rust-lang.org/cargo/reference/config.html#buildbuild-dir),
[OpenZFS properties](https://openzfs.github.io/openzfs-docs/man/master/7/zfsprops.7.html).
