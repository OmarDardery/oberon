# NixOS module: programs.oberon. Oberon runs as a systemd user service inside
# the Umbriel session of `programs.oberon.user`.
{ package }:
{ config, lib, pkgs, ... }:

let
  cfg = config.programs.oberon;
  shared = import ./options.nix { inherit lib pkgs package; };
  configFile = shared.configFile cfg;
in
{
  options.programs.oberon = shared.options // {
    user = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "tv";
      description = "Only start Oberon in this user's session. Null: every user's graphical session.";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open `port` in the firewall, for a LAN `listenAddress`.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];

    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall [ cfg.port ];

    systemd.user.services.oberon = {
      description = "Oberon TV home screen and phone remote";
      wantedBy = [ "graphical-session.target" ];
      partOf = [ "graphical-session.target" ];
      after = [ "graphical-session.target" ];
      path = [ cfg.browserPackage ] ++ cfg.extraPackages;
      environment.OBERON_CONFIG = "${configFile}";
      unitConfig = lib.mkIf (cfg.user != null) { ConditionUser = cfg.user; };
      serviceConfig = {
        ExecStart = "${lib.getExe cfg.package} daemon --config ${configFile}";
        Restart = "on-failure";
        RestartSec = 2;
      };
    };
  };
}
