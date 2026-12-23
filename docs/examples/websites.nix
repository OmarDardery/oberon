# websites.nix
{
  programs.oberon.apps = {
    youtube = {
      name = "YouTube";
      icon = "play";
      url = "https://www.youtube.com/tv";
    };

    router = {
      name = "Router";
      icon = "wifi";
      url = "http://192.168.1.1/";
      startOnBoot = false; # open it only when it is chosen, which saves memory
    };
  };
}
