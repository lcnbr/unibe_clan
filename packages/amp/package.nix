{ pkgs }:
let
  ampPkgs = import pkgs.path {
    system = pkgs.stdenv.hostPlatform.system;
    config.allowUnfreePredicate = package: pkgs.lib.getName package == "amp-cli";
  };
  pin = builtins.fromJSON (builtins.readFile ./version.json);
  source = pkgs.fetchurl {
    url = "https://static.ampcode.com/cli/${pin.version}/amp-${pin.platform}.gz";
    hash = pin.archiveHash;
  };
in
ampPkgs.amp-cli.overrideAttrs (old: {
  version = pin.version;
  src = source;
  # Retain nixpkgs' runtime wrapper, patchelf and version checks. Verify the
  # vendor's raw binary checksum before patchelf changes the installed ELF.
  postInstall = (old.postInstall or "") + ''
    printf '%s  %s\n' ${pkgs.lib.escapeShellArg pin.binarySha256} "$out/libexec/amp-cli/amp" \
      | sha256sum --check --status
  '';
  passthru = (old.passthru or { }) // {
    sources = { x86_64-linux = source; };
  };
  meta = old.meta // { platforms = [ "x86_64-linux" ]; };
})
