# The files of /etc/nixos that are the same on every TV. The installer adds
# configuration.nix, machine.nix and hardware-configuration.nix.
{ lib, runCommand, writeText, self, lock, extra }:

let
  # A TV follows the release branch of Oberon's repository, which only moves
  # when the tests pass, and starts at the version of this ISO.
  # An ISO built from uncommitted files has no version there, so it points at
  # its own copy.
  clean = self ? rev;
  url = if clean then "github:OmarDardery/oberon/release" else "path:${self}";
  repo = if clean then { type = "github"; owner = "OmarDardery"; repo = "oberon"; } else { type = "path"; path = "${self}"; };
  original = repo // lib.optionalAttrs clean { ref = "release"; };
  locked = repo // { inherit (self) narHash lastModified; } // lib.optionalAttrs clean { inherit (self) rev; };

  # "follows" are paths from the root, which is one step further away now.
  deeper = node: node // lib.optionalAttrs (node ? inputs) {
    inputs = lib.mapAttrs (_: i: if lib.isList i then [ "oberon" ] ++ i else i) node.inputs;
  };
  flakeLock = {
    version = 7;
    root = "root";
    nodes = lib.mapAttrs (_: deeper) (removeAttrs lock.nodes [ "root" ]) // {
      root.inputs.oberon = "oberon";
      oberon = { inherit original locked; inherit (deeper lock.nodes.root) inputs; };
    };
  };
in
runCommand "oberon-etc-nixos" { } ''
  mkdir $out
  cp ${writeText "flake.nix" ''
    # Where this TV's system comes from. Its settings are in configuration.nix,
    # and what belongs to this computer alone in machine.nix.
    {
      description = "Oberon TV";

      inputs.oberon.url = "${url}";

      outputs =
        { oberon, ... }:
        {
          nixosConfigurations = oberon.lib.tv [ ./configuration.nix ./machine.nix${lib.optionalString (extra != null) " \"\${oberon}/${extra}\""} ];
        };
    }
  ''} $out/flake.nix
  cp ${writeText "flake.lock" (builtins.toJSON flakeLock)} $out/flake.lock
''
