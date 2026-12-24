# The smallest TV host: what a homeserver adds besides its own hardware config.
# Used by `nix flake check` to prove the module evaluates and builds.
{ pkgs, ... }:
{
  boot.loader.grub.enable = false;
  # The "System" tile's command: installed system-wide, found through PATH.
  environment.systemPackages = [ pkgs.foot pkgs.btop ];
  fileSystems."/" = {
    device = "/dev/disk/by-label/nixos";
    fsType = "ext4";
  };
  system.stateVersion = "26.11";

  programs.oberon = {
    enable = true;
    output = "eDP-1";
    listenAddress = "0.0.0.0";
    openFirewall = true;
    apps = {
      mainsail = {
        name = "Printer";
        icon = "printer";
        order = 1;
        url = "http://127.0.0.1/";
      };
      system = {
        name = "System";
        icon = "cpu";
        order = 2;
        command = [ "foot" "--app-id" "oberon.system" "btop" ];
      };
      clock = {
        url = "http://127.0.0.1:8096/";
        hidden = true;
      };
    };
    screensaver.app = "clock";
    # A look with a change, and a picture next to the config.
    scripts.free-space.text = "df -h /";
    style = "claude";
    styles.claude = {
      colors.accent = "#E0A040";
      roundness = 30;
    };
    wallpaper.image = ../internal/style/wallpaper.jpg;
    # Sets a table that Oberon's own defaults set too.
    umbrielConfig = ''
      [general]
      mod_key = "Super"
    '';
  };
}
