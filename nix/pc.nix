# What the TV and the installer share: firmware for any PC, as far as its
# licence lets it be passed on, letters for every language, and where Nix gets
# ready made programs.
{ lib, pkgs, ... }:
{
  nixpkgs.overlays = [
    (final: prev: {
      linux-firmware = final.callPackage ./firmware.nix { inherit (prev) linux-firmware; };
      microcode-amd = prev.microcode-amd.override { inherit (prev) linux-firmware; };
    })
  ];
  nix.settings = {
    experimental-features = [ "nix-command" "flakes" ];
    # Nix would rather make small files again than fetch them, for which it
    # needs a compiler and more. The stick has the files, but not those tools.
    always-allow-substitutes = true;
    # Umbriel ready made, from its developers. Without it the TV compiles it
    # itself after an update.
    extra-substituters = [ "https://noctalia.cachix.org" ];
    extra-trusted-public-keys = [ "noctalia.cachix.org-1:pCOR47nnMEo5thcxNDtzWpOxNFQsBRglJzxWPp3dkU4=" ];
  };

  # Any PC: firmware for Wi-Fi, graphics and processors.
  hardware.enableRedistributableFirmware = lib.mkDefault true;
  hardware.graphics.enable = lib.mkDefault true;

  # Left out for size, so the ISO stays below the 2 GB that GitHub allows a
  # release's files: voices (700 MB) for programs that read text aloud, and a
  # second set of Chinese, Japanese and Korean letters.
  services.speechd.enable = lib.mkOverride 900 false;
  fonts.enableDefaultPackages = lib.mkOverride 900 false;
  fonts.packages = with pkgs; [ dejavu_fonts liberation_ttf noto-fonts-cjk-sans noto-fonts-color-emoji ];
}
