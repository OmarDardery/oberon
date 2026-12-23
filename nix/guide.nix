# The examples in docs/guide.md, read out of the page itself, so that it can't
# show something that no longer works.
#
# Every ```nix block there is a whole file and starts with its name, such as
# "# steam.nix". A file that another one names, such as ./printer.cfg, is the
# block with that name.
{ pkgs, self }:

let
  inherit (pkgs) lib;

  # Between two fences is either text or a block, in turns.
  blocks = lib.imap0 (i: text: { inherit i text; }) (lib.splitString "\n```" ("\n" + builtins.readFile ../docs/guide.md));
  named = lib.concatMap (
    { i, text }:
    let
      first = builtins.match "(nix|ini)\n# ([a-z-]+\\.[a-z]+)\n.*" text;
    in
    if lib.mod i 2 == 0 then
      [ ]
    else if first != null then
      [ { name = lib.elemAt first 1; value = lib.removePrefix "${lib.head first}\n" text + "\n"; } ]
    else if lib.hasPrefix "nix\n" text || lib.hasPrefix "ini\n" text then
      throw "docs/guide.md: this example doesn't start with its file name:\n${text}"
    else
      [ ]
  ) blocks;
  text = lib.throwIf (lib.length named != lib.length (lib.attrNames (lib.listToAttrs named)))
    "docs/guide.md: two examples have the same file name" (lib.listToAttrs named);

  # What the installer writes, as far as a config needs it.
  machine = {
    nixpkgs.hostPlatform = "x86_64-linux";
    boot.loader.systemd-boot.enable = true;
    fileSystems."/" = { device = "/dev/disk/by-label/nixos"; fsType = "ext4"; };
    users.users.admin = { isNormalUser = true; extraGroups = [ "wheel" "networkmanager" ]; };
    system.stateVersion = lib.trivial.release;
  };

  files = lib.mapAttrs (
    name: body:
    builtins.toFile name (
      lib.replaceStrings (map (n: "./${n}") (lib.attrNames text) ++ [ "./machine.nix" ])
        (map (n: toString files.${n}) (lib.attrNames text) ++ [ "{ }" ]) body
    )
  ) text;
  modules = lib.filterAttrs (n: _: lib.hasSuffix ".nix" n && n != "flake.nix") files;

  # Each one alone, so that none leans on another, and all at once.
  systems =
    let
      tv = extra: (self.lib.tv ([ machine ] ++ extra)).default;
      flake = (import files."flake.nix").outputs {
        oberon = self;
        my-app.packages.x86_64-linux.default = pkgs.writeShellScriptBin "my-app" "";
      };
    in
    lib.mapAttrs (_: file: tv [ file ]) modules
    // {
      "everything at once" = tv (lib.attrValues modules);
      "flake.nix" = flake.nixosConfigurations.default.extendModules { modules = [ machine ]; };
    };
in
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
      imports = [ self.nixosModules.default files."printer.nix" files."jellyfin.nix" files."adguard.nix" ];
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
