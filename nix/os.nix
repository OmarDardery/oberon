# The whole operating system: Oberon plus what a computer needs around it when
# nobody is going to configure it by hand. Everything here is a default, so a
# line in configuration.nix wins.
{ sources }:
{ config, lib, options, pkgs, ... }:

let
  inherit (lib) mkDefault;
  cfg = config.programs.oberon;
in
{
  programs.oberon = {
    enable = true;
    # Phones on the home network are the remote.
    listenAddress = mkDefault "0.0.0.0";
    openFirewall = mkDefault true;
    store = {
      enable = mkDefault true;
      autoUpdate = mkDefault true;
      # The same name whatever the TV is called; see `lib.tv` in flake.nix.
      configuration = mkDefault "default";
    };
  };

  system.nixos.distroName = mkDefault "Oberon";

  # The network, with Wi-Fi from the TV's settings, and a name that phones
  # find: http://tv.local:8095
  networking.networkmanager.enable = mkDefault true;
  users.users.${cfg.user}.extraGroups = [ "networkmanager" ];
  services.avahi = {
    enable = mkDefault true;
    nssmdns4 = mkDefault true;
    settings.publish = {
      disable-publishing = mkDefault false;
      publish-addresses = mkDefault true;
    };
  };

  # Any PC: firmware for Wi-Fi, graphics and processors, as far as its licence
  # lets it be passed on.
  hardware.enableRedistributableFirmware = mkDefault true;
  nixpkgs.overlays = [
    (final: prev: {
      linux-firmware = final.callPackage ./firmware.nix { inherit (prev) linux-firmware; };
      microcode-amd = prev.microcode-amd.override { inherit (prev) linux-firmware; };
    })
  ];
  hardware.graphics.enable = mkDefault true;
  hardware.bluetooth.enable = mkDefault true;
  services.fwupd.enable = mkDefault false;

  # A TV starts quietly, and stays on with the laptop's lid closed.
  boot.plymouth.enable = mkDefault true;
  boot.consoleLogLevel = mkDefault 3;
  boot.kernelParams = [ "quiet" "udev.log_level=3" ];
  boot.loader.timeout = mkDefault 3;
  services.logind.settings.Login = {
    HandleLidSwitch = mkDefault "ignore";
    HandleLidSwitchExternalPower = mkDefault "ignore";
  };

  # Old computers have little memory.
  zramSwap.enable = mkDefault true;

  console.useXkbConfig = mkDefault true;
  # Every language, ready made; a list of some would be compiled on the TV.
  i18n.extraLocales = mkDefault "all";

  nix.settings = {
    experimental-features = [ "nix-command" "flakes" ];
    auto-optimise-store = mkDefault true;
    # Nix would rather make small files again than fetch them, for which it
    # needs a compiler and more. The stick has the files, but not those tools.
    always-allow-substitutes = true;
    # Umbriel ready made, from its developers. Without it the TV compiles it
    # itself after an update.
    extra-substituters = [ "https://noctalia.cachix.org" ];
    extra-trusted-public-keys = [ "noctalia.cachix.org-1:pCOR47nnMEo5thcxNDtzWpOxNFQsBRglJzxWPp3dkU4=" ];
  };
  # Old versions stay in the start menu for two weeks.
  nix.gc = {
    automatic = mkDefault true;
    dates = mkDefault "weekly";
    options = mkDefault "--delete-older-than 14d";
  };
  boot.loader.systemd-boot = {
    configurationLimit = mkDefault 10;
  }
  # A new system that fails to start twice in a row gives way to the one before.
  # Only with systemd-boot, so on computers with EFI.
  // lib.optionalAttrs (options.boot.loader.systemd-boot ? bootCounting) {
    bootCounting = {
      enable = mkDefault true;
      tries = mkDefault 2;
    };
  };
  boot.loader.grub.configurationLimit = mkDefault 10;

  # What this system was built from, so building it again needs no download.
  system.extraDependencies = sources;

  # Left out for size, so the ISO stays below the 2 GB that GitHub allows a
  # release's files: manuals to read offline, voices (700 MB) for programs that
  # read text aloud, and a second set of Chinese, Japanese and Korean letters.
  fonts.enableDefaultPackages = lib.mkOverride 900 false;
  fonts.packages = with pkgs; [ dejavu_fonts liberation_ttf noto-fonts-cjk-sans noto-fonts-color-emoji ];
  documentation.nixos.enable = mkDefault false;
  documentation.doc.enable = mkDefault false;
  documentation.info.enable = mkDefault false;
  programs.command-not-found.enable = mkDefault false;
  services.speechd.enable = lib.mkOverride 900 false;
  environment.systemPackages = [ pkgs.nano ];
}
