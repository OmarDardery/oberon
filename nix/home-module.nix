# Home Manager module: programs.oberon, as a user service in the Umbriel session.
{ package }:
{ config, lib, pkgs, ... }:

let
  cfg = config.programs.oberon;
  shared = import ./options.nix { inherit lib pkgs package; };
  configFile = shared.configFile cfg;
in
{
  options.programs.oberon = shared.options // {
    umbrielInclude = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Add `oberon.toml` to `programs.umbriel.settings.include.optional.files`.
        Only turn this on if you manage Umbriel's config with `programs.umbriel.settings`;
        otherwise add the include to your config.toml by hand.
      '';
    };
  };

  config = lib.mkIf cfg.enable (lib.mkMerge [
    {
      home.packages = [ cfg.package ] ++ lib.filter (p: p != null) (lib.mapAttrsToList (_: a: a.package) cfg.apps);
      xdg.configFile."oberon/config.json".source = configFile;

      systemd.user.services.oberon = {
        Unit = {
          Description = "Oberon TV home screen and phone remote";
          PartOf = [ "graphical-session.target" ];
          After = [ "graphical-session.target" ];
        };
        Service = {
          ExecStart = "${lib.getExe cfg.package} daemon --config ${configFile}";
          Environment = [
            "PATH=${lib.makeBinPath ([ cfg.browserPackage ] ++ cfg.extraPackages)}:/run/current-system/sw/bin"
          ];
          Restart = "on-failure";
          RestartSec = 2;
        };
        Install.WantedBy = [ "graphical-session.target" ];
      };
    }
    (lib.mkIf cfg.umbrielInclude {
      programs.umbriel.settings.include.optional.files = [ "oberon.toml" ];
    })
  ]);
}
