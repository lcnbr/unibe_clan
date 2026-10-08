pkgs:
# Pin the official binary independently of the host's nixpkgs release while
# retaining nixpkgs' wrapper, runtime dependencies, and install checks.
pkgs.claude-code.override {
  manifest = builtins.fromJSON (builtins.readFile ./claude-code-manifest.json);
}
