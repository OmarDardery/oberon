{
  description = "Oberon: a TV-style home screen and phone remote for the Umbriel Wayland compositor";

  inputs = {
    nixpkgs.url = "https://channels.nixos.org/nixos-unstable/nixexprs.tar.xz";
    # The Umbriel release Oberon is built and tested against. It keeps its own
    # pinned nixpkgs, so Umbriel is built exactly as its developers release it.
    umbriel.url = "git+https://github.com/noctalia-dev/umbriel?ref=refs/tags/v1.1.0";
    # Names and pictures of apps, for the app installer.
    appstream-data = {
      url = "git+https://github.com/snowfallorg/nixos-appstream-data?shallow=1";
      flake = false;
    };
  };

  outputs =
    { self, nixpkgs, umbriel, appstream-data, ... }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forEachSystem = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      # From uncommitted files it is the time of the last change, which a copy
      # in /etc/nixos/flake.lock knows as well.
      version = "0.1.0+${self.shortRev or self.lastModifiedDate or "local"}";
      packageFor = pkgs: pkgs.callPackage ./nix/package.nix { inherit version; };
      umbrielFor = pkgs: umbriel.packages.${pkgs.stdenv.hostPlatform.system}.default;
      oberonModule =
        { pkgs, ... }@args:
        import ./nix/nixos-module.nix {
          package = packageFor pkgs;
          storeIcons = pkgs: pkgs.callPackage ./nix/store-icons.nix { inherit appstream-data; };
        } args;
      lock = builtins.fromJSON (builtins.readFile ./flake.lock);
      # Every source the flake is built from, with those of Umbriel.
      sources =
        let
          all = input: [ "${input}" ] ++ nixpkgs.lib.concatMap all (builtins.attrValues (input.inputs or { }));
        in
        nixpkgs.lib.unique (all self);
      installer = import ./nix/installer.nix { inherit nixpkgs self lock; umbriel = umbrielFor; };
      guideFor = pkgs: import ./nix/guide.nix { inherit pkgs self; };
      homeModule =
        { pkgs, ... }@args: import ./nix/home-module.nix { package = packageFor pkgs; } args;
    in
    {
      packages = forEachSystem (pkgs: rec {
        oberon = packageFor pkgs;
        umbriel = umbrielFor pkgs;
        default = oberon;
      } // nixpkgs.lib.optionalAttrs (pkgs.stdenv.hostPlatform.system == "x86_64-linux") {
        # The installer, for a USB stick.
        iso = (installer { }).config.system.build.isoImage;
      });

      # For the flake.nix of a TV.
      lib.tv = modules: {
        default = nixpkgs.lib.nixosSystem { modules = [ self.nixosModules.os ] ++ modules; };
      };

      # Oberon with the pinned Umbriel release and its NixOS module. Import
      # this one; don't import Umbriel's flake module as well.
      nixosModules.default = {
        imports = [
          umbriel.nixosModules.default
          oberonModule
        ];
      };
      # A whole system around it, as the installer sets it up.
      nixosModules.os = {
        imports = [
          self.nixosModules.default
          (import ./nix/os.nix { inherit sources; })
        ];
      };
      # Oberon alone, for systems that already import Umbriel's module.
      nixosModules.oberon = oberonModule;
      homeModules.default = homeModule;

      devShells = forEachSystem (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            libxkbcommon # xkbcli, for the keymap test
            nodejs # runs the page tests
          ];
        };
      });

      formatter = forEachSystem (pkgs: pkgs.nixfmt-tree);

      checks = forEachSystem (
        pkgs:
        let
          system = pkgs.stdenv.hostPlatform.system;
          oberon = self.packages.${system}.default;
          # A homeserver-style system that imports Oberon the way a user would.
          host = extra: nixpkgs.lib.nixosSystem {
            inherit system;
            modules = [
              self.nixosModules.default
              ./nix/example-host.nix
              extra
            ];
          };
          nixos = host { };
          etc = nixos.config.environment.etc;
          # The same host with HTTPS for the remote (example values only).
          httpsHost = credentialsFile: host {
            programs.oberon.https = {
              enable = true;
              domain = "tv.example.com";
              inherit credentialsFile;
            };
            security.acme.acceptTerms = true;
            security.acme.defaults.email = "admin@example.com";
          };
          nixosHttps = httpsHost "/run/secrets/cloudflare-dns";
          vhost = nixosHttps.config.services.nginx.virtualHosts."tv.example.com";
          # The same host with the DNS token given as a Nix path: evaluation
          # must fail, by type or by assertion.
          storeSecretRefused =
            !(builtins.tryEval
              (httpsHost "${pkgs.writeText "cf.env" "CF_DNS_API_TOKEN=x"}").config.system.build.toplevel.drvPath
            ).success;
          # Runs Go tests that need more than the package's own.
          goCheck = name: tools: script:
            pkgs.runCommand name { nativeBuildInputs = [ pkgs.go ] ++ tools; } ''
              export HOME=$TMPDIR GOCACHE=$TMPDIR/go-cache GOFLAGS=-mod=vendor CGO_ENABLED=0
              cp -r ${oberon.src} $TMPDIR/src && chmod -R u+w $TMPDIR/src && cd $TMPDIR/src
              cp -r ${oberon.goModules} vendor
              ${script}
              touch $out
            '';
        in
        {
          package = oberon;

          # Types and clicks through the virtual keyboard and pointer into
          # wev on a headless wlroots compositor (sway), and checks what wev saw.
          virtual-input =
            goCheck "oberon-virtual-input" (with pkgs; [ sway-unwrapped wev ]) ''
              export XDG_RUNTIME_DIR=$TMPDIR/run
              mkdir -m 700 $XDG_RUNTIME_DIR
              go test -c -o $TMPDIR/wltest ./internal/wl

              echo "exec stdbuf -oL wev > $TMPDIR/wev.log 2>&1" > $TMPDIR/sway.conf
              WLR_BACKENDS=headless WLR_HEADLESS_OUTPUTS=1 WLR_LIBINPUT_NO_DEVICES=1 WLR_RENDERER=pixman \
                sway -c $TMPDIR/sway.conf > $TMPDIR/sway.log 2>&1 &
              sock=""
              for i in $(seq 100); do
                sock=$(cd $XDG_RUNTIME_DIR && ls wayland-? 2>/dev/null | head -n1)
                [ -n "$sock" ] && break
                sleep 0.2
              done
              [ -n "$sock" ] || { cat $TMPDIR/sway.log; exit 1; }
              # Wait for wev's window to be mapped, not a fixed time: CI
              # runners can be slow.
              for i in $(seq 100); do
                grep -q "xdg_surface] configure" $TMPDIR/wev.log 2>/dev/null && break
                sleep 0.2
              done
              sleep 1
              WAYLAND_DISPLAY=$sock OBERON_LIVE_WAYLAND=1 $TMPDIR/wltest -test.run 'TestLive$' -test.v \
                || { cat $TMPDIR/sway.log $TMPDIR/wev.log; exit 1; }
              sleep 1
              kill %1 && wait %1 || true
              grep -q "utf8: 'é'" $TMPDIR/wev.log || { cat $TMPDIR/wev.log; exit 1; }
              grep -q "depressed: 00000004: Control" $TMPDIR/wev.log
              grep -q "sym: Return" $TMPDIR/wev.log
              grep -q "button: 272 (left), state: 1" $TMPDIR/wev.log
              grep -q "axis: 0 (vertical), value: 15" $TMPDIR/wev.log

              # The same keyboard in a real browser, which looks at more of a
              # key than its symbol.
              export FONTCONFIG_FILE=${pkgs.makeFontsConf { fontDirectories = [ pkgs.geist-font ]; }}
              WLR_BACKENDS=headless WLR_HEADLESS_OUTPUTS=1 WLR_LIBINPUT_NO_DEVICES=1 WLR_RENDERER=pixman \
                sway -c /dev/null > $TMPDIR/sway2.log 2>&1 &
              sleep 1
              for i in $(seq 100); do
                sock=$(cd $XDG_RUNTIME_DIR && ls wayland-? 2>/dev/null | head -n1)
                [ -n "$sock" ] && break
                sleep 0.2
              done
              WAYLAND_DISPLAY=$sock OBERON_LIVE_WAYLAND=1 OBERON_CHROMIUM=${nixpkgs.lib.getExe pkgs.chromium} \
                $TMPDIR/wltest -test.run TestLiveBrowser -test.v | tee browser.log
              grep -q -- "--- PASS: TestLiveBrowser" browser.log
              kill %% || true
            '';

          # The phone's page, the app store on both screens and the installer in
          # a real browser: the *Page tests in internal/.
          pages =
            goCheck "oberon-pages" [ pkgs.nodejs ] ''
              export FONTCONFIG_FILE=${pkgs.makeFontsConf { fontDirectories = [ pkgs.geist-font ]; }}
              export OBERON_CHROMIUM=${nixpkgs.lib.getExe pkgs.chromium}
              export OBERON_ICONS=${nixos.config.programs.oberon.store.icons}
              export OBERON_XKB=${pkgs.xkeyboard_config}/share/X11/xkb
              export OBERON_ZONEINFO=${pkgs.tzdata}/share/zoneinfo
              go test ./internal/remote ./internal/installer -run 'Page|TestLocales' -v | tee log
              for t in TestPhonePage TestTerminalPage TestScriptsPage TestScreensPage TestStorePages TestSystemPages TestInstallerPage TestInstallerPageGitHub TestLocales; do
                grep -q -- "--- PASS: $t" log
              done
            '';

          # Every app in the list is still in nixpkgs.
          catalog =
            let
              ids = map (a: a.id) (nixpkgs.lib.importJSON ./internal/store/catalog.json);
              gone = builtins.filter (
                id: !(nixpkgs.lib.isDerivation (nixpkgs.lib.attrByPath (nixpkgs.lib.splitString "." id) null pkgs))
              ) ids;
            in
            pkgs.runCommand "oberon-catalog" { gone = toString gone; } ''
              [ -z "$gone" ] || { echo "Not in nixpkgs, run tools/catalog: $gone"; exit 1; }
              touch $out
            '';

          # The module's config.json passes the daemon's own checks, and the
          # Umbriel config it installs for the Oberon session passes the pinned Umbriel's
          # `umbriel config validate`.
          module-config =
            pkgs.runCommand "oberon-module-config"
              { nativeBuildInputs = [ oberon (umbrielFor pkgs) pkgs.jq pkgs.imagemagick ]; }
              ''
                export HOME=$TMPDIR
                config=${etc."oberon/config.json".source}
                oberon check --config $config > /dev/null
                # The style options arrive, only as far as they are set.
                test "$(jq -c '[.style, .styles.claude, .styles.vercel.colors, .wallpaper.dim]' $config)" = \
                  '["claude",{"colors":{"accent":"#E0A040"},"roundness":30},{},0]'
                test "$(magick identify -format '%m %w' "$(jq -r .wallpaper.image $config)")" = "JPEG 2560"
                test "$(jq -c .scripts $config)" = '{"free-space":{"ask":false,"name":"","text":"df -h /"}}'
                test "$(grep -c umbriel-screens.toml ${etc."oberon/umbriel.toml".source})" = 1
                test "$(jq -c '[.output, .screens]' $config)" = '["eDP-1",""]'
                # Nobody gets a terminal who didn't turn it on.
                test "$(jq -c .terminal $config)" = null
                test "${builtins.toJSON (nixos.config.systemd.sockets ? oberon-terminal)}" = false
                mkdir -p $TMPDIR/xdg/umbriel
                cp ${etc."oberon/umbriel.toml".source} $TMPDIR/xdg/umbriel/config.toml
                cp ${etc."oberon/umbriel-apps.toml".source} $TMPDIR/xdg/umbriel/umbriel-apps.toml
                cp ${etc."oberon/umbriel-defaults.toml".source} $TMPDIR/xdg/umbriel/umbriel-defaults.toml
                umbriel config validate -c $TMPDIR/xdg/umbriel/config.toml
                grep -q "app-mainsail" $TMPDIR/xdg/umbriel/umbriel-apps.toml
                grep -q "umbriel \$OBERON_UMBRIEL_ARGS" ${pkgs.writeText "umbriel-exec" (toString nixos.config.systemd.user.services.umbriel.serviceConfig.ExecStart)}
                test "${toString nixos.config.networking.firewall.allowedTCPPorts}" = "8095"
                test "${nixos.config.services.greetd.settings.initial_session.user}" = "tv"
                # App commands find system packages: the unit's PATH
                # has the system profile, and the example's foot is in it.
                case "${nixos.config.systemd.user.services.oberon.environment.PATH}" in
                  *:/run/current-system/sw/bin*) ;;
                  *) echo "oberon.service PATH lacks the system profile"; exit 1 ;;
                esac
                test -x ${nixos.config.system.path}/bin/foot
                # A paired phone can't get at files through the browser.
                test "$(jq -c '[.DeveloperToolsAvailability, .AllowFileSelectionDialogs, .URLBlocklist]' \
                  ${etc."chromium/policies/managed/extra.json".source})" = '[2,false,["file://*"]]'
                test "${toString nixos.config.systemd.user.services.oberon.unitConfig.StartLimitIntervalSec}" = "0"
                # One shortcut include, so Umbriel doesn't warn about a duplicate.
                test "$(grep -c umbriel-shortcuts.toml ${etc."oberon/umbriel.toml".source})" = 1
                touch $out
              '';

          # HTTPS for the remote: nginx proxies to the daemon with a DNS-challenge cert.
          https-config = pkgs.runCommand "oberon-https-config" { } ''
            test "${vhost.locations."/".proxyPass}" = "http://127.0.0.1:8095"
            test "${nixosHttps.config.programs.oberon.publicURL}" = "https://tv.example.com"
            test "${nixosHttps.config.security.acme.certs."tv.example.com".dnsProvider}" = "cloudflare"
            # Tokens in /api/ query strings stay out of nginx's log.
            case "${vhost.locations."/api/".extraConfig}" in *"access_log off"*) ;; *) exit 1 ;; esac
            # A store path for the DNS token is refused.
            test "${builtins.toJSON storeSecretRefused}" = "true"
            # The whole system still evaluates:
            echo ${builtins.unsafeDiscardStringContext nixosHttps.config.system.build.toplevel.drvPath}
            touch $out
          '';

          # The whole example system builds: Umbriel, greetd, Chromium, Oberon.
          example-host = nixos.config.system.build.toplevel;
        }
        // nixpkgs.lib.optionalAttrs (system == "x86_64-linux") {
          # Boots the TV in a virtual machine; needs KVM.
          boot = import ./nix/boot-test.nix {
            inherit pkgs;
            module = self.nixosModules.default;
          };
          # The examples in docs/guide.md: all of them evaluate, and the
          # services start in a virtual machine.
          guide = (guideFor pkgs).check;
          guide-services = (guideFor pkgs).services;
          # Installs from the ISO on an empty computer, and gets an app.
          install-efi = import ./nix/install-test.nix { inherit pkgs installer; efi = true; };
          # A config in a private repository, on a stand-in for GitHub.
          github = import ./nix/github-test.nix { inherit pkgs installer self lock; };
          install-bios = import ./nix/install-test.nix { inherit pkgs installer; efi = false; };
        }
      );
    };
}
