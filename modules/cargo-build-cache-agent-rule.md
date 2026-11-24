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
