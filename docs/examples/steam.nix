# steam.nix
{
  # You agree to the licences of programs that aren't free software.
  nixpkgs.config.allowUnfree = true;

  programs.steam.enable = true;

  programs.oberon.apps.steam = {
    name = "Steam";
    icon = "gamepad";
    # Big Picture, the view for a TV and a controller.
    command = [ "steam" "-tenfoot" ];
    appId = "steam";
  };
}
