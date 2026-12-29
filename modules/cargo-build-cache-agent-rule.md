# Rust builds on itphlies

Cargo intermediates (`deps`, `incremental`, build-script output, fingerprints)
belong in the non-snapshotted cache `/common/build-cache/<user>/{workspace-path-hash}`,
never in project trees under `/shared`, `/home` or `/common`. Login sessions
export `CARGO_BUILD_BUILD_DIR` for this, and `~/.cargo/config.toml` sets the same
`build.build-dir`.

- Do not set, change or unset `CARGO_BUILD_BUILD_DIR`, pass `--build-dir`, or put
  `build-dir` in a project `.cargo/config.toml`.
- A separate `CARGO_HOME` (offline or vendored registries) is fine; leave
  `CARGO_BUILD_BUILD_DIR` as exported.
- To keep final outputs apart (benchmarks, per-commit comparisons), set only
  `CARGO_TARGET_DIR`. It moves binaries, not intermediates.
- Do not copy or seed `target/` directories between checkouts. Keep results, logs
  and evidence outside `target/`: its Cargo intermediate subdirectories are
  deleted as disposable build output.
- Existing project code that builds inside a temporary directory and deletes it
  on exit is fine.
- For single-pass, throwaway, CI-like or benchmark builds, set
  `CARGO_INCREMENTAL=0`. Incremental state is most of the cache (about 85%)
  and is wasted on one-off checkouts.
- Login sessions export `CARGO_DYNDRV_SHARED_INCREMENTAL=1`, so iterative
  `cargo-dyndrv` multi-worktree development shares a copy-on-write per-user
  incremental baseline. Leave it enabled unless debugging incremental issues.

# Storage and workspace hygiene on itphlies

- `/common/build-cache/$USER/` holds Cargo intermediates only. Never put
  checkouts, scripts, durable data, VCS or source markers (`.git`, `.jj`, `.hg`,
  `.svn`, `Cargo.toml`, `Cargo.lock`) or special files (sockets, FIFOs) there:
  they block whole-tree pruning while present, and profile pruning can still
  delete eligible build artifacts in the same tree.
- Keep `target/` strictly rebuildable: never store review evidence, logs,
  benchmark captures, certificates, virtualenvs or site previews in it.
- Clean up temporary checkouts and worktrees you created once finished
  (`jj workspace forget` and remove the directory, or `git worktree remove`),
  only after verifying no unique tracked, untracked or ignored work remains and
  no other process is using them. Do not remove pre-existing or user-owned
  worktrees unless explicitly asked.
- If your account has `resstore` access, archive large (over 10 GiB) completed,
  cold datasets approved for `resstore` group sharing to
  `/shared/itp_localunitaritydata/archive/$USER/`, and verify checksums before
  removing the originals. Keep originals if the archive store is unavailable,
  and never put secrets or private configuration there.
