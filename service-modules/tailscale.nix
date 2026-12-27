# Global access policy: ../tailscale/policy.json (validated by the flake check).
# Applying that tailnet-wide policy is manual, never part of peer activation.
{
  _class = "clan.service";
  manifest.name = "tailscale";
  manifest.description = "Tailscale mesh VPN";

  roles.peer = {
    description = "Tailscale peer";
    perInstance = { ... }: {
      nixosModule = {config, lib, ...}: {
        services.tailscale.enable = true;
        services.tailscale.authKeyFile =
          config.clan.core.vars.generators.tailscale-auth-key.files.auth-key.path;
        services.tailscale.extraUpFlags = ["--ssh"];
        networking.firewall.allowedUDPPorts = [config.services.tailscale.port];

        # tailscaled sizes Go's scheduler to the host CPU count and has no
        # cgroup CPU quota, so on itphlies (384 CPUs) it keeps ~490 mostly idle
        # OS threads. Eight procs still leave WireGuard crypto, DERP, SSH and
        # Funnel plenty of parallelism on every peer. This adds an Environment=
        # line beside the upstream module's PORT and FLAGS entries.
        systemd.services.tailscaled.environment.GOMAXPROCS = lib.mkDefault "8";
      };
    };
  };
}
