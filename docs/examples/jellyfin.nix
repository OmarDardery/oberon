# jellyfin.nix
{
  services.jellyfin = {
    enable = true;
    openFirewall = true; # for phones and other computers
  };

  # A folder for the films. "admin" can put files in, and Jellyfin reads them.
  systemd.tmpfiles.rules = [ "d /srv/media 0755 admin users -" ];

  programs.oberon.apps.jellyfin = {
    name = "Jellyfin";
    icon = "film";
    url = "http://127.0.0.1:8096/";
  };
}
