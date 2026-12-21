{
  description = "Oberon: a TV-style home screen and phone remote for the Umbriel Wayland compositor";

  inputs = {
    nixpkgs.url = "https://channels.nixos.org/nixos-unstable/nixexprs.tar.xz";
    # Only used by `checks`, to validate the generated config with Umbriel itself.
    umbriel = {
      url = "git+https://github.com/noctalia-dev/umbriel";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    { self, nixpkgs, umbriel, ... }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forEachSystem = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      version = "0.1.0+${self.shortRev or self.dirtyShortRev or "local"}";
      packageFor = pkgs: pkgs.callPackage ./nix/package.nix { inherit version; };
      withPackage = module: { pkgs, ... }@args: import module { package = packageFor pkgs; } args;
    in
    {
      packages = forEachSystem (pkgs: rec {
        oberon = packageFor pkgs;
        default = oberon;
      });

      overlays.default = final: _: { oberon = packageFor final; };

      nixosModules.default = withPackage ./nix/nixos-module.nix;
      homeModules.default = withPackage ./nix/home-module.nix;

      devShells = forEachSystem (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            libxkbcommon # xkbcli, for the keymap test
            bun # for JS tooling, should the web UI ever need it
          ];
        };
      });

      formatter = forEachSystem (pkgs: pkgs.nixfmt-tree);

      checks = forEachSystem (
        pkgs:
        let
          system = pkgs.stdenv.hostPlatform.system;
          oberon = self.packages.${system}.default;
          # A NixOS system using the module, evaluated but not built.
          nixos = nixpkgs.lib.nixosSystem {
            inherit system;
            modules = [
              self.nixosModules.default
              {
                boot.loader.grub.enable = false;
                fileSystems."/".device = "nodev";
                system.stateVersion = "26.11";
                programs.oberon = {
                  enable = true;
                  user = "tv";
                  output = "eDP-1";
                  listenAddress = "0.0.0.0";
                  openFirewall = true;
                  apps = {
                    mainsail = { name = "Printer"; icon = "printer"; order = 1; url = "http://127.0.0.1/"; };
                    system = { name = "System"; icon = "cpu"; order = 2; command = [ "foot" "--app-id" "oberon.system" "btop" ]; };
                    clock = { url = "http://127.0.0.1:8096/"; hidden = true; };
                  };
                  screensaver.app = "clock";
                };
              }
            ];
          };
          configFile = nixos.config.systemd.user.services.oberon.environment.OBERON_CONFIG;
        in
        {
          package = oberon;

          # Types and clicks through the virtual keyboard and pointer into
          # wev on a headless wlroots compositor (sway), and checks what wev saw.
          virtual-input =
            pkgs.runCommand "oberon-virtual-input"
              {
                nativeBuildInputs = with pkgs; [ go sway-unwrapped wev coreutils gnugrep ];
                src = oberon.src;
              }
              ''
                export HOME=$TMPDIR GOCACHE=$TMPDIR/go-cache GOFLAGS=-mod=mod CGO_ENABLED=0
                export XDG_RUNTIME_DIR=$TMPDIR/run
                mkdir -m 700 $XDG_RUNTIME_DIR
                cp -r $src $TMPDIR/src && chmod -R u+w $TMPDIR/src
                (cd $TMPDIR/src && go test -c -o $TMPDIR/wltest ./internal/wl)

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
                sleep 2
                WAYLAND_DISPLAY=$sock OBERON_LIVE_WAYLAND=1 $TMPDIR/wltest -test.run TestLive -test.v \
                  || { cat $TMPDIR/sway.log $TMPDIR/wev.log; exit 1; }
                sleep 1
                kill %1 || true
                grep -q "utf8: 'é'" $TMPDIR/wev.log || { cat $TMPDIR/wev.log; exit 1; }
                grep -q "depressed: 00000004: Control" $TMPDIR/wev.log
                grep -q "sym: Return" $TMPDIR/wev.log
                grep -q "button: 272 (left), state: 1" $TMPDIR/wev.log
                grep -q "axis: 0 (vertical), value: 15" $TMPDIR/wev.log
                touch $out
              '';

          # The module's config.json passes the daemon's own checks, and the
          # Umbriel fragment it produces passes `umbriel config validate`.
          module-config =
            pkgs.runCommand "oberon-module-config"
              { nativeBuildInputs = [ oberon umbriel.packages.${system}.default ]; }
              ''
                export HOME=$TMPDIR XDG_CONFIG_HOME=$TMPDIR/config
                mkdir -p $XDG_CONFIG_HOME/umbriel
                oberon check --config ${configFile} | sed -n '/^# Written/,$p' > $XDG_CONFIG_HOME/umbriel/oberon.toml
                printf '[include.optional]\nfiles = ["oberon.toml"]\n' > $XDG_CONFIG_HOME/umbriel/config.toml
                umbriel config validate -c $XDG_CONFIG_HOME/umbriel/config.toml
                test "${toString nixos.config.networking.firewall.allowedTCPPorts}" = "8095"
                touch $out
              '';
        }
      );
    };
}
