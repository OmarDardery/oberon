# Puts the ISO together: the live system, and the systems it installs.
#
# The test in install-test.nix makes its own ISO with `live` and `extra`:
# modules for the live system, and a path in Oberon's sources that is imported
# into the installed one.
{ nixpkgs, self, lock }:
{ live ? [ ], extra ? null }:

let
  inherit (nixpkgs) lib;
  pkgs = nixpkgs.legacyPackages.x86_64-linux;
  # A TV as the installer leaves it on an unknown computer.
  installed =
    boot:
    (self.lib.tv (
      [
        {
          programs.oberon.store.file = ./no-apps.json;
          nixpkgs.hostPlatform = "x86_64-linux";
          networking.hostName = "tv";
          services.xserver.xkb.layout = "us";
          fileSystems."/" = {
            device = "/dev/disk/by-label/oberon";
            fsType = "ext4";
          };
          hardware.cpu.intel.updateMicrocode = true;
          hardware.cpu.amd.updateMicrocode = true;
          system.stateVersion = lib.trivial.release;
        }
        boot
      ]
      ++ lib.optional (extra != null) "${self}/${extra}"
    )).default.config.system.build.toplevel;
in
lib.nixosSystem {
  modules = [
    self.nixosModules.os
    { nixpkgs.hostPlatform = "x86_64-linux"; }
    (import ./iso.nix {
      template = pkgs.callPackage ./template.nix { inherit self lock extra; };
      systems = map installed [
        {
          boot.loader.systemd-boot.enable = true;
          boot.loader.efi.canTouchEfiVariables = true;
          fileSystems."/boot" = {
            device = "/dev/disk/by-label/BOOT";
            fsType = "vfat";
          };
        }
        {
          boot.loader.grub.enable = true;
          boot.loader.grub.device = "/dev/sda";
        }
      ];
    })
  ]
  ++ live;
}
