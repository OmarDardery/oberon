# printer.nix
{
  # One user for Klipper and Moonraker, who may use the USB port.
  users.groups.klipper = { };
  users.users.klipper = {
    isSystemUser = true;
    group = "klipper";
    extraGroups = [ "dialout" ];
  };

  # The printer's files.
  systemd.tmpfiles.rules = [
    "d /srv/printer 0750 klipper klipper -"
    "d /srv/printer/config 0750 klipper klipper -"
    "d /srv/printer/gcodes 0750 klipper klipper -"
    "d /srv/printer/logs 0750 klipper klipper -"
  ];

  services.klipper = {
    enable = true;
    user = "klipper";
    group = "klipper";
    configFile = ./printer.cfg;
    # Copy printer.cfg once, and then leave it to you and Mainsail.
    mutableConfig = true;
    configDir = "/srv/printer/config";
    logFile = "/srv/printer/logs/klippy.log";
  };

  services.moonraker = {
    enable = true;
    user = "klipper";
    group = "klipper";
    stateDir = "/srv/printer";
    settings = {
      # Who may use the printer without a login: this computer and the home
      # network. Yours may start with other numbers.
      authorization.trusted_clients = [
        "127.0.0.1"
        "192.168.0.0/16"
      ];
      history = { };
      octoprint_compat = { }; # lets slicers send prints
    };
  };

  services.mainsail = {
    enable = true;
    nginx = {
      default = true;
      # Print files can be large.
      extraConfig = "client_max_body_size 1024M;";
    };
  };

  # Tell Moonraker which device asks, so that trusted_clients works.
  services.nginx.recommendedProxySettings = true;

  # Mainsail for the other devices at home.
  networking.firewall.allowedTCPPorts = [ 80 ];

  programs.oberon.apps.printer = {
    name = "Printer";
    icon = "printer";
    url = "http://127.0.0.1/";
    keepOnIdle = true; # no screensaver over a print that you watch
  };
}
