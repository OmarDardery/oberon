# adguard.nix
{
  services.adguardhome = {
    enable = true;
    # Set it up on its own page, which keeps the settings.
    settings = null;
  };

  networking.firewall = {
    allowedTCPPorts = [ 53 3000 ]; # 53 for the questions, 3000 for its page
    allowedUDPPorts = [ 53 ];
  };

  programs.oberon.apps.adguard = {
    name = "AdGuard";
    icon = "shield";
    url = "http://127.0.0.1:3000/";
    startOnBoot = false;
  };
}
