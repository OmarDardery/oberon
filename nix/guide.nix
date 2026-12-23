# The examples in docs/guide.md. They are whole files, and the same files are in
# docs/examples, where Nix can import them. `cd site && go run . -examples`
# writes them from the guide, and this refuses any difference.
{ pkgs, self }:

let
  inherit (pkgs) lib;

  dir = ../docs/examples;
  # Every nix or ini block starts with its file's name, such as "# steam.nix".
  # Between two fences is either text or a block, in turns.
  shown = lib.concatLists (
    lib.imap0 (
      i: text:
      let
        lines = lib.splitString "\n" text;
        name = lib.removePrefix "# " (lib.elemAt lines 1);
      in
      lib.optional (lib.mod i 2 == 1 && lib.elem (lib.head lines) [ "nix" "ini" ]) {
        inherit name;
        value = lib.concatStringsSep "\n" (lib.tail lines) + "\n";
      }
    ) (lib.splitString "\n```" ("\n" + builtins.readFile ../docs/guide.md))
  );
  files = lib.mapAttrs (name: _: builtins.readFile (dir + "/${name}")) (builtins.readDir dir);
  same = lib.length shown == lib.length (lib.attrNames files) && lib.listToAttrs shown == files;

  # What the installer writes, as far as a config needs it.
  machine = {
    nixpkgs.hostPlatform = "x86_64-linux";
    boot.loader.systemd-boot.enable = true;
    fileSystems."/" = { device = "/dev/disk/by-label/nixos"; fsType = "ext4"; };
    users.users.admin = { isNormalUser = true; extraGroups = [ "wheel" "networkmanager" ]; };
    system.stateVersion = lib.trivial.release;
  };

  modules = lib.genAttrs (lib.filter (n: lib.hasSuffix ".nix" n && n != "flake.nix") (lib.attrNames files)) (n: dir + "/${n}");

  # Each one alone, so that none leans on another, and all at once.
  systems =
    let
      tv = extra: (self.lib.tv ([ machine ] ++ extra)).default;
      flake = (import (dir + "/flake.nix")).outputs {
        # Its machine.nix is on the TV only.
        oberon.lib.tv = files: self.lib.tv (map (f: if builtins.isPath f && baseNameOf f == "machine.nix" then machine else f) files);
        my-app.packages.x86_64-linux.default = pkgs.writeShellScriptBin "my-app" "";
      };
    in
    lib.mapAttrs (_: file: tv [ file ]) modules
    // {
      "everything at once" = tv (lib.attrValues modules);
      "flake.nix" = flake.nixosConfigurations.default;
    };
in
assert lib.assertMsg same "docs/examples isn't what docs/guide.md shows. Run: cd site && go run . -examples";
{
  # The whole system evaluates with each example, and the daemon accepts the
  # tiles. Nothing big is built.
  check = pkgs.runCommand "oberon-guide" { nativeBuildInputs = [ self.packages.${pkgs.stdenv.hostPlatform.system}.default pkgs.jq ]; } ''
    export HOME=$TMPDIR
    ${lib.concatStrings (lib.mapAttrsToList (name: system: ''
      echo ${lib.escapeShellArg name}: ${builtins.unsafeDiscardStringContext system.config.system.build.toplevel.drvPath}
      oberon check --config ${system.config.environment.etc."oberon/config.json".source} > /dev/null
    '') systems)}
    # The tiles that the page promises.
    test "$(jq -r '.apps | keys | join(" ")' ${systems."everything at once".config.environment.etc."oberon/config.json".source})" = \
      "adguard films gimp jellyfin printer router steam system youtube"
    test "$(jq -r '.apps | keys | join(" ")' ${systems."flake.nix".config.environment.etc."oberon/config.json".source})" = "films gimp my-app system"
    touch $out
  '';

  # The services start and answer. There is no printer, so Klipper waits for it.
  services = pkgs.testers.runNixOSTest {
    name = "oberon-guide-services";
    nodes.machine = {
      imports = [ self.nixosModules.default modules."printer.nix" modules."jellyfin.nix" modules."adguard.nix" ];
      virtualisation.memorySize = 3072;
      virtualisation.diskSize = 4096;
      users.users.admin.isNormalUser = true;
      # Only what the page asks for is tested here, not the screen.
      programs.oberon = { enable = true; autoLogin = false; };
    };
    testScript = ''
      machine.wait_for_unit("klipper.service")
      machine.wait_for_unit("moonraker.service")
      with subtest("Mainsail opens, and Moonraker behind it reaches Klipper"):
          machine.wait_until_succeeds("curl -fsS http://127.0.0.1/ | grep -i '<title>Mainsail'", timeout=300)
          machine.wait_until_succeeds("curl -fsS http://127.0.0.1/server/info | grep '\"klippy_connected\": *true'", timeout=300)
          print(machine.succeed("curl -sS http://127.0.0.1/printer/info; tail -n 20 /srv/printer/logs/klippy.log"))
          machine.wait_until_succeeds("grep -i 'serial.*by-id' /srv/printer/logs/klippy.log", timeout=300)
          machine.fail("grep -E 'Config error|is not a valid config section|Unable to parse' /srv/printer/logs/klippy.log")
      with subtest("A print file and the config can be changed from the page"):
          machine.succeed("echo G28 > /tmp/a.gcode && curl -fsS -F file=@/tmp/a.gcode http://127.0.0.1/server/files/upload")
          machine.succeed("test -s /srv/printer/gcodes/a.gcode")
          machine.succeed("cp /srv/printer/config/printer.cfg /tmp/printer.cfg && echo '# mine' >> /tmp/printer.cfg")
          machine.succeed("curl -fsS -F root=config -F file=@/tmp/printer.cfg http://127.0.0.1/server/files/upload")
          machine.succeed("systemctl restart klipper && grep '# mine' /srv/printer/config/printer.cfg")
      with subtest("Jellyfin and AdGuard Home show their first page"):
          machine.wait_until_succeeds("curl -fsSL http://127.0.0.1:8096/ | grep -i jellyfin", timeout=600)
          machine.wait_until_succeeds("curl -fsSL http://127.0.0.1:3000/ | grep -i adguard", timeout=300)
          machine.succeed("runuser -u admin -- touch /srv/media/film.mkv")
          machine.succeed("runuser -u jellyfin -- ls /srv/media/film.mkv")
    '';
  };
}
