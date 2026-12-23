# Options shared by the NixOS and Home Manager modules.
{ lib, pkgs, package }:

let
  inherit (lib) mkOption mkEnableOption types;

  envFiles =
    who:
    mkOption {
      # Strings, not paths: a path would be copied into the Nix store.
      type = types.listOf types.str;
      default = [ ];
      example = lib.literalExpression "[ config.sops.secrets.tv-env.path ]";
      description = ''
        Files with lines `NAME=value`, read when ${who} starts, for example
        secrets. The TV's user has to be allowed to read them.
      '';
    };

  app = types.submodule (
    {
      options = {
        name = mkOption {
          type = types.nullOr types.str;
          default = null;
          description = "Name on the tile. Default: the name in the package's menu entry, or the ID.";
        };
        icon = mkOption {
          type = types.str;
          default = "";
          example = "printer";
          description = ''
            Built-in icon: printer, cube, cpu, server, globe, terminal, code, play, film,
            music, tv, chart, shield, camera, gamepad, home, settings, clock, calendar,
            cloud, folder, mail, book, wifi, moon. Anything else shows its first letter.
          '';
        };
        color = mkOption {
          type = types.nullOr types.str;
          default = null;
          example = "#285DCB";
          description = "Tile accent colour.";
        };
        order = mkOption {
          type = types.int;
          default = 0;
          description = "Tiles sort by this, lowest first.";
        };
        url = mkOption {
          type = types.nullOr types.str;
          default = null;
          example = "http://127.0.0.1:80/";
          description = "Makes this a web app, run in its own kiosk browser profile.";
        };
        command = mkOption {
          type = types.nullOr (types.listOf types.str);
          default = null;
          example = [ "foot" "--app-id" "oberon.system" "btop" ];
          description = ''
            Makes this a native app, or says how to start `package`. Its window
            should use the app_id `oberon.<id>` (or `appId`); if it doesn't,
            Oberon finds it by process ID.
          '';
        };
        package = mkOption {
          # The same package may be named twice, in tv.nix and by hand.
          type = types.nullOr (types.package // { merge = lib.mergeEqualOption; });
          default = null;
          example = lib.literalExpression "pkgs.vlc";
          description = ''
            Makes this an app from a package, and installs the package. Its menu
            entry (.desktop file) gives the command, name, icon and app_id that
            you don't set here.
          '';
        };
        appId = mkOption {
          type = types.nullOr types.str;
          default = null;
          description = "Wayland app_id the window reports, if not `oberon.<id>`.";
        };
        startOnBoot = mkOption {
          type = types.nullOr types.bool;
          default = null;
          description = "Start with the daemon so it opens instantly. Default: true for web apps.";
        };
        hidden = mkOption {
          type = types.bool;
          default = false;
          description = "Keep it off the home screen, for a screensaver app.";
        };
        keepOnIdle = mkOption {
          type = types.bool;
          default = false;
          description = "Stay on screen instead of the screensaver.";
        };
        backKey = mkOption {
          type = types.nullOr types.str;
          default = null;
          example = "alt+left";
          description = ''
            Key combo the remote's Back button sends in this app.
            Default: alt+left (a page back) for web apps, escape for native apps.
            "@home" goes to the home screen instead, for programs with nothing to go back to.
          '';
        };
        env = mkOption {
          type = types.attrsOf types.str;
          default = { };
          description = "Extra environment variables. They end up in the Nix store, where every user can read them; for secrets use `environmentFiles`.";
        };
        environmentFiles = envFiles "this app";
      };
    }
  );

  styleNames = [ "noctalia" "claude" "vercel" "dardery" "wallpaper" ];

  styleColors = {
    background = "Behind everything.";
    surface = "Tiles, buttons and cards.";
    raised = "Pressed buttons.";
    line = "Borders.";
    text = "Main text.";
    muted = "Secondary text.";
    accent = "The selected button, OK, and marks such as the running dot.";
    onAccent = "Text on the accent. Follows the accent if only that is set.";
    ring = "The ring around the selected tile.";
    error = "Errors and buttons that remove something.";
  };

  # A look, tuned. Everything left at null keeps the look's own value.
  look = types.submodule {
    options = {
      colors = lib.mapAttrs (
        _: description:
        mkOption {
          type = types.nullOr (types.strMatching "#[0-9A-Fa-f]{6}");
          default = null;
          example = "#F7E9A8";
          inherit description;
        }
      ) styleColors;
      roundness = mkOption {
        type = types.nullOr (types.ints.between 0 100);
        default = null;
        description = "How round corners are, from 0 (square) to 100.";
      };
      headingFont = mkOption {
        type = types.nullOr types.str;
        default = null;
        example = "Newsreader";
        description = ''
          Font of the title and other headings. Geist, Geist Mono and Newsreader
          come with Oberon. Add any other to `fonts.packages`; phones that don't
          have it show Geist.
        '';
      };
      bodyFont = mkOption {
        type = types.nullOr types.str;
        default = null;
        example = "system-ui";
        description = "Font of all other text, see `headingFont`.";
      };
    };
  };

  # A picture next to the config, or in the Nix store, becomes a JPEG no larger
  # than a 4K screen, so any format ImageMagick reads will do. Any other string
  # is a file on the machine, which the daemon reads itself. One that the phone
  # sent and an export wrote is small enough already.
  wallpaperFile =
    image:
    if image == null || image == "oberon" then
      image
    else if lib.hasPrefix "tv-wallpaper." (baseNameOf image) then
      "${image}"
    else if builtins.isPath image || lib.hasPrefix builtins.storeDir "${image}" then
      "${pkgs.runCommand "oberon-wallpaper.jpg" { nativeBuildInputs = [ pkgs.imagemagick ]; } ''
        magick "${image}[0]" -auto-orient -resize '3840x3840>' \
          -background black -alpha remove -strip -quality 90 jpg:$out
      ''}"
    else
      image;

  dropNulls = lib.filterAttrsRecursive (_: v: v != null);
