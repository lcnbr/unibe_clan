{ pkgs }:
let
  # Names only: importing the account list does not force its SSH-key fetches.
  configuredUsers = map (user: user.name) (import ../user-lists/itphlies.nix).users;
  configuredUsersFile = pkgs.writeText "itphlies-policy-users.json" (builtins.toJSON configuredUsers);
  policyCheck = pkgs.runCommand "tailscale-policy-test" {
    nativeBuildInputs = [ pkgs.python3 ];
  } ''
    export PYTHONDONTWRITEBYTECODE=1
    python3 -B ${./validate.py} ${./policy.json} --users-file ${configuredUsersFile}
    python3 -B -m unittest discover -s ${./.}/tests -v
    touch "$out"
  '';
  checker = pkgs.writeShellApplication {
    name = "check-tailscale-policy";
    text = ''
      if (( $# > 1 )); then
        printf 'Usage: check-tailscale-policy [policy.json]\n' >&2
        exit 2
      fi
      exec ${pkgs.python3}/bin/python3 -B ${./validate.py} \
        "''${1:-${./policy.json}}" --users-file ${configuredUsersFile}
    '';
    meta.description = "Offline-only repository Tailscale policy checks; never deploys";
  };
in
checker.overrideAttrs (old: {
  passthru = (old.passthru or {}) // { tests.policy = policyCheck; };
})
