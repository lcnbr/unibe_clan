{
  pkgs,
  home-manager,
  codexPackage,
}:
let
  inherit (pkgs) lib;
  # Match the standalone flake's narrowly scoped unfree permission. Evaluation
  # must not depend on the evaluator's global nixpkgs configuration.
  starterPkgs = import pkgs.path {
    system = pkgs.stdenv.hostPlatform.system;
    config.allowUnfreePredicate = package: builtins.elem (lib.getName package) [ "claude-code" ];
  };
  claudePackage = import ../../home-manager/codex/claude-code.nix starterPkgs;
  home = home-manager.lib.homeManagerConfiguration {
    pkgs = starterPkgs;
    modules = [ ../default-standalone-home.nix ];
    extraSpecialArgs = { inherit codexPackage claudePackage; };
  };
  config = home.config;
  namedPackages = name: builtins.filter (package: (package.pname or "") == name) config.home.packages;
  packageDrvs = builtins.map (package: package.drvPath) config.home.packages;
  privateAgentFiles = lib.filterAttrs (
    _: file:
    let
      target = lib.removePrefix "${config.home.homeDirectory}/" file.target;
    in
    builtins.any (directory: target == directory || lib.hasPrefix "${directory}/" target) [
      ".codex"
      ".claude"
    ]
  ) config.home.file;
  starterFlake = import ../default-standalone-flake.nix;
  managedFlake = import ../../home-manager/codex/flake.nix;
  manifest = builtins.fromJSON (builtins.readFile ../../home-manager/codex/claude-code-manifest.json);
  checks = [
    {
      name = "starter and managed flake input definitions agree";
      assertion = starterFlake.inputs == managedFlake.inputs;
    }
    {
      name = "exactly one Codex package comes from the pinned flake";
      assertion =
        builtins.length (namedPackages "codex") == 1 && builtins.elem codexPackage.drvPath packageDrvs;
    }
    {
      name = "exactly one Claude package uses the shared pinned manifest";
      assertion =
        builtins.length (namedPackages "claude-code") == 1
        && builtins.elem claudePackage.drvPath packageDrvs
        && claudePackage.version == manifest.version;
    }
    {
      name = "starter does not manage Codex or Claude private state";
      assertion = privateAgentFiles == { };
    }
    {
      name = "starter does not start background Claude remote control";
      assertion =
        !(config.systemd.user.services ? claude-remote-control)
        && !(config.home.activation ? configureClaudeRemoteControl);
    }
    {
      name = "full Home Manager activation evaluates successfully";
      # Force assertions and the complete activation derivation, but do not
      # make its package closure an input of this inexpensive regression test.
      assertion = builtins.isString home.activationPackage.drvPath;
    }
  ];
  failures = builtins.filter (check: !check.assertion) checks;
  summary = builtins.toJSON {
    passed = builtins.map (check: check.name) checks;
    codexVersion = codexPackage.version;
    claudeVersion = claudePackage.version;
  };
in
assert lib.assertMsg (failures == [ ]) (
  "Home Manager starter regressions: " + lib.concatMapStringsSep "; " (check: check.name) failures
);
pkgs.runCommand "home-manager-starter-test" { } ''
  printf '%s\n' ${lib.escapeShellArg summary} > "$out"
''
