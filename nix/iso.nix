# The USB stick: NixOS's own minimal installer, which has no desktop, with one
# program on its screen, the setup. What it carries beyond that is the system it
# installs, so that works without the internet.
{ self, template, systems, umbriel }:
{ config, lib, pkgs, modulesPath, ... }:

let
  oberon = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
  github = import ./github.nix;
  installed = pkgs.closureInfo { rootPaths = [ (lib.head systems) ]; };
  keyboardFile = "/run/oberon-keyboard/umbriel.toml";

  # The screen: Umbriel with one browser window. The system it installs has both,
  # so they take no more room on the stick.
  screen = pkgs.writeText "umbriel.toml" ''
    [include.optional]
    files = [ "${keyboardFile}" ]

    [general]
    show_cheatsheet = false
    xwayland = false

    [input.cursor]
    hide_timeout_ms = 3000
  '';
  page = pkgs.writeShellScript "oberon-setup-page" ''
    profile=$XDG_RUNTIME_DIR/setup
    mkdir -p "$profile/Default"
    echo '{"translate":{"enabled":false}}' > "$profile/Default/Preferences"
    until ${lib.getExe pkgs.curl} -sf -o /dev/null http://127.0.0.1:8096/; do sleep 0.5; done
    # Someone who closes it gets it back.
    while :; do
      ${lib.getExe pkgs.chromium} --kiosk --user-data-dir="$profile" --ozone-platform=wayland \
        --no-first-run --no-default-browser-check --disable-session-crashed-bubble --noerrdialogs \
        --password-store=basic http://127.0.0.1:8096/
      sleep 1
    done
  '';
in
{
  imports = [
    "${modulesPath}/installer/cd-dvd/installation-cd-minimal.nix"
    ./pc.nix
  ];
  # The minimal installer's repair tools, such as testdisk, vim and ZFS.
  disabledModules = [ "profiles/base.nix" ];

  isoImage = {
    volumeID = "OBERON";
    appendToMenuLabel = " installer";
    # The systems that get installed, and what it takes to fit them to a
    # computer without downloading anything.
    storeContents = systems ++ import ./offline.nix { inherit pkgs; };
  };
  image.baseName = lib.mkForce "oberon-${config.system.nixos.release}-${pkgs.stdenv.hostPlatform.system}";
  system.nixos.distroName = "Oberon";
  boot.loader.timeout = lib.mkForce 5;
  networking.hostName = "oberon-installer";

  # Less than the minimal installer has: nothing listens on the network, and
  # there are no repair tools, no manual and no second copy of nixpkgs. The file
  # has to stay below the 2 GB that GitHub allows for a release.
  services.openssh.enable = false;
  documentation.enable = lib.mkForce false;
  documentation.nixos.enable = lib.mkForce false;
  documentation.man.enable = false;
  documentation.doc.enable = false;
  system.installer.channel.enable = false;
  programs.git.enable = false;

  # More than it has, for the screen: graphics, and letters for the names of the
  # languages. But no sound and no desktop. Ctrl+Alt+F2 has the minimal
  # installer's command line.
  hardware.graphics.enable = true;
  hardware.enableRedistributableFirmware = true;
  fonts.fontconfig.enable = true;
  fonts.enableDefaultPackages = false;
  fonts.packages = with pkgs; [ dejavu_fonts liberation_ttf noto-fonts-cjk-sans noto-fonts-color-emoji ];
  boot.kernelParams = [ "quiet" ];
  services.speechd.enable = false;
  services.pipewire.enable = false;
  services.displayManager.enable = false;
  services.greetd = {
    enable = true;
    settings.default_session = {
      user = "nixos";
      command = "${umbriel pkgs}/bin/umbriel -c ${screen} -s ${page}";
    };
  };

  environment.systemPackages = [ (umbriel pkgs) ];

  systemd.tmpfiles.rules = [
    "d ${dirOf keyboardFile} 0755 root root"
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
      openssh
    ]);
    environment.HOME = "/root";
    script = ''
      exec ${lib.getExe oberon} installer \
        --template ${template} \
        --release ${lib.trivial.release} \
        --xkb ${pkgs.xkeyboard_config}/share/X11/xkb \
        --zoneinfo ${pkgs.tzdata}/share/zoneinfo \
        --keyboard-file ${keyboardFile} \
        --github-client ${lib.escapeShellArg github.clientId} \
        --github-app ${lib.escapeShellArg github.app} \
        --known-hosts ${pkgs.writeText "github-known-hosts" github.knownHosts} \
        --size "$(cat ${installed}/total-nar-size)"
    '';
  };
}
