# The USB stick: a live system that shows the installer the way the TV shows
# its home screen, with everything on it to install without the internet.
{ template, systems }:
{ config, lib, pkgs, modulesPath, ... }:

let
  oberon = config.programs.oberon;
  installed = pkgs.closureInfo { rootPaths = [ (lib.head systems) ]; };
  keyboardFile = "/home/${oberon.user}/.config/oberon/umbriel.toml";
in
{
  imports = [ "${modulesPath}/installer/cd-dvd/iso-image.nix" ];

  isoImage = {
    makeEfiBootable = true;
    makeUsbBootable = true;
    volumeID = "OBERON";
    appendToMenuLabel = " installer";
    # The systems that get installed, and what it takes to fit them to a
    # computer without downloading anything.
    storeContents = systems ++ import ./offline.nix { inherit pkgs; };
  };
  image.baseName = lib.mkForce "oberon-${config.system.nixos.release}-${pkgs.stdenv.hostPlatform.system}";
  hardware.enableAllHardware = true;
  boot.loader.timeout = lib.mkForce 5;
  swapDevices = lib.mkImageMediaOverride [ ];
  fileSystems = lib.mkImageMediaOverride config.lib.isoFileSystems;

  networking.hostName = "oberon-installer";
  programs.oberon = {
    # Nothing on the network can reach the installer.
    listenAddress = "127.0.0.1";
    openFirewall = false;
    store.enable = false;
    page = "http://127.0.0.1:8096/";
    idle.screensaverAfter = 0;
    idle.screenOffAfter = 0;
  };
  services.avahi.enable = false;
  nix.gc.automatic = false;
  nix.settings.auto-optimise-store = false;

  environment.systemPackages = [ pkgs.nixos-install-tools ];
  # For looking into problems: Ctrl+Alt+F2.
  services.getty.autologinUser = "root";

  systemd.tmpfiles.rules = [
    "d /home/${oberon.user}/.config 0755 ${oberon.user} users"
    "d ${dirOf keyboardFile} 0755 ${oberon.user} users"
    "f ${keyboardFile} 0644 root root"
  ];
  systemd.services.oberon-installer = {
    description = "Installs Oberon on this computer";
    wantedBy = [ "multi-user.target" ];
    path = [
      config.nix.package
      config.systemd.package
    ]
    ++ (with pkgs; [
      nixos-install-tools
      util-linux
      e2fsprogs
      dosfstools
      lvm2
      mdadm
      networkmanager
      coreutils
      gitMinimal
    ]);
    environment.HOME = "/root";
    script = ''
      exec ${lib.getExe oberon.package} installer \
        --template ${template} \
        --release ${lib.trivial.release} \
        --xkb ${pkgs.xkeyboard_config}/share/X11/xkb \
        --zoneinfo ${pkgs.tzdata}/share/zoneinfo \
        --keyboard-file ${keyboardFile} \
        --size "$(cat ${installed}/total-nar-size)"
    '';
  };

  system.stateVersion = lib.trivial.release;
}
