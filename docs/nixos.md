# Oberon on NixOS

For a NixOS machine that you have already. To turn a computer into a TV from nothing, use [the ISO](../README.md#install-it).

```nix
# flake.nix
{
  inputs.oberon.url = "github:OmarDardery/oberon/release";

  outputs = { nixpkgs, oberon, ... }: {
    nixosConfigurations.tv = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        ./configuration.nix
        oberon.nixosModules.default
        {
          programs.oberon = {
            enable = true;
            listenAddress = "0.0.0.0"; # reach the remote from your phone
            openFirewall = true;
            apps = {
              jellyfin = { name = "Jellyfin"; icon = "film";  url = "http://127.0.0.1:8096/"; };
              youtube  = { name = "YouTube";  icon = "play";  url = "https://www.youtube.com/tv"; };
              system   = { name = "System";   icon = "cpu";   command = [ "foot" "--app-id" "oberon.system" "btop" ]; };
            };
          };
        }
      ];
    };
  };
}
```

That's all. After a rebuild and reboot the machine logs a `tv` user straight into the Oberon session. Then open `http://<machine>:8095` on your phone and tap **Show code on TV**.

What `enable = true` sets up:

- Umbriel 1.1.0, the compositor release Oberon is tested with, built exactly as its developers release it;
- the "Oberon" login session, with its own Umbriel config, so a normal Umbriel desktop on the same machine is left alone;
- a `tv` user and automatic login into the Oberon session (`createUser`, `autoLogin`, `user` to change that);
- the Oberon daemon as a user service in that session, Chromium for websites, PipeWire for the volume buttons, and fonts.

Don't also import Umbriel's own NixOS module; Oberon's includes it. If you already import it, use `oberon.nixosModules.oberon`, which leaves Umbriel to you.

## Options

| Option | Default | What it does |
|---|---|---|
| `apps.<id>` | `{}` | Tiles: `name`, `icon`, `color`, `order`, and either `url` (a website) or `command` (a program) |
| `listenAddress`, `port` | `127.0.0.1`, `8095` | Where the remote is served |
| `openFirewall` | `false` | Open the remote's port |
| `idle.screensaverAfter`, `idle.screenOffAfter` | `300`, `1800` | Seconds of no input; `0` turns one off |
| `style`, `styles.<name>.*`, `wallpaper.*` | `"noctalia"` | The look; see [Styles](#styles) |
| `screensaver.app` | built-in clock | An app to show as the screensaver instead |
| `screens` | `"tv"` on a laptop | What to do with a [second screen](#a-laptop-and-a-tv): `"tv"`, `"same"` or `"each"` |
| `output` | none | Always use this screen, for example `"HDMI-A-1"`, and leave the others alone. Turns `screens` off |
| `browser`, `browserPackage` | Chromium | `"firefox"` works too |
| `umbrielConfig` | `""` | Extra Umbriel settings for the session, such as a keyboard layout |
| `https.*` | off | HTTPS for the remote; see [below](#installing-the-remote-as-an-app-https) |
| `allowedHosts` | `[]` | Extra host names the remote may be opened by, such as `"tv.home.arpa"`; see [Security](how-it-works.md#security) |
| `remote.compositorKeys` | `false` | Let paired phones send Super and Ctrl+Alt combos; see [Security](how-it-works.md#security) |
| `apps.<id>.backKey` | `alt+left` for websites, `escape` for programs | What the remote's Back button sends; `"@home"` goes to the home screen instead |
| `screen.dimCommand` | none | Runs when the screen-off timer fires during a hold, for example `[ "brightnessctl" "set" "30%" ]` |
| `apps.<id>.package`, `apps.<id>.program` | none | A nixpkgs package to install and open; its name and picture come from its menu entry |
| `store.enable` | `false` | Installing apps from the TV and the phone, and [following a repository](github.md); see [Oberon as an operating system](os.md) |
| `terminal.enable`, `terminal.users` | `false`, `[]` | A [terminal on the phone](#a-terminal-on-the-phone) for the users named here |
| `scripts.<id>` | `{}` | [Buttons on the phone](#script-buttons) that run a script: `text`, `name`, and `ask` to be asked first |
| `store.syncEvery` | none | How often to look for a new commit, such as `"15min"` |
| `env`, `environmentFiles` | none | Environment variables for all apps and scripts; each app has them too |
| `user`, `createUser`, `autoLogin` | `tv`, `true`, `true` | The TV user and automatic login |

Icons: printer, cube, cpu, server, globe, terminal, code, play, film, music, tv, chart, shield, camera, gamepad, home, settings, clock, calendar, cloud, folder, mail, book, wifi, moon. Anything else shows its first letter.

## Styles

![The five styles](img/styles.png)

| `style` | Where its colours come from |
|---|---|
| `noctalia` (default) | The dark "Noctalia" palette of the [Noctalia shell](https://github.com/noctalia-dev/noctalia) |
| `claude` | The warm greys and clay of claude.com's dark theme |
| `vercel` | The black, white and hairlines of vercel.com |
| `dardery` | The branding of Oberon's author: navy, cream and blue |
| `wallpaper` | Your wallpaper |

```nix
programs.oberon = {
  style = "claude";

  # Change any part of any style. What you leave out stays as it is.
  styles.claude = {
    colors.accent = "#E0A040";
    roundness = 30;               # corners, 0 (square) to 100
    headingFont = "Newsreader";
  };

  # A picture behind the home screen, in every style.
  wallpaper.image = ./wallpaper.jpg;
  wallpaper.dim = 20;             # percent, at least
};
```

- **Colours** in `styles.<name>.colors`: `background`, `surface`, `raised`, `line`, `text`, `muted`, `accent`, `onAccent`, `ring` and `error`, each as `"#RRGGBB"`.
- **Fonts** in `headingFont` and `bodyFont`: Geist, Geist Mono and Newsreader come with Oberon. Add any other to `fonts.packages`; a phone that doesn't have it shows Geist.
- **`wallpaper.image`** takes a file next to your config in any format ImageMagick reads, a path on the machine as a string (`"/home/tv/pic.jpg"`, PNG or JPEG), or `"oberon"` for the picture that comes with Oberon. The `wallpaper` style uses that one too when none is set.
- **Readable text:** the built-in styles and the colours taken from a wallpaper meet WCAG AA (4.5:1), and a wallpaper is dimmed as far as its text needs. If your own colours don't, the remote says which.

**From the phone or the TV.** The remote's Settings › Style has all of the above, and can send a picture from the phone. The TV's **Style** button switches between the five. What you choose there wins over the Nix settings and stays after a restart. **Reset to the NixOS settings** drops it all, including the picture. Choosing the value that Nix has drops only that one. On the command line: `oberon style`, `oberon style vercel`, `oberon style reset`.

## Installing the remote as an app (HTTPS)

Phones only install web apps from HTTPS pages. The simplest way on a home network is a real domain whose DNS record points at the TV's LAN address, with a Let's Encrypt certificate fetched through your DNS provider, so nothing has to be opened to the internet:

```nix
programs.oberon.https = {
  enable = true;
  domain = "tv.example.com";                       # an A record for this → the TV's LAN IP
  credentialsFile = "/run/secrets/cloudflare-dns";  # CF_DNS_API_TOKEN=...
};
security.acme.acceptTerms = true;                  # your agreement to Let's Encrypt's terms
security.acme.defaults.email = "you@example.com";
```

This runs nginx in front of Oberon. It works on every phone with no setup on the phone. The cost is that you need a domain on a DNS provider that lego supports (Cloudflare and many others), and some routers block DNS answers that point to private addresses. The other option, your own certificate authority, needs no domain but means installing a certificate on every phone.

## A terminal on the phone

```nix
programs.oberon.terminal = {
  enable = true;
  users = [ "admin" ];
};
```

The remote's settings then have **Terminal**. It asks for the password that the user has on this machine and opens their shell, with buttons for Esc, Tab, Ctrl, Alt and the arrows, which phone keyboards lack. Closing the page ends the shell and what runs in it, and so does losing the connection or 15 minutes in which nothing happens. For something that takes longer, use `sudo systemd-run COMMAND`. An update of Oberon itself closes the terminal too.

Without `https` the password crosses your network unencrypted. What protects it: [Security](how-it-works.md#security).

## Script buttons

```nix
programs.oberon.scripts.sync-photos = {
  name = "Sync the photos";
  text = "rsync -a ~/Pictures/ nas:photos/";
  ask = true; # before it runs
};
```

It is a button under **Apps › Scripts** on the phone, which shows whether it worked and the end of what it wrote. With `store.enable` you can also add scripts there, with the PIN.

A script is for bash, unless its first line names another program, such as `#!/usr/bin/env python3`. It runs as the TV's user in their home folder and gets the environment variables for all apps. For a password, use one of those (`environmentFiles`, or **Settings › Environment variables** on the phone), not the script. Who may do what: [Security](how-it-works.md#security).

## A laptop and a TV

Plug a TV into a laptop, and the home screen, the open apps and the sound move there. The laptop's own screen turns off. Unplug it, and everything comes back; nothing is closed. **Settings › Screens** on the phone has two other ways:

| On the phone | `screens` | What you see |
|---|---|---|
| TV only | `"tv"` | The laptop's screen is off |
| Same picture | `"same"` | The TV's picture on both, with [wl-mirror](https://github.com/Ferdi265/wl-mirror) |
| An app on each | `"each"` | Two apps. Above the arrows on the phone, choose the screen that it controls |

- With an app on each, there is one home screen and one keyboard: **Home** brings the home screen to the screen that you control, and two phones control the same one.
- If you choose another sound output yourself, it stays until the TV is plugged in or out.
- With two TVs or monitors, choose on the phone which one is the TV. A computer without a screen of its own keeps its screens as they are until you choose there, or set `screens`.
- If `output` is set, Oberon stays on that screen, and the phone doesn't show these settings. Remove it to use them.

## Command line

```
oberon status                 what is on screen, which apps run
oberon open APP | home        show an app, or the home screen
oberon key KEY                up, down, left, right, select, back, home, menu, playpause, volup, ...
oberon combo ctrl+v           press a key combo
oberon text "hello"           type into the focused app
oberon screen wake|off        screen power
oberon screen idle            for an external idle service: off, but not during a hold
oberon screens                what is on which screen
oberon screens tv|same|each   what two screens show; `tv HDMI-A-1` also says which is the TV
oberon screens control eDP-1  the screen that the remote controls, with an app on each
oberon hold printing 600      keep the screen on for 10 minutes
oberon screensaver on|off     for an external idle service
oberon style [NAME|reset]     show or change the style
oberon pair                   show a pairing code and print it
oberon devices                paired phones
oberon unpair NAME|--all      forget one phone, or every one
oberon check --config FILE    validate a config
```
