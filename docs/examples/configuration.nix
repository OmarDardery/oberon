# configuration.nix
{ pkgs, ... }:
{
  imports = [
    ./apps.nix
  ];

  networking.hostName = "tv";
  time.timeZone = "Africa/Cairo";
  i18n.defaultLocale = "en_US.UTF-8";
}
