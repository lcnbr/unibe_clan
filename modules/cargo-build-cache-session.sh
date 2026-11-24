# Sourced from /etc/set-environment after the session variables are exported.
# A shell started without USER (for example `env -i bash -l`) would otherwise
# point Cargo at the root-owned cache volume itself. Resolve the account name,
# or drop the variable so ~/.cargo/config.toml still applies.
if [ "${CARGO_BUILD_BUILD_DIR-}" = "@cacheRoot@//{workspace-path-hash}" ]; then
  if cargo_cache_user=$(@id@ -un 2>/dev/null) && [ -n "$cargo_cache_user" ]; then
    export CARGO_BUILD_BUILD_DIR="@cacheRoot@/$cargo_cache_user/{workspace-path-hash}"
  else
    unset CARGO_BUILD_BUILD_DIR
  fi
  unset cargo_cache_user
fi
