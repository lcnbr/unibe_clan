{
  _class = "clan.service";
  manifest.name = "amp-runner";
  manifest.description = "Pinned Amp CLI and private opt-in per-account runners";
  manifest.categories = [ "System" ];
  manifest.readme = builtins.readFile ../docs/amp-runner.md;

  roles.host = {
    description = "Install Amp and opt-in user runner units on itphlies";
    perInstance = { ... }: {
      nixosModule = {
        imports = [ ../modules/amp-runner.nix ];
      };
    };
  };
}
