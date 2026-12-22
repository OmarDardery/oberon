# The apps file as options: turns
#   { "apps": { "vlc": { "package": "vlc" } } }
# into programs.oberon.apps. An app that can't be used is left out with a
# reason, instead of breaking the whole system: a later nixpkgs may drop or
# rename a package, and the TV should still get its updates.
{ config, lib, pkgs }:

let
  cfg = config.programs.oberon.store;
  entries = if cfg.enable && cfg.file != null then (lib.importJSON cfg.file).apps or { } else { };

  # Unfree packages come from a second look at the same nixpkgs, so agreeing to
  # one app's licence changes nothing for the rest of the system.
  unfreePkgs = import pkgs.path {
    inherit (pkgs.stdenv.hostPlatform) system;
    inherit (pkgs) overlays;
    config = removeAttrs pkgs.config [ "allowUnfreePredicate" ] // { allowUnfree = true; };
  };

  find =
    _: entry:
    let
      name = entry.package or null;
      from = if entry.allowUnfree or false then unfreePkgs else pkgs;
      # Steam needs its NixOS module, below.
      found = if name == "steam" then config.programs.steam.package else lib.attrByPath (lib.splitString "." name) null from;
      tried = builtins.tryEval (builtins.seq found.drvPath found);
      system = pkgs.stdenv.hostPlatform.system;
    in
    if name == null then
      { value = null; why = null; }
    else if !lib.isString name then
      { value = null; why = "its “package” must be a name in quotes"; }
    else if !(builtins.tryEval (lib.isDerivation found)).value or false then
      { value = null; why = "nixpkgs has no package “${name}” now"; }
    else if tried.success then
      { inherit (tried) value; why = null; }
    else if (found.meta.unfree or false) && !(entry.allowUnfree or false) then
      { value = null; why = "“${name}” is proprietary; add \"allowUnfree\": true to accept its licence"; }
    else if !(lib.meta.availableOn pkgs.stdenv.hostPlatform found) then
      { value = null; why = "“${name}” doesn’t run on this kind of computer (${system})"; }
    else
      { value = null; why = "“${name}” is marked as broken or unsafe in nixpkgs"; };

  looked = lib.mapAttrs find entries;
in
rec {
  left = lib.mapAttrs (_: l: l.why) (lib.filterAttrs (_: l: l.why != null) looked);
  usable = lib.mapAttrs (_: l: l.value) (lib.filterAttrs (_: l: l.value != null) looked);
  hasSteam = lib.any (e: (e.package or null) == "steam") (lib.attrValues entries);
  inherit unfreePkgs;

  # The same options as in Nix, but anything set in Nix wins.
  apps = lib.mapAttrs (
    id: entry:
    lib.mapAttrs (_: lib.mkDefault) (removeAttrs entry [ "package" "allowUnfree" ])
    // { installed = true; }
    // lib.optionalAttrs (usable ? ${id}) { package = lib.mkDefault usable.${id}; }
    // lib.optionalAttrs (entry.package or null == "steam" && !(entry ? command)) {
      command = lib.mkDefault [ "${config.programs.steam.package}/bin/steam" "-gamepadui" ];
    }
  ) (removeAttrs entries (lib.attrNames left));
}