in
{
  options = {
    enable = mkEnableOption "Oberon, a TV-style home screen and phone remote for Umbriel";

    package = mkOption {
      type = types.package;
      default = package;
      description = "The Oberon package.";
    };

    browserPackage = mkOption {
      type = types.package;
      default = pkgs.chromium;
      defaultText = lib.literalExpression "pkgs.chromium";
      description = "Browser for web apps and the home screen. Match it with `browser`.";
    };

    browser = mkOption {
      type = types.enum [ "chromium" "firefox" ];
      default = "chromium";
      description = "Which browser's flags to use.";
    };

    extraPackages = mkOption {
      type = types.listOf types.package;
      default = [ pkgs.wireplumber ];
      defaultText = lib.literalExpression "[ pkgs.wireplumber ]";
      description = "Put on the daemon's PATH, for app commands and the volume buttons (wpctl).";
    };

    title = mkOption {
      type = types.str;
      default = "Oberon";
      description = "Shown on the home screen and the remote.";
    };

    output = mkOption {
      type = types.str;
      default = "";
      example = "eDP-1";
      description = "Umbriel output the TV workspaces live on, whatever else is plugged in. Empty: see `screens`.";
    };

    screens = mkOption {
      type = types.nullOr (types.enum [ "tv" "same" "each" ]);
      default = null;
      example = "each";
      description = ''
        What to do when there is a second screen, such as a TV plugged into a
        laptop: only the TV is on ("tv"), both show the TV's picture ("same"),
        or each has its own app ("each"). A choice on the phone wins. By
        default it is "tv" for a computer with a built-in screen, and otherwise
        the screens are left alone. With `output` set, this does nothing.
      '';
    };

    listenAddress = mkOption {
      type = types.str;
      default = "127.0.0.1";
      example = "0.0.0.0";
      description = ''
        Address for the remote. Keep 127.0.0.1 behind an HTTPS reverse proxy,
        or use 0.0.0.0 to reach it on the LAN over plain HTTP.
      '';
    };

    port = mkOption {
      type = types.port;
      default = 8095;
      description = "Port for the remote.";
    };

    publicURL = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "https://tv.home.arpa";
      description = "Remote address shown on the TV. Default: the LAN addresses it listens on.";
    };

    allowedHosts = mkOption {
      type = types.listOf types.str;
      default = [ ];
      example = [ "tv.home.arpa" ];
      description = ''
        Host names the remote may be opened by, besides IP addresses, localhost,
        this machine's host name (also with .local and .lan) and the `publicURL`
        host. Others are refused, so a web page can't reach the remote by
        pointing its own name at this machine (DNS rebinding).
      '';
    };

    remote.compositorKeys = mkOption {
      type = types.bool;
      default = false;
      description = ''
        Let paired phones send key combos with Super, or with Ctrl and Alt
        together. Those reach Umbriel's own shortcuts, such as opening a
        terminal, so they are off by default. The `oberon combo` command can
        always send them.
      '';
    };

    apps = mkOption {
      type = types.attrsOf app;
      default = { };
      description = "Apps on the home screen, keyed by ID (lowercase letters, digits, dashes).";
    };

    env = mkOption {
      type = types.attrsOf types.str;
      default = { };
      example = { LIBVA_DRIVER_NAME = "iHD"; };
      description = ''
        Environment variables for all apps. They end up in the Nix store, where
        every user can read them; for secrets use `environmentFiles`.
      '';
    };

    environmentFiles = envFiles "an app";

    scripts = mkOption {
      type = types.attrsOf (types.submodule {
        options = {
          name = mkOption {
            type = types.str;
            default = "";
            description = "Name on the button. Default: the ID.";
          };
          text = mkOption {
            type = types.lines;
            description = ''
              The script, for bash or for the program that a first line such as
              `#!/usr/bin/env python3` names. It runs as the TV's user, with
              `env` and `environmentFiles`, and finds the system's programs. It
              ends up in the Nix store, where every user can read it.
            '';
          };
          ask = mkOption {
            type = types.bool;
            default = false;
            description = "Whether the remote asks before it runs.";
          };
        };
      });
      default = { };
      example.sync-photos = {
        name = "Sync the photos";
        text = "rsync -a ~/Pictures/ nas:photos/";
      };
      description = ''
        Scripts with a button on the phone remote, keyed by ID (lowercase
        letters, digits, dashes). Any paired phone can run them.
      '';
    };

    style = mkOption {
      type = types.enum styleNames;
      default = "noctalia";
      example = "claude";
      description = ''
        The look of the home screen and the remote: noctalia, claude, vercel,
        dardery (navy and cream), or wallpaper, which takes its colours from
        `wallpaper.image`. The remote and the home screen can choose another
        one on top of this, until it is reset there.
      '';
    };

    styles = lib.genAttrs styleNames (
      name:
      mkOption {
        type = look;
        default = { };
        description = "Changes to the ${name} look, for when it is in use.";
      }
    );

    wallpaper.image = mkOption {
      type = types.nullOr (types.either (types.enum [ "oberon" ]) types.path);
      default = null;
      example = lib.literalExpression "./wallpaper.png";
      description = ''
        Picture behind the home screen, in every look: a file next to your
        config, a path on the machine as a string (PNG or JPEG), or "oberon"
        for the one that comes with Oberon. The wallpaper look uses that one
        too when this is null.
      '';
    };

    wallpaper.dim = mkOption {
      type = types.ints.between 0 100;
      default = 0;
      description = ''
        How much of the background colour lies over the wallpaper at least, in
        percent. Oberon always uses as much as readable text needs.
      '';
    };

    screensaver.app = mkOption {
      type = types.nullOr types.str;
      default = null;
      description = "App to show as the screensaver. Default: the built-in clock with orbiting moons.";
    };

    idle.screensaverAfter = mkOption {
      type = types.ints.unsigned;
      default = 300;
      description = ''
        Seconds of no input before the screensaver shows. 0 turns it off, for
        example when Noctalia's idle service calls `oberon screensaver` instead.
      '';
    };

    idle.screenOffAfter = mkOption {
      type = types.ints.unsigned;
      default = 1800;
      description = ''
        Seconds of no input before the screen turns off. During a hold it stays on, and
        turns off when the hold ends. 0 turns the timer off.
      '';
    };

    screen.dimCommand = mkOption {
      type = types.nullOr (types.listOf types.str);
      default = null;
      example = [ "brightnessctl" "set" "30%" ];
      description = "Runs when the screen-off timer fires while a hold is active. Default: none, the screen stays as it is.";
    };

    screen.undimCommand = mkOption {
      type = types.nullOr (types.listOf types.str);
      default = null;
      description = "Runs when the screen wakes after a dim.";
    };

    extraConfig = mkOption {
      type = types.attrs;
      default = { };
      description = "Merged into config.json as is.";
    };
  };

  # config.json for the daemon, from the options above.
  configFile =
    cfg:
    (pkgs.formats.json { }).generate "oberon-config.json" (
      lib.recursiveUpdate (dropNulls {
        inherit (cfg) title browser publicURL allowedHosts style styles env scripts;
        envFiles = cfg.environmentFiles;
        store = if (cfg.store.enable or false) then { inherit (cfg.store) socket icons system nixpkgs profile flake; } else null;
        terminal = if (cfg.terminal.enable or false) then { inherit (cfg.terminal) socket users; } else null;
        # The daemon restarts for a new config when one of these changed.
        build = "${cfg.package} ${toString cfg.extraPackages}";
        wallpaper = {
          image = wallpaperFile cfg.wallpaper.image;
          inherit (cfg.wallpaper) dim;
        };
        remote = { inherit (cfg.remote) compositorKeys; };
        inherit (cfg) output;
        screens = if cfg.screens == null then "" else cfg.screens;
        listen = "${cfg.listenAddress}:${toString cfg.port}";
        browserCommand = lib.getExe cfg.browserPackage;
        screensaver = dropNulls { app = cfg.screensaver.app; };
        idle = { inherit (cfg.idle) screensaverAfter screenOffAfter; };
        screen = dropNulls { inherit (cfg.screen) dimCommand undimCommand; };
        apps = lib.mapAttrs (
          _: a:
          dropNulls (
            removeAttrs a [ "_module" "environmentFiles" ]
            // {
              package = if a.package == null then null else "${a.package}";
              program = a.package.meta.mainProgram or null;
              envFiles = a.environmentFiles;
            }
          )
        ) cfg.apps;
      }) cfg.extraConfig
    );
}
