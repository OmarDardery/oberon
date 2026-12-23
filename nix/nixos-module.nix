# NixOS module: programs.oberon.
#
# `programs.oberon.enable = true` turns the machine into a TV: it installs the
# Umbriel release Oberon is tested with, adds an "Oberon" login session, and by
# default logs the `tv` user straight into it. Oberon brings its own Umbriel
# config, so a plain Umbriel session and the user's own Umbriel config are
# left alone.
{ package, storeIcons }:
{ config, lib, pkgs, ... }:

let
  inherit (lib) mkOption mkDefault mkIf types;
  cfg = config.programs.oberon;
  github = import ./github.nix;
  shared = import ./options.nix { inherit lib pkgs package; };
  umbriel = config.programs.umbriel.package;
  # The app rules are built here; the daemon only writes rules for website
  # shortcuts added from the remote, into its state dir.
  configFile = shared.configFile (cfg // { extraConfig = { fragmentPath = "-"; } // cfg.extraConfig; });
  appRules = pkgs.runCommand "oberon-umbriel-apps.toml" { } ''
    ${lib.getExe cfg.package} fragment --config ${configFile} > $out
  '';
  session = pkgs.callPackage ./session.nix { inherit umbriel; };
  vhost = config.services.nginx.virtualHosts.${cfg.https.domain};
  # What a timer asks the app installer for.
  ask = description: command: {
    inherit description;
    serviceConfig = {
      Type = "oneshot";
      ExecStart = "${lib.getExe cfg.package} store ${command}";
    };
    after = [ "network-online.target" "oberon-store.service" ];
    wants = [ "network-online.target" ];
    restartIfChanged = false;
    stopIfChanged = false;
  };
in
{
  options.programs.oberon = shared.options // {
    user = mkOption {
      type = types.str;
      default = "tv";
      description = "The user `autoLogin` logs into the Oberon session.";
    };

    createUser = mkOption {
      type = types.bool;
      default = true;
      description = "Create `user` as a normal user, if your config doesn't already.";
    };

    autoLogin = mkOption {
      type = types.bool;
      default = true;
      description = ''
        Log `user` straight into the Oberon session at boot, through greetd.
        Turn it off to pick "Oberon" in your own display manager instead.
      '';
    };

    umbrielConfig = mkOption {
      type = types.lines;
      default = "";
      example = ''
        [input.keyboard]
        layout = "us,ara"
      '';
      description = ''
        Extra Umbriel settings for the Oberon session. Each user can also add
        ~/.config/oberon/umbriel.toml.
      '';
    };

    https = {
      enable = lib.mkEnableOption ''
        HTTPS for the remote through nginx, with a Let's Encrypt certificate for
        a real domain, so phones offer to install the remote as an app.
        You set `security.acme.acceptTerms` and `security.acme.defaults.email`
        yourself, and point the domain's DNS record at this machine's LAN address
      '';
      domain = mkOption {
        type = types.str;
        default = "";
        example = "tv.example.com";
        description = "Domain for the remote. Its DNS record can point to a private LAN address.";
      };
      dnsProvider = mkOption {
        type = types.str;
        default = "cloudflare";
        description = ''
          lego DNS provider for the certificate's DNS challenge, so the machine
          needs no open port to the internet.
        '';
      };
      credentialsFile = mkOption {
        # A string, not a path: a path value would be copied into the
        # world-readable Nix store, token and all.
        type = types.nullOr types.str;
        default = null;
        example = "/run/secrets/cloudflare-dns";
        description = ''
          Runtime path (for example from sops-nix or agenix, under /run/secrets)
          of a file with the DNS provider's API credentials, for Cloudflare a
          line `CF_DNS_API_TOKEN=...` with a token that can edit the zone's DNS.
          Give it as a string. Never point it into the Nix store, which every
          user can read.
        '';
      };
    };

    store = {
      enable = lib.mkEnableOption ''
        installing apps from nixpkgs on the TV and the phone. They go into a Nix
        profile of their own, next to this config. Set a PIN for it on the machine
        with `sudo oberon store set-pin`
      '';
      flake = mkOption {
        type = types.str;
        default = "/etc/nixos";
        description = "Folder on the machine with the flake.nix that this system is built from.";
      };
      configuration = mkOption {
        type = types.str;
        default = config.networking.hostName;
        defaultText = lib.literalExpression "config.networking.hostName";
        description = "This system's name under `nixosConfigurations`.";
      };
      autoUpdate = mkOption {
        type = types.bool;
        default = false;
        description = ''
          Every night, update the flake's inputs and build the system with them.
          When the config comes from GitHub, that is its newest commit. The new
          system is used from the next restart on. When it doesn't build, nothing
          changes.
        '';
      };
      syncEvery = mkOption {
        type = types.nullOr types.str;
        default = null;
        example = "15min";
        description = ''
          When the config comes from GitHub, also look for a new commit this
          often (a systemd time span) and use it at once. If the home screen or
          the internet is gone afterwards, the TV goes back by itself.
        '';
      };
      github = {
        clientId = mkOption {
          type = types.str;
          default = github.clientId;
          example = "Iv23liAbCdEfGhIjKlMn";
          description = ''
            Client ID of the GitHub App that people sign in to, so the TV can read
            a private repository. It is public. The default is Oberon's own; docs/github.md
            says how to register another. With "", the TV only offers a key to add
            to the repository.
          '';
        };
        app = mkOption {
          type = types.str;
          default = github.app;
          example = "oberon-tv";
          description = "The App's short name, as in github.com/apps/oberon-tv.";
        };
        knownHosts = mkOption {
          type = types.path;
          default = pkgs.writeText "github-known-hosts" github.knownHosts;
          internal = true;
        };
      };
      socket = mkOption {
        type = types.str;
        default = "/run/oberon-store/store.sock";
        internal = true;
      };
      icons = mkOption {
        type = types.str;
        default = "${storeIcons pkgs}";
        internal = true;
      };
      system = mkOption {
        type = types.str;
        default = pkgs.stdenv.hostPlatform.system;
        internal = true;
      };
      # Apps come from the nixpkgs of the system, so they share its libraries.
      # Empty when it isn't a flake's: then it isn't a folder in the store.
      nixpkgs = mkOption {
        type = types.str;
        default =
          let
            path = toString pkgs.path;
          in
          if dirOf path == builtins.storeDir then builtins.appendContext path { ${path} = { path = true; }; } else "";
        internal = true;
      };
      profile = mkOption {
        type = types.str;
        default = "/nix/var/nix/profiles/oberon/apps";
        internal = true;
      };
    };

    terminal = {
      enable = lib.mkEnableOption ''
        a terminal in the phone remote, for `terminal.users`. It asks for the
        user's password on this machine; a paired phone alone isn't enough
      '';
      users = mkOption {
        type = types.listOf types.str;
        default = [ ];
        example = [ "admin" ];
        description = ''
          Who may log in there. Each needs a password. Root can't; use sudo.
          Over plain HTTP the password crosses your network unencrypted, so
          consider `https`.
        '';
      };
      socket = mkOption {
        type = types.str;
        default = "/run/oberon-terminal/terminal.sock";
        internal = true;
      };
    };

    restrictBrowser = mkOption {
      type = types.bool;
      default = true;
      description = ''
        With Chromium, turn off its developer tools, its "open" and "save"
        dialogs and file:// addresses. A paired phone can type and press keys,
        and would reach the TV's files through them, also without the PIN.
        These are Chromium's policies, so they apply to every Chromium on this
        machine.
      '';
    };

    openFirewall = mkOption {
      type = types.bool;
      default = false;
      description = "Open `port` in the firewall, for a LAN `listenAddress`.";
    };
  };

  config = mkIf cfg.enable (lib.mkMerge [ {
    programs.umbriel.enable = true;

    environment.systemPackages = [
      cfg.package
      session
    ]
    ++ lib.filter (p: p != null) (lib.mapAttrsToList (_: a: a.package) cfg.apps);
    services.displayManager.sessionPackages = [ session ];

    environment.etc."oberon/config.json".source = configFile;
    environment.etc."oberon/umbriel-apps.toml".source = appRules;
    # In a file of its own, so `umbrielConfig` can set the same tables:
    # Umbriel merges included files, and the main file wins.
    environment.etc."oberon/umbriel-defaults.toml".text = ''
      # Settings a TV needs, written by the Oberon NixOS module.
      [general]
      # Its panel would cover the home screen until a key is pressed.
      show_cheatsheet = false

      [input.cursor]
      # The remote's touchpad brings the pointer back.
      hide_timeout_ms = 3000

      [overview]
      # No number badges and close buttons: there is a d-pad, not a mouse.
      shortcuts = false
      close_buttons = false
      background_blur = false

      [overview.spread]
      workspace_strip = false
    '';
    environment.etc."oberon/umbriel.toml".text = ''
      # Umbriel config for the Oberon session, written by the Oberon NixOS module.
      [include.optional]
      files = [
        "umbriel-defaults.toml",
        "umbriel-apps.toml",
        "$XDG_STATE_HOME/oberon/umbriel-shortcuts.toml",
        "$XDG_STATE_HOME/oberon/umbriel-screens.toml",
        "~/.config/oberon/umbriel.toml",
      ]

      ${cfg.umbrielConfig}
    '';

    # Start Umbriel with Oberon's config in the Oberon session. Outside it
    # OBERON_UMBRIEL_ARGS is unset and expands to nothing.
    systemd.user.services.umbriel.serviceConfig.ExecStart = [
      ""
      "${umbriel}/bin/umbriel $OBERON_UMBRIEL_ARGS"
    ];

    users.users.${cfg.user} = mkIf cfg.createUser {
      isNormalUser = true;
      description = mkDefault "Oberon TV";
      # Not "input": it would let every program of this user read all
      # keyboards. Umbriel gets its devices from logind.
      extraGroups = [ "video" "audio" ];
    };

    services.greetd = mkIf cfg.autoLogin {
      enable = true;
      # The first login after boot, and later ones: greetd refuses to start
      # without a default session, and uses it when the first one ends, for
      # example because the compositor crashed. When that one ends too, greetd
      # exits, so it has to be restarted to bring the TV back every time.
      restart = true;
      settings = lib.genAttrs [ "initial_session" "default_session" ] (_: {
        user = cfg.user;
        command = lib.getExe session;
      });
    };

    # Volume buttons use wpctl.
    services.pipewire = {
      enable = mkDefault true;
      wireplumber.enable = mkDefault true;
    };
    security.rtkit.enable = mkDefault true;

    fonts.packages = [ pkgs.geist-font pkgs.noto-fonts ];

    networking.firewall.allowedTCPPorts = mkIf cfg.openFirewall [ cfg.port ];

    systemd.user.services.oberon = {
      description = "Oberon TV home screen and phone remote";
      wantedBy = [ "graphical-session.target" ];
      partOf = [ "graphical-session.target" ];
      after = [ "graphical-session.target" "umbriel.service" ];
      # NixOS sets a user service's PATH to `path` and a few core tools
      # only. Add the system's and the user's profiles, so an app command
      # like `foot` finds whatever is installed, as in a terminal.
      environment.PATH = lib.mkForce (lib.concatStringsSep ":" [
        (lib.makeBinPath (
          [ cfg.browserPackage ]
          ++ cfg.extraPackages
          # For two screens: the same picture on both, and the TV's sound.
          ++ [ pkgs.wl-mirror ]
          ++ lib.optional config.services.pipewire.enable config.services.pipewire.package
        ))
        "/run/wrappers/bin"
        "%h/.nix-profile/bin"
        "/etc/profiles/per-user/%u/bin"
        "/run/current-system/sw/bin"
      ]);
      # Its address stays the same when a rebuild changes the apps, and the
      # reload below makes the daemon read it again.
      environment.OBERON_CONFIG = "/etc/oberon/config.json";
      # A rebuild with other apps must not close the ones that are open. The
      # daemon restarts by itself when more than the apps changed.
      reloadIfChanged = true;
      restartTriggers = [ configFile ];
      # Only in the Oberon session, not in a plain Umbriel session.
      unitConfig.ConditionEnvironment = "OBERON_SESSION=1";
      # It exits at once if it starts before Umbriel has set up the session
      # environment; keep restarting instead of hitting the start limit.
      unitConfig.StartLimitIntervalSec = 0;
      serviceConfig = {
        ExecStart = "${lib.getExe cfg.package} daemon --config /etc/oberon/config.json";
        ExecReload = "${pkgs.coreutils}/bin/kill -HUP $MAINPID";
        Restart = "on-failure";
        RestartSec = 2;
      };
    };
  }

  (mkIf (cfg.restrictBrowser && cfg.browser == "chromium") {
    programs.chromium = {
      enable = true; # writes the policies; it installs nothing
      extraOpts = {
        DeveloperToolsAvailability = 2;
        AllowFileSelectionDialogs = false;
        URLBlocklist = [ "file://*" ];
      };
    };
  })

  (mkIf cfg.store.enable {
    # Their programs, icons and file types.
    environment.profiles = [ cfg.store.profile ];
    # Some apps still need X11.
    programs.xwayland.enable = mkDefault true;

    systemd.services.oberon-store = {
      description = "Installs apps for the Oberon TV";
      wantedBy = [ "multi-user.target" ];
      # It rebuilds the system, which must not stop it halfway.
      restartIfChanged = false;
      stopIfChanged = false;
      path = [
        config.nix.package
        config.systemd.package
        pkgs.gitMinimal
        pkgs.coreutils
        config.programs.ssh.package # for a deploy key
      ];
      environment.HOME = "/var/lib/oberon-store";
      serviceConfig = {
        ExecStart = lib.escapeShellArgs [
          (lib.getExe cfg.package) "store-service"
          "--flake" cfg.store.flake
          "--profile" cfg.store.profile
          "--configuration" cfg.store.configuration
          "--user" cfg.user
          "--socket" cfg.store.socket
          "--github-client" cfg.store.github.clientId
          "--github-app" cfg.store.github.app
          "--known-hosts" cfg.store.github.knownHosts
        ];
        Restart = "on-failure";
        RestartSec = 5;
        StateDirectory = "oberon-store";
        StateDirectoryMode = "0700";
        RuntimeDirectory = "oberon-store";
        RuntimeDirectoryMode = "0755";
        # Leave the TV its share of a slow machine.
        Nice = 10;
        IOSchedulingClass = "idle";
        PrivateTmp = true;
      };
    };

    systemd.services.oberon-store-update = mkIf cfg.store.autoUpdate (ask "Fetches updates for the Oberon TV" "update --later");
    systemd.timers.oberon-store-update = mkIf cfg.store.autoUpdate {
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnCalendar = "04:00";
        RandomizedDelaySec = "1h";
        Persistent = true;
      };
    };

    systemd.services.oberon-store-sync = mkIf (cfg.store.syncEvery != null) (ask "Looks for a new config for the Oberon TV on GitHub" "sync --if-new");
    systemd.timers.oberon-store-sync = mkIf (cfg.store.syncEvery != null) {
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnActiveSec = cfg.store.syncEvery;
        OnUnitActiveSec = cfg.store.syncEvery;
      };
    };
  })

  (mkIf cfg.terminal.enable {
    assertions = [
      { assertion = cfg.terminal.users != [ ]; message = "programs.oberon.terminal.users must name somebody."; }
      {
        assertion = !lib.elem "root" cfg.terminal.users && !(cfg.createUser && lib.elem cfg.user cfg.terminal.users);
        message = "programs.oberon.terminal.users can't have root or the TV's own user in it.";
      }
    ];

    # It types passwords into su, and has no rights itself.
    users.users.oberon-terminal = {
      isSystemUser = true;
      group = "oberon-terminal";
    };
    users.groups.oberon-terminal = { };

    systemd.sockets.oberon-terminal = {
      description = "Logins from the Oberon phone remote";
      wantedBy = [ "sockets.target" ];
      listenStreams = [ cfg.terminal.socket ];
      socketConfig = {
        Accept = true; # a service for each terminal
        MaxConnections = 4;
        SocketUser = cfg.user;
        SocketMode = "0600";
      };
    };
    systemd.services."oberon-terminal@" = {
      description = "A terminal on a phone";
      # It may be the one that runs the rebuild.
      restartIfChanged = false;
      stopIfChanged = false;
      serviceConfig = {
        ExecStart = lib.escapeShellArgs [
          (lib.getExe cfg.package) "terminal-service"
          "--users" (lib.concatStringsSep "," cfg.terminal.users)
          "--su" "${config.security.wrapperDir}/su"
        ];
        User = "oberon-terminal";
        StandardInput = "socket";
        StandardOutput = "journal";
        StandardError = "journal";
        StateDirectory = "oberon-terminal";
        StateDirectoryMode = "0700";
        # When it ends, so does everything that was started in the terminal,
        # also what ignores that the terminal is gone.
        KillMode = "control-group";
        SendSIGHUP = true;
        TimeoutStopSec = 5;
        # A program that takes too much memory doesn't end the terminal.
        OOMPolicy = "continue";
      };
      unitConfig.CollectMode = "inactive-or-failed";
    };
  })

  (mkIf cfg.https.enable {
    assertions = [
      { assertion = cfg.https.domain != ""; message = "programs.oberon.https.domain must be set."; }
      { assertion = cfg.https.credentialsFile != null; message = "programs.oberon.https.credentialsFile must be set."; }
      {
        assertion = cfg.https.credentialsFile == null || !lib.hasPrefix builtins.storeDir cfg.https.credentialsFile;
        message = ''
          programs.oberon.https.credentialsFile points into the Nix store, where
          every user can read the DNS token. Use a runtime path such as
          "/run/secrets/cloudflare-dns" (sops-nix or agenix), as a string.
        '';
      }
    ];

    programs.oberon.publicURL = mkDefault "https://${cfg.https.domain}";

    security.acme.certs.${cfg.https.domain} = {
      inherit (cfg.https) dnsProvider;
      environmentFile = cfg.https.credentialsFile;
      group = config.services.nginx.group;
    };

    services.nginx = {
      enable = true;
      recommendedProxySettings = true;
      virtualHosts.${cfg.https.domain} = {
        useACMEHost = cfg.https.domain;
        forceSSL = true;
        locations."/" = {
          proxyPass = "http://127.0.0.1:${toString cfg.port}";
          proxyWebsockets = true;
          # Server-Sent Events: no buffering, long reads.
          extraConfig = ''
            proxy_buffering off;
            proxy_read_timeout 1h;
          '';
        };
        # The event stream and the input socket carry the phone's token in
        # the query string (browsers can't set headers there), so keep these
        # requests out of the access log.
        locations."/api/" = {
          inherit (vhost.locations."/") proxyPass proxyWebsockets;
          extraConfig = vhost.locations."/".extraConfig + "access_log off;\n";
        };
      };
    };

    networking.firewall.allowedTCPPorts = mkIf cfg.openFirewall [ 80 443 ];
  })
  ]);
}
