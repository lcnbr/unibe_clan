{
  description = "Home Manager configuration for USERNAME_PLACEHOLDER";

  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs/nixos-unstable";
    home-manager.url = "github:nix-community/home-manager";
    home-manager.inputs.nixpkgs.follows = "nixpkgs";
    codex-nix = {
      url = "github:SecBear/codex-nix";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    {
      nixpkgs,
      home-manager,
      codex-nix,
      ...
    }:
    let
      pkgs = import nixpkgs {
        system = "x86_64-linux";
        config.allowUnfreePredicate =
          package: builtins.elem (nixpkgs.lib.getName package) [ "claude-code" ];
      };
      codexPackage = codex-nix.packages.x86_64-linux.default;
      claudePackage = import ./claude-code.nix pkgs;
    in
    {
      homeConfigurations."USERNAME_PLACEHOLDER" = home-manager.lib.homeManagerConfiguration {
        inherit pkgs;
        modules = [ ./home.nix ];
        extraSpecialArgs = {
          inherit codexPackage claudePackage;
        };
      };

      packages.x86_64-linux = {
        codex-cli = codexPackage;
        claude-code = claudePackage;
      };
    };
}
