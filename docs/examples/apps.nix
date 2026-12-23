# apps.nix
{ pkgs, ... }:
{
  programs.oberon.apps = {
    # The tile takes its name and picture from the app.
    gimp.package = pkgs.gimp;

    # Or choose them. The lowest order comes first.
    films = {
      package = pkgs.vlc;
      name = "Films";
      order = 1;
    };

    # A program without a window of its own runs in a terminal (foot).
    system = {
      name = "System";
      icon = "cpu";
      command = [ "foot" "--app-id" "oberon.system" "btop" ];
      backKey = "@home"; # Back on the remote goes to the home screen
    };
  };

  # What the command above needs.
  environment.systemPackages = [ pkgs.foot pkgs.btop ];
}
