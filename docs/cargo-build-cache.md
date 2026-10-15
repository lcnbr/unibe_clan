# itphlies Rust build caches

Every account's Home Manager flake imports the local `cargo-build-cache.nix`
companion. This manages only Cargo's user-level `build.build-dir`; it does not
install or upgrade a compiler, set `CARGO_TARGET_DIR`, change `CARGO_HOME`, edit
project files, or migrate old targets. A separate host-level timer prunes the
recognized old intermediates described below.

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
there are currently no new cache quotas. Daily pruning applies only to the
recognized cache artifact classes, not every file under the cache mount.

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

## Daily pruning

`cargo-cache-prune.timer` runs daily at 03:30 **Europe/Zurich**, with up to
15 minutes of fixed randomized delay. It catches up after downtime. The job
runs at nice 19 and idle I/O priority, with a quarter-core CPU quota, a 512 MiB
memory limit and a six-hour timeout. It never overlaps another instance of the
same oneshot service, and a rebuild does not itself restart an active prune.

The cutoff is **48 hours since file modification (mtime)**, not last read:
the dataset has noatime. Each run considers all configured normal accounts,
but only the exact `zroot/local/common/build-cache` mount and recognized Cargo
workspace-hash/profile layouts. It never scans or cleans old project targets,
home directories, snapshots, or the rest of `/common`.

The initial conservative allowlist is:

- Hashed regular compiler outputs in `deps/`.
- Entirely old, native package fingerprint units under `.fingerprint/`.
- Entirely old, finalized incremental sessions with Rust's native marker files.

`build/` outputs (including generated native C/C++ libraries), examples, docs,
tmp, unknown filenames/layouts and working incremental sessions are retained.
This policy may therefore leave some old space in a cache; it is not a blanket
"remove every old directory" operation. Source/VCS markers, unexpected owners,
special files and symlinked entries are refused. Directory descriptors and
Linux mount identities prevent traversing symlinks or nested/bind mounts.

The coordinator inspects process executables, working directories, open files
and mappings globally. Both path and device/inode identities are checked, so
an executing final binary hard-linked outside the cache is protected too.
If process inspection is unavailable, cleanup fails closed. It refreshes the
process snapshot after taking each profile's native Cargo locks. This protects
existing references and synchronizes Cargo builds; like any process snapshot,
it cannot atomically exclude an arbitrary non-Cargo process launched later.

Compatibility lock files (`.cargo-build-lock`, `.cargo-lock`, and
`.cargo-artifact-lock`) are retained permanently. Missing sentinels are created
as the account owner, never by privileged writes into account data, so both old
and new Cargo versions synchronize correctly. Exclusive nonblocking `flock`
locks skip active builds rather than interrupting them. Every unlink is done
after dropping to the owning UID, with fresh age/identity checks. Profile,
checkout, crate and lock roots are not removed. Regeneration happens naturally
on the next Cargo build; the job does not force rebuilds or restart agents.

Inspect the schedule and last result with:

```console
systemctl list-timers cargo-cache-prune.timer
sudo journalctl -u cargo-cache-prune.service
sudo jq . /var/lib/cargo-cache-prune/last-run.json
```

The private last-run JSON contains counts and safety skip reasons; the journal
also has per-profile summaries. A processed profile can contain retained or
skipped entries. Allocated-byte counters describe unlinked file allocations,
not guaranteed physical pool reclamation (hardlinks and shared blocks matter).
Dry-run mode does not create compatibility locks or delete cache files.

Deployment verification on 2026-10-15 passed 45 artifact-safety tests and seven
timer-policy checks. The actual hardened systemd service visited all 26
accounts successfully. An isolated 72-hour-old test artifact was removed while
a running executable accessed through a hardlinked alias outside its profile,
fresh files and unrecognized files were preserved. Only deliberately created
test artifacts were removed; the temporary fixture trees and test process were
subsequently cleaned up. Existing real cache files were too recent to prune.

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
