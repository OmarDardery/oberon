# flake.nix
{
  inputs.oberon.url = "github:OmarDardery/oberon/release";
  inputs.my-app.url = "github:me/my-app";

  outputs = { oberon, my-app, ... }: {
    nixosConfigurations = oberon.lib.tv [
      ./configuration.nix
      ./machine.nix # leave this line out in a repository

      # A tile for the program.
      {
        programs.oberon.apps.my-app = {
          name = "My app";
          icon = "code";
          package = my-app.packages.x86_64-linux.default;
          command = [ "my-app" ];
        };
      }

      # If the flake has a NixOS module, for example with a service:
      # my-app.nixosModules.default
    ];
  };
}
