# itphlies: physical RAM pages reported by EDAC, refreshed on 2026-10-14.
# Controller MC1, csrow 0, channel 8; firmware DIMM locator P1ML0.
# Retain the original 2026-09-21 pages and add 16 pages from this boot's logs.
# These 33 pages reserve 132 KiB before the kernel can allocate them.
#
# EDAC reports page-frame numbers. The byte addresses below are PFN * 4096,
# not the raw AMD machine-check Error Addr (which requires address translation).
# Keep this list with this host's current memory layout. Review/remove it after
# replacing the DIMM or changing firmware/memory layout.
#
# A NixOS rebuild installs these parameters for the next boot; switching the
# running system alone does not retire pages already in use.
# https://docs.kernel.org/admin-guide/kernel-parameters.html (memmap=nn$ss)
{config, ...}: let
  physicalPages = [
    "0xf527bc9000"
    "0xf5285c5000"
    "0xf5285c9000"
    "0xf5285d1000"
    "0xf5285d5000"
    "0xf5285dd000"
    "0xf5285e1000"
    "0xf5285e9000"
    "0xf5285ed000"
    "0xf5285f5000"
    "0xf5285f9000"
    "0xf528601000"
    "0xf528605000"
    "0xf52860d000"
    "0xf528611000"
    "0xf528619000"
    "0xf52861d000"
    "0xf528625000"
    "0xf528629000"
    "0xf528631000"
    "0xf528635000"
    "0xf52863d000"
    "0xf528641000"
    "0xf528649000"
    "0xf52864d000"
    "0xf528655000"
    "0xf528659000"
    "0xf528661000"
    "0xf528665000"
    "0xf52866d000"
    "0xf528671000"
    "0xf528679000"
    "0xf52867d000"
  ];
in {
  assertions = [
    {
      assertion = config.networking.hostName == "itphlies";
      message = "The P1ML0 memory exclusions apply only to itphlies.";
    }
    {
      assertion = builtins.all (address: builtins.match "0x[0-9a-f]+000" address != null) physicalPages;
      message = "Memory exclusions must be hexadecimal, 4 KiB-aligned physical page addresses.";
    }
    {
      assertion =
        builtins.length physicalPages
        == builtins.length (builtins.attrNames (builtins.listToAttrs (map (address: {
            name = address;
            value = true;
          })
          physicalPages)));
      message = "Memory exclusions must not contain duplicate pages.";
    }
  ];

  # '$' is literal here and in this host's systemd-boot options line.
  # Reserve only the recorded pages; preserve the firmware's remaining map.
  boot.kernelParams = builtins.map (address: "memmap=4K$" + address) physicalPages;
}
