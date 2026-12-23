# Set up Oberon with Nix

Most of Oberon can be set up from the sofa. This guide is for the rest: Steam, a printer, a media server, a program of your own. You write down what the computer should have, and it builds itself to match. You need no Nix knowledge. Every example is a whole file that you can paste.

- [Where the config is](#where-the-config-is)
- [Apply a change](#apply-a-change)
- [Undo a change](#undo-a-change)
- [Add an app](#add-an-app)
- [Add a website](#add-a-website)
- [Steam](#steam)
- [Something from your own flake](#something-from-your-own-flake)
- [A config repository](#a-config-repository)
- [Services](#services)
- [A 3D printer](#a-3d-printer)
- [Jellyfin, for your films](#jellyfin-for-your-films)
- [AdGuard Home, against ads](#adguard-home-against-ads)
- [What was tested](#what-was-tested)

## Where the config is

On a computer that you installed from the ISO, it is in the folder `/etc/nixos`:

| File | What it is |
|---|---|
| `configuration.nix` | Your settings. Oberon never writes to it after the installation |
| `flake.nix` | Where the system comes from |
| `machine.nix`, `hardware-configuration.nix` | The disks and parts of this computer. Leave them |

If your computer follows [a repository on GitHub](config.md), `configuration.nix` and `flake.nix` are there instead, and you edit them on GitHub.

This guide puts each thing into a small file of its own, next to `configuration.nix`. One line in `configuration.nix` turns it on, and deleting that line turns it off again. With the first one from this guide, the file looks like this. Yours has your own name, language and time in it; keep those, and add only the `imports` part:

```nix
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
```

### Edit it from your own computer

Pasting is easier from a laptop than on the TV. For that the TV has to accept SSH, a way to log in over the network. Once, on the TV:

1. Connect a keyboard, press Ctrl+Alt+F2, and log in as `admin` with the password from the installation.
2. Type `sudo nano /etc/nixos/ssh.nix`, and type this file:

```nix
# ssh.nix
{
  services.openssh.enable = true;
}
```

3. Save with Ctrl+O and Enter, and close with Ctrl+X.
4. Add `./ssh.nix` to `imports` in `configuration.nix` in the same way, and [apply it](#apply-a-change).

From then on, type `ssh admin@tv.local` in a terminal on your laptop, with your TV's name instead of `tv`. It asks for the same password, so choose a long one: anyone on your network can try. Ctrl+Alt+F1 on the TV brings the home screen back.

## Apply a change

```sh
sudo nixos-rebuild switch --flake /etc/nixos#default
```

This builds the new system first and switches to it at the end. If there is a mistake in a file, it says so and nothing changes. Apps that are open stay open.

To try something that is gone after a restart, write `test` instead of `switch`.

If your computer follows a repository, commit the change there and press **Sync now** on the phone, under **Settings › Setup on GitHub**. The command above doesn't fetch it.

## Undo a change

1. Take the file out of `imports` in `configuration.nix`, or change back what you changed.
2. Apply it again.

If you need the old system back at once:

```sh
sudo nixos-rebuild switch --rollback
```

Then still do step 1. The files haven't changed, and the update at night would build them again.

If the computer doesn't start properly any more, restart it and choose an older version in the start menu. They stay there for about two weeks. With a repository, **Go back to the version before** on the phone does the same.

Undoing brings back programs and settings. It doesn't bring back data, such as a film that you deleted.

## Add an app

**Get apps** on the TV is the quickest way. Put an app here if you want it in your files, or if the TV doesn't list it.

Search for it on [search.nixos.org/packages](https://search.nixos.org/packages), and write its name after `pkgs.`:

```nix
# apps.nix
{ pkgs, ... }:
{
  programs.oberon.apps = {
    # The tile takes its name and picture from the app.
    gimp.package = pkgs.gimp;

    # Or choose them. The lowest order comes first.
    films = {
      package = pkgs.vlc;
      name = "Films";
      order = 1;
    };

    # A program without a window of its own runs in a terminal (foot).
    system = {
      name = "System";
      icon = "cpu";
      command = [ "foot" "--app-id" "oberon.system" "btop" ];
      backKey = "@home"; # Back on the remote goes to the home screen
    };
  };

  # What the command above needs.
  environment.systemPackages = [ pkgs.foot pkgs.btop ];
}
```

`gimp`, `films` and `system` are names that you make up, in small letters. The icons are listed under [Options](nixos.md#options).

## Add a website

```nix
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
```

## Steam

**Get apps** can't install Steam. It needs changes to the system itself, such as 32-bit graphics drivers and access to controllers, and its licence isn't a free one. In the config it is short:

```nix
# steam.nix
{
  # You agree to the licences of programs that aren't free software.
  nixpkgs.config.allowUnfree = true;

  programs.steam.enable = true;

  programs.oberon.apps.steam = {
    name = "Steam";
    icon = "gamepad";
    # Big Picture, the view for a TV and a controller.
    command = [ "steam" "-tenfoot" ];
    appId = "steam";
  };
}
```

1. Add `./steam.nix` to `imports` and apply it.
2. Open the tile. The first start downloads Steam's own files and takes a few minutes.
3. Log in, with your phone as the keyboard.

Games need a graphics card that can run them, and space on the disk. Drivers for Intel and AMD are there already.

If `nixpkgs.config.allowUnfree` is in another file too, that is fine, as long as both say `true`.

## Something from your own flake

A flake is a folder or repository with a `flake.nix`, which says what it needs (`inputs`) and what it offers (`outputs`). If your program has one, name it as an input and use what it offers. This is the whole `flake.nix` of a TV with a program from `github:me/my-app`:

```nix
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
```

`command` is the program's name, as you would type it in a terminal. Leave it out if the program comes with a menu entry (a `.desktop` file).

The TV updates its inputs every night, so it also gets the newest commit of `my-app`. To get it now, run `sudo nix flake update my-app --flake /etc/nixos`, and apply. To stay at one version, name it: `github:me/my-app/v1.2`.

## A config repository

Keep the files on GitHub if you want a history, or a second computer with the same setup. The TV writes the first version for you, and follows it from then on: [Your setup in a repository](config.md).

- **The files from this guide** go into the repository next to `configuration.nix`, with the same `imports`. The export doesn't include them, but it names them, so you can add them yourself.
- **A repository that you have already** works if its flake has a `nixosConfigurations` or `nixosModules` with Oberon in it. [Following a repository](github.md) has the details, also for private ones.
- **A NixOS computer that you have already** needs no ISO: [Oberon on NixOS](nixos.md).

Never write a password into these files, not even in a private repository. [Secrets](github.md#secrets) says where it goes.

## Services

A service is a program that runs in the background, whether the screen is on or not. NixOS has a ready setting for many of them. Search for one on [search.nixos.org/options](https://search.nixos.org/options) by its name, for example `services.jellyfin`.

Most follow the same three steps:

1. Turn it on with `services.NAME.enable = true;`.
2. Open its port in the firewall if other devices should reach it.
3. Give it a tile. Many have a web page, and on the TV itself its address starts with `http://127.0.0.1`.

Services on your home network aren't made for the open internet. Don't forward their ports in your router.

## A 3D printer

[Klipper](https://www.klipper3d.org) moves the printer, [Moonraker](https://moonraker.readthedocs.io) lets other programs talk to Klipper, and [Mainsail](https://docs.mainsail.xyz) is the page where you upload and start prints. All three run on the computer behind the TV, connected to the printer with a USB cable.

**Before you start,** the printer's board needs Klipper's firmware. That is different for each board and isn't part of this guide: see [Klipper's installation page](https://www.klipper3d.org/Installation.html).

**1. Find the printer.** Connect and switch it on, and run:

```sh
ls /dev/serial/by-id/
```

It prints a name such as `usb-Klipper_stm32g0b1xx_1234-if00`.

**2. Make `printer.cfg`,** next to the other files. If you have one from a working printer, use that. Otherwise start with this one, with your own name after `by-id/`. It connects to the board and moves nothing:

```ini
# printer.cfg
[mcu]
serial: /dev/serial/by-id/usb-Klipper_stm32g0b1xx_1234-if00

# No motors and heaters yet. Klipper has examples for many printers:
# https://github.com/Klipper3d/klipper/tree/master/config
[printer]
kinematics: none
max_velocity: 100
max_accel: 1000

# Mainsail needs these.
[virtual_sdcard]
path: /srv/printer/gcodes

[pause_resume]

[display_status]
```

**3. Make `printer.nix`:**

```nix
# printer.nix
{
  # One user for Klipper and Moonraker, who may use the USB port.
  users.groups.klipper = { };
  users.users.klipper = {
    isSystemUser = true;
    group = "klipper";
    extraGroups = [ "dialout" ];
  };

  # The printer's files.
  systemd.tmpfiles.rules = [
    "d /srv/printer 0750 klipper klipper -"
    "d /srv/printer/config 0750 klipper klipper -"
    "d /srv/printer/gcodes 0750 klipper klipper -"
    "d /srv/printer/logs 0750 klipper klipper -"
  ];

  services.klipper = {
    enable = true;
    user = "klipper";
    group = "klipper";
    configFile = ./printer.cfg;
    # Copy printer.cfg once, and then leave it to you and Mainsail.
    mutableConfig = true;
    configDir = "/srv/printer/config";
    logFile = "/srv/printer/logs/klippy.log";
  };

  services.moonraker = {
    enable = true;
    user = "klipper";
    group = "klipper";
    stateDir = "/srv/printer";
    settings = {
      # Who may use the printer without a login: this computer and the home
      # network. Yours may start with other numbers.
      authorization.trusted_clients = [
        "127.0.0.1"
        "192.168.0.0/16"
      ];
      history = { };
      octoprint_compat = { }; # lets slicers send prints
    };
  };

  services.mainsail = {
    enable = true;
    nginx = {
      default = true;
      # Print files can be large.
      extraConfig = "client_max_body_size 1024M;";
    };
  };

  # Tell Moonraker which device asks, so that trusted_clients works.
  services.nginx.recommendedProxySettings = true;

  # Mainsail for the other devices at home.
  networking.firewall.allowedTCPPorts = [ 80 ];

  programs.oberon.apps.printer = {
    name = "Printer";
    icon = "printer";
    url = "http://127.0.0.1/";
    keepOnIdle = true; # no screensaver over a print that you watch
  };
}
```

**4. Turn it on.** Add `./printer.nix` to `imports` and apply it. The home screen has a **Printer** tile, and on your laptop Mainsail is at `http://tv.local`.

**5. Set up the printer in Mainsail.** After the first start, edit `printer.cfg` in Mainsail and not next to `printer.nix`. Klipper saves its calibration into it, so Nix leaves the file alone from then on. Keep a copy somewhere: undoing a change doesn't bring it back.

> **Everyone on your home network can start the printer and its heaters** with these settings. Put only your own network into `trusted_clients`, and don't leave a new setup alone while it is hot.

### Keep the screen on while it prints

Oberon turns the screen off after half an hour without input. This asks Klipper once a minute, and holds the screen on while a print runs or is paused:

```nix
# printer-screen.nix
{ config, lib, pkgs, ... }:
let
  hold = pkgs.writeShellApplication {
    name = "printer-hold";
    runtimeInputs = [ pkgs.curl pkgs.gnugrep pkgs.coreutils config.programs.oberon.package ];
    text = ''
      ask='http://127.0.0.1:7125/printer/objects/query?print_stats=state'
      while true; do
        if curl -fsS --max-time 3 "$ask" 2>/dev/null | grep -Eq '"state": *"(printing|paused)"'; then
          oberon hold printing 120 >/dev/null || true
        fi
        sleep 60
      done
    '';
  };
in
{
  systemd.user.services.printer-hold = {
    description = "Keep the screen on while the printer prints";
    wantedBy = [ "graphical-session.target" ];
    partOf = [ "graphical-session.target" ];
    after = [ "graphical-session.target" "oberon.service" ];
    unitConfig.ConditionEnvironment = "OBERON_SESSION=1";
    serviceConfig = {
      ExecStart = lib.getExe hold;
      Restart = "on-failure";
      RestartSec = 10;
    };
  };
}
```

## Jellyfin, for your films

[Jellyfin](https://jellyfin.org) shows your own films, series and music on the TV and on every other device at home.

```nix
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
```

Apply it, open `http://tv.local:8096` on your laptop, and answer Jellyfin's questions there. Choose `/srv/media` as the folder. With [SSH](#edit-it-from-your-own-computer) you can copy a film to it: `scp film.mkv admin@tv.local:/srv/media/`.

## AdGuard Home, against ads

[AdGuard Home](https://adguard.com/adguard-home/overview.html) answers the question "where is this website?" for all devices at home, and gives no answer for ads and trackers.

```nix
# adguard.nix
{
  services.adguardhome = {
    enable = true;
    # Set it up on its own page, which keeps the settings.
    settings = null;
  };

  networking.firewall = {
    allowedTCPPorts = [ 53 3000 ]; # 53 for the questions, 3000 for its page
    allowedUDPPorts = [ 53 ];
  };

  programs.oberon.apps.adguard = {
    name = "AdGuard";
    icon = "shield";
    url = "http://127.0.0.1:3000/";
    startOnBoot = false;
  };
}
```

1. Apply it, open `http://tv.local:3000` on your laptop, and answer its questions. When it asks for the port of the web interface, choose 3000. Port 80 may belong to the printer.
2. In your router, give this computer an address that doesn't change, and enter that address as the DNS server.

While this computer is off, the devices that use it can't open websites. Take the address out of the router before you turn it off for longer.

## What was tested

The examples are also in [docs/examples](examples), and a check refuses any difference from this page. So what was tested is what you see here.

| Example | Fits Oberon's current version | Started in a virtual computer | Run on real hardware |
|---|---|---|---|
| `configuration.nix`, `ssh.nix`, `apps.nix`, `websites.nix` | Yes | No | No |
| `steam.nix` | Yes | No | **No.** Nobody has checked yet that Steam opens in Big Picture and fills the screen |
| `flake.nix` | Yes, with a stand-in for `my-app` | No | No |
| `printer.nix`, `printer.cfg` | Yes | Yes, without a printer: Mainsail opens, Moonraker reaches Klipper and takes a file | **No.** It is a shorter version of the setup on the author's home server |
| `printer-screen.nix` | Yes | No | **No**, as above |
| `jellyfin.nix`, `adguard.nix` | Yes | Yes, as far as their first page | No |

If one doesn't work for you, [say so](https://github.com/OmarDardery/oberon/issues), and it gets fixed here.
