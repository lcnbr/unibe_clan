{ pkgs }:
pkgs.runCommand "zfs-user-home-init-test" {
  nativeBuildInputs = [ pkgs.bash pkgs.coreutils pkgs.diffutils pkgs.findutils pkgs.gnused ];
} ''
  bash ${./zfs-user-home-init-test.sh} ${../zfs-user-home-init.sh}
  touch "$out"
''
