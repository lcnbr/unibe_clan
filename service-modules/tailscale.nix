# Global access policy: ../tailscale/policy.json (validated by the flake check).
# Applying that tailnet-wide policy is manual, never part of peer activation.
{
  _class = "clan.service";
  manifest.name = "tailscale";
  manifest.description = "Tailscale mesh VPN";

  roles.peer = {
    description = "Tailscale peer";
    perInstance = { ... }: {
      nixosModule = {config, ...}: {
        services.tailscale.enable = true;
        services.tailscale.authKeyFile =
          config.clan.core.vars.generators.tailscale-auth-key.files.auth-key.path;
        services.tailscale.extraUpFlags = ["--ssh"];
        networking.firewall.allowedUDPPorts = [config.services.tailscale.port];
      };
    };
  };
}
