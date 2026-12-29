{inputs, ...}: {
  _class = "clan.service";
  manifest.name = "cargo-dyndrv-store";
  manifest.description = "Share Cargo compiler outputs through the system Nix daemon";
  manifest.readme = ''
    Enables content-addressed derivations in the existing multiuser Nix store.
    Clients remain ordinary, untrusted Nix users. Their source snapshots,
    targets, credentials and incremental working state remain per user.
    Compiler outputs and their immutable backing can be reused across users.
    The normal Nix daemon and garbage-collection policy own this store.

    `cargo-dyndrv` and `cargo-dyndrv-worker` are installed system-wide.
    Login sessions export `CARGO_DYNDRV_SHARED_INCREMENTAL=1`, so mounted
    hybrid worktrees of one user share a copy-on-write rustc incremental
    baseline (`shared-incremental/v2/`) and fall back to private incremental
    state whenever sharing cannot be set up safely. Drivers without this
    feature ignore the variable. Login and interactive sessions of enabled
    system shells also default it to `1` when it is unset, so new shells under
    session managers started before a deployment pick it up. An inherited
    value, including `0` or an empty string to opt out, is kept.
  '';

  roles.default = {
    description = "Provide a shared system store for cargo-dyndrv clients";
    perInstance = {...}: {
      nixosModule = {
        config,
        lib,
        pkgs,
        ...
      }: let
        cargoDyndrvPackages = inputs.cargo-dyndrv.packages.${pkgs.stdenv.hostPlatform.system};
        # `-`, not `:-`: an empty value opts out just like `0`.
        sharedIncrementalOrDefault = "\${CARGO_DYNDRV_SHARED_INCREMENTAL-1}";
        defaultSharedIncremental = ''
          export CARGO_DYNDRV_SHARED_INCREMENTAL="${sharedIncrementalOrDefault}"
        '';
      in {
        nix.settings.experimental-features = lib.mkAfter ["ca-derivations"];
        assertions = [
          {
            assertion = config.nix.settings.sandbox == true;
            message = "The shared cargo-dyndrv store requires Nix sandboxing.";
          }
        ];

        environment.systemPackages = [
          cargoDyndrvPackages.cargo-dyndrv
          cargoDyndrvPackages.cargo-dyndrv-worker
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
        environment.sessionVariables = {
          GAMMALOOP_DYNDRV_STORE_CONFIG = "/etc/cargo-dyndrv/store.json";
          # Per-user copy-on-write shared rustc incremental baseline across
          # mounted hybrid worktrees (v2/ layout, private fallback). Drivers
          # without the feature ignore it.
          CARGO_DYNDRV_SHARED_INCREMENTAL = "1";
        };

        # NixOS copies session variables into /etc/set-environment as
        # unconditional exports, which would overwrite an inherited opt-out in
        # shells started without an initialized environment. Only default the
        # variable there; PAM keeps the literal `1` from above, since pam_env
        # does not understand shell expansions.
        environment.variables.CARGO_DYNDRV_SHARED_INCREMENTAL =
          lib.mkForce sharedIncrementalOrDefault;

        # Session variables only reach new sessions. Long-lived tmux servers,
        # lingering user managers and similar parents pass on their old,
        # already initialized environment, so /etc/set-environment is skipped.
        # Default the variable in login and interactive sessions of enabled
        # system shells too, again keeping any inherited value.
        environment.loginShellInit = defaultSharedIncremental;
        environment.interactiveShellInit = defaultSharedIncremental;
      };
    };
  };
}
