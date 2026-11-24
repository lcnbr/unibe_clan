{
  _class = "clan.service";
  manifest.name = "resstore";
  manifest.description = "Mount the UniBE local unitarity research share";

  roles.client = {
    description = "Grant local group members access to the research share";
    interface = {lib, ...}: {
      options.members = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        description = "Local users with read and write access to itp_localunitaritydata.";
      };
    };
    perInstance = {settings, ...}: {
      nixosModule = {config, ...}: {
        users.groups.resstore.members = settings.members;

        clan.core.vars.generators.resstore = {
          prompts.username.description = "CAMPUS account for the research share";
          prompts.password = {
            description = "CAMPUS password for the research share";
            type = "hidden";
          };
          files.credentials = {
            secret = true;
            mode = "0400";
          };
          script = ''
            printf 'username=%s\npassword=%s\ndomain=CAMPUS\n' \
              "$(cat "$prompts/username")" "$(cat "$prompts/password")" > "$out/credentials"
          '';
        };

        # CIFS with nounix shows every file as root-owned, so non-root chmod
        # fails with EPERM (breaking git's config.lock handling). `noperm`
        # skips client-side permission checks; access stays restricted to the
        # resstore group by mounting below a local root:resstore 0750 parent.
        systemd.tmpfiles.rules = [
          "d /shared/.resstore 0750 root resstore -"
          "L /shared/itp_localunitaritydata - - - - /shared/.resstore/itp_localunitaritydata"
        ];

        # forceuid makes every repo on the share look root-owned to git.
        programs.git.enable = true;
        programs.git.config = [
          {
            safe.directory = [
              "/shared/.resstore/itp_localunitaritydata/*"
              "/shared/itp_localunitaritydata/*"
            ];
          }
        ];

        fileSystems."/shared/.resstore/itp_localunitaritydata" = {
          device = "//resstore.unibe.ch/itp_localunitaritydata";
          fsType = "cifs";
          options = [
            "credentials=${config.clan.core.vars.generators.resstore.files.credentials.path}"
            "vers=3"
            "uid=0"
            "gid=resstore"
            "forceuid"
            "forcegid"
            "nounix"
            "noperm"
            "file_mode=0660"
            "dir_mode=0770"
            "nosuid"
            "nodev"
            "noexec"
            "_netdev"
            "nofail"
            "x-systemd.automount"
            "x-systemd.mount-timeout=30s"
          ];
        };
      };
    };
  };
}
