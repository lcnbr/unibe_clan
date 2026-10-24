{
  _class = "clan.service";
  manifest.name = "cargo-dyndrv-store";
  manifest.description = "Share Cargo compiler outputs through the system Nix daemon";
  manifest.readme = ''
    Enables content-addressed derivations in the existing multiuser Nix store.
    Clients remain ordinary, untrusted Nix users. Their source snapshots,
    targets, credentials and incremental working state remain per user.
    Compiler outputs and their immutable backing can be reused across users.
    The normal Nix daemon and garbage-collection policy own this store.
  '';

  roles.default = {
    description = "Provide a shared system store for cargo-dyndrv clients";
    perInstance = {...}: {
      nixosModule = {
        config,
        lib,
        ...
      }: {
        nix.settings.experimental-features = lib.mkAfter ["ca-derivations"];
        assertions = [
          {
            assertion = config.nix.settings.sandbox == true;
            message = "The shared cargo-dyndrv store requires Nix sandboxing.";
          }
        ];

        # Root owns the common mount point; each client binds its own private
        # stage over it in an unprivileged mount namespace. Equal logical paths
        # allow byte-identical requests from different UIDs to share outputs.
        systemd.tmpfiles.rules = [
          "d /build 0755 root root -"
          "d /build/cargo-dyndrv 0755 root root -"
        ];
        environment.etc."cargo-dyndrv/store.json".text = builtins.toJSON {
          version = 1;
          store_mode = "system";
          logical_root = "/build/cargo-dyndrv";
        };
        environment.sessionVariables.GAMMALOOP_DYNDRV_STORE_CONFIG = "/etc/cargo-dyndrv/store.json";
      };
    };
  };
}
