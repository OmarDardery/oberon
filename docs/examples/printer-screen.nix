# printer-screen.nix
{ config, lib, pkgs, ... }:
let
  hold = pkgs.writeShellApplication {
    name = "printer-hold";
    runtimeInputs = [ pkgs.curl pkgs.gnugrep pkgs.coreutils config.programs.oberon.package ];
    text = ''
      ask='http://127.0.0.1:7125/printer/objects/query?print_stats=state'
      while true; do
        if curl -fsS --max-time 3 "$ask" 2>/dev/null | grep -Eq '"state": *"(printing|paused)"'; then
          oberon hold printing 120 >/dev/null || true
        fi
        sleep 60
      done
    '';
  };
in
{
  systemd.user.services.printer-hold = {
    description = "Keep the screen on while the printer prints";
    wantedBy = [ "graphical-session.target" ];
    partOf = [ "graphical-session.target" ];
    after = [ "graphical-session.target" "oberon.service" ];
    unitConfig.ConditionEnvironment = "OBERON_SESSION=1";
    serviceConfig = {
      ExecStart = lib.getExe hold;
      Restart = "on-failure";
      RestartSec = 10;
    };
  };
}
