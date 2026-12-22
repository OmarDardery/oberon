# Oberon

Oberon turns any Linux machine into a TV: a home screen of big tiles that you control from your phone. Import its flake and set `programs.oberon.enable = true;` it brings a pinned, tested release of the Umbriel compositor with it. Apps and websites open fullscreen from the tiles, and a web remote on your phone gives you a d-pad, touchpad and keyboard.

![The Oberon home screen](docs/img/home.png)

## Features

- **Home screen:** rows of big tiles for your apps and websites, a "Running" row, quick buttons (pair a phone, all windows, screen off), an options menu on every tile, and a screensaver with a drifting clock and orbiting moons. In the spirit of Plasma Bigscreen.
- **Apps and websites open fullscreen and keep running.** Each one lives on its own workspace, so switching back is instant. Websites run in their own kiosk browser profile, like installed apps.
- **Five styles** for the TV and the remote: Noctalia, Claude, Vercel, Dardery (navy and cream) and one that takes its colours from your wallpaper. Set them in Nix, change them from the phone or the TV. See [Styles](#styles).
- **Phone remote**, like a TV maker's remote app but for any application:
  - d-pad, OK, Back (hold for Home), Options, Home, volume, media keys, all windows, screen on and off;
  - **touchpad:** drag to move, tap to click, two-finger tap to right click, two-finger drag to scroll, hold then drag to select;
  - **keyboard:** opens your phone's keyboard and types into the app on the TV as you go, in any language;
  - **apps:** open, restart and stop apps, and **add any website as a tile**;
  - **settings:** style and wallpaper, touchpad speed, natural scrolling, vibration, unpair.
- **Installable remote:** over HTTPS, Android and iPhone install the remote as an app. Plain HTTP works too.
- **Get apps:** search about 2,700 programs from nixpkgs on the TV or the phone, and install them with a PIN. Off by default on your own NixOS; see [docs/os.md](docs/os.md).
- **Your config on GitHub:** the TV follows a flake in a repository, which can stay private: sign in with a QR code, sync from the phone, and it goes back by itself if the new config doesn't work. See [docs/github.md](docs/github.md).
- **Environment variables and a backup** on the phone: one file, locked with a password, for the next TV.
- **Pairing** with a 6-digit code shown on the TV.
- **Idle:** screensaver after 5 minutes, screen off after 30 (configurable). Anything you do on the phone counts as activity, and on a dark screen the first key only wakes it. Other programs can hold the screen on, for example while a 3D print runs; it goes off when they are done.
- **A login session called "Oberon"**, next to your usual desktop, like Plasma Bigscreen's.

<img src="docs/img/remote.png" alt="The Oberon phone remote" width="280"> <img src="docs/img/remote-apps.png" alt="Apps and the website form on the remote" width="280"> <img src="docs/img/remote-style.png" alt="The style sheet on the remote" width="280">

## Install it as the whole system

The Oberon ISO turns any PC or old laptop into a TV, with no Linux or Nix knowledge: write it to a USB stick, start from it and answer seven questions. **Get apps** on the TV or the phone then installs programs from nixpkgs behind a PIN, and you can still edit the whole config by hand, or [keep it on GitHub](docs/github.md) and let the TV follow it. See **[Oberon as an operating system](docs/os.md)**.

<img src="docs/img/installer.png" alt="The installer's question about the disk" width="420"> <img src="docs/img/store.png" alt="Get apps on the TV" width="420">

## Install on NixOS

```nix
# flake.nix
{
  inputs.oberon.url = "github:OmarDardery/oberon";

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

### Options

| Option | Default | What it does |
|---|---|---|
| `apps.<id>` | `{}` | Tiles: `name`, `icon`, `color`, `order`, and either `url` (a website) or `command` (a program) |
| `listenAddress`, `port` | `127.0.0.1`, `8095` | Where the remote is served |
| `openFirewall` | `false` | Open the remote's port |
| `idle.screensaverAfter`, `idle.screenOffAfter` | `300`, `1800` | Seconds of no input; `0` turns one off |
| `style`, `styles.<name>.*`, `wallpaper.*` | `"noctalia"` | The look; see [Styles](#styles) |
| `screensaver.app` | built-in clock | An app to show as the screensaver instead |
| `output` | focused screen | The screen to use, for example `"HDMI-A-1"` |
| `browser`, `browserPackage` | Chromium | `"firefox"` works too |
| `umbrielConfig` | `""` | Extra Umbriel settings for the session, such as a keyboard layout |
| `https.*` | off | HTTPS for the remote; see below |
| `allowedHosts` | `[]` | Extra host names the remote may be opened by, such as `"tv.home.arpa"`; see Security |
| `remote.compositorKeys` | `false` | Let paired phones send Super and Ctrl+Alt combos; see Security |
| `apps.<id>.backKey` | `alt+left` for websites, `escape` for programs | What the remote's Back button sends; `"@home"` goes to the home screen instead |
| `screen.dimCommand` | none | Runs when the screen-off timer fires during a hold, for example `[ "brightnessctl" "set" "30%" ]` |
| `apps.<id>.package`, `apps.<id>.program` | none | A nixpkgs package to install and open; its name and picture come from its menu entry |
| `store.enable` | `false` | Installing apps from the TV and the phone, and a [config from GitHub](docs/github.md); see [docs/os.md](docs/os.md) |
| `store.syncEvery` | none | How often to look for a new commit, such as `"15min"` |
| `env`, `environmentFiles` | none | Environment variables for all apps; each app has them too |
| `user`, `createUser`, `autoLogin` | `tv`, `true`, `true` | The TV user and automatic login |

Icons: printer, cube, cpu, server, globe, terminal, code, play, film, music, tv, chart, shield, camera, gamepad, home, settings, clock, calendar, cloud, folder, mail, book, wifi, moon. Anything else shows its first letter.

### Styles

![The five styles](docs/img/styles.png)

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

### Installing the remote as an app (HTTPS)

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

## Command line

```
oberon status                 what is on screen, which apps run
oberon open APP | home        show an app, or the home screen
oberon key KEY                up, down, left, right, select, back, home, menu, playpause, volup, ...
oberon combo ctrl+v           press a key combo
oberon text "hello"           type into the focused app
oberon screen wake|off        screen power
oberon screen idle            for an external idle service: off, but not during a hold
oberon hold printing 600      keep the screen on for 10 minutes
oberon screensaver on|off     for an external idle service
oberon style [NAME|reset]     show or change the style
oberon pair                   show a pairing code and print it
oberon devices                paired phones
oberon unpair NAME|--all      forget one phone, or every one
oberon check --config FILE    validate a config
```

## Built on Umbriel

Oberon is built on [Umbriel](https://github.com/noctalia-dev/umbriel), the Wayland compositor from the [Noctalia](https://github.com/noctalia-dev) developers, and it exists because Umbriel is unusually pleasant to build on. Its IPC gives full JSON snapshots of windows, workspaces and outputs, with typed actions and clear errors. Optional config includes let Oberon add workspaces and window rules without touching anyone's config. It ships `umbriel config validate`, which Oberon's CI runs on every config it generates. Its virtual keyboard and pointer follow the same security rules as everything else, and its NixOS module made bundling it straightforward.

Oberon changes nothing inside the compositor. Everything here was possible with what Umbriel already offers, which says a lot about how carefully it was designed. Thank you to everyone working on Umbriel and Noctalia.

The name comes from Umbriel's neighbour among the moons of Uranus.

## How it works

- **The session.** `oberon-session` starts Umbriel with Oberon's config (`/etc/oberon/umbriel.toml`), which holds a workspace and a fullscreen window rule for every app. The Oberon daemon starts with the session and launches the home screen, a web page in a kiosk browser, then the other websites one by one. If Umbriel crashes, greetd logs in again and everything comes back.
- **Umbriel IPC.** Oberon follows Umbriel's `windows`, `workspaces` and `outputs` events and uses its workspace, focus, fullscreen, overview and screen power actions.
- **Placement.** Chromium (`--kiosk --class`) and Firefox (`--kiosk --name`) both set the window name the rules match; this was checked with real browsers. A window that doesn't is matched by process ID and moved.
- **Remote input.** The daemon is a small Wayland client with a virtual keyboard and a virtual pointer, which Umbriel provides. Its keymap is built on the fly with one key per character, so any language types without a layout. Umbriel reports over the same connection when input at the machine stops (`ext_idle_notifier_v1`), and the daemon counts the idle time from that or from the last thing a phone did.
- **The phone** gets state over Server-Sent Events and sends input over a WebSocket. The home screen and remote are plain HTML, CSS and JS embedded in the Go binary. No JS build step, and one Go dependency: [age](https://age-encryption.org), for the backup.
- **Security.** See below.

## Security

**What a paired phone can do.** Pairing a phone gives it the TV's keyboard and pointer: it can type into whatever is on screen and click anywhere, as the `tv` user. Pair only phones you trust, and forget lost ones in the remote's settings or with `oberon unpair NAME`, which also cuts off a phone that is connected at that moment. Two limits apply by default:

- A phone can't send key combos with Super, or with Ctrl and Alt together, because those are what Umbriel shortcuts use (open a terminal, close a window, quit). The Oberon session defines no shortcuts of its own; add some under `[keybinds]` in `umbrielConfig` if you want a keyboard way to a terminal. Turn on `remote.compositorKeys` to let phones use them too. If your Umbriel shortcuts in the Oberon session use Alt alone, a phone can still reach those.
- Holds, idle hooks and the screensaver switch only work on the local socket (`oberon` on the machine itself).

**On the network.**

- The API listens on 127.0.0.1 unless you choose otherwise. Over plain HTTP on the LAN, a phone's token crosses Wi-Fi unencrypted; on a shared network, use `https`.
- Every API call needs a paired token, except asking for a pairing code, entering one, and the health check. Tokens are random, stored hashed, and never expire until you forget the phone.
- Five wrong codes from one device lock that device out for 10 minutes; other phones can still pair. Thirty wrong codes an hour from all devices together lock pairing for everyone for 10 minutes. Guesses while no code is showing don't count. One device can ask for a new code (which shows the home screen on the TV) at most every 30 seconds, and the app it interrupted comes back when the code goes.
- Requests must name this machine: an IP address, `localhost`, its host name (also with `.local` and `.lan`), the `publicURL` host or one in `allowedHosts`. This stops a web page from reaching the remote by pointing its own name at the TV (DNS rebinding).
- The style's colours can be read without pairing, so the pages look right from the start. The wallpaper, which may be a private photo, can't. A picture sent from the phone is scaled down on the phone first, which also drops the place it was taken.
- With `https`, nginx doesn't log `/api/` requests, because the event stream and the input socket carry the token in the address.
- The pages send a strict Content-Security-Policy.

**Installing apps and following a repository** (`store.enable`, off by default) takes a PIN, and goes through a small root service that accepts only names from Oberon's app list and of repositories on GitHub. [What it accepts and why](docs/os.md#who-may-install-and-why).

**On the machine.** The home screen browser gets a one-time token on its command line, which other local users could read, and swaps it at once for a session token that only works from this machine. The local socket is owner-only. Virtual input cannot approve Umbriel's permission prompts, by Umbriel's own design.

## What is tested

- `go test ./...`: config, the Umbriel client against a fake socket, the Wayland wire protocol against a fake compositor (including long mixed-script text and a compositor that stops answering), pairing limits, host checks, the contrast of every style and of palettes from difficult wallpapers, style overrides and resets, what a phone may send, installing apps (failures, power cuts, edits in the middle, wrong PINs), the installer's choice of disk, the HTTP and WebSocket API, website shortcuts, window placement, and the daemon's idle timers, screensaver, holds, views, app opening and restart after a compositor crash.
- `nix flake check`:
  - `virtual-input`: a headless wlroots compositor (sway) with `wev` receives "Hi é", Ctrl+V, Enter, pointer motion, a click and a scroll from Oberon, and its idle notifications fire and end on a key press;
  - `module-config`: the module's config passes `oberon check`, the session's Umbriel config passes the pinned Umbriel's `umbriel config validate`, and the daemon's PATH finds system packages;
  - `https-config`: the HTTPS option sets up nginx and the certificate, keeps tokens out of the log, and refuses a DNS token in the Nix store;
  - `pages`: in a headless Chromium, the remote's page at phone size (the website form, typing the way Android keyboards compose words, style and wallpaper), the app store on the phone and on the TV with keys only, and the installer from the first question to the last;
  - `catalog`: every app in the list is in the pinned nixpkgs;
  - `github`: a virtual computer is installed from a private repository on a stand-in for GitHub, and syncs with everything that can go wrong;
  - `install-efi`, `install-bios`: a virtual computer is installed from the ISO, starts, gets an app from the TV, is edited by hand and rebuilt; see [docs/os.md](docs/os.md#what-is-tested-and-what-isnt);
  - `boot`: a virtual machine boots into the TV. The login works, the home page loads, tiles open, a dark screen wakes, a chosen style survives restarts, and everything comes back after Umbriel is killed;
  - `example-host`: a whole NixOS system with Oberon builds.
- Not covered by tests: real graphics hardware, sound, and the remote on a real phone.

## Roadmap

- Packages for other distributions (Arch, Fedora, a Flatpak-style bundle), so Oberon isn't NixOS-only.
- A Home Manager-only setup is partly there (`homeModules.default`), without the login session.
- QR code pairing, and showing a website's own icon on its tile.

## License

Not chosen yet. MIT would match Umbriel.

Oberon includes the fonts Geist, Geist Mono and Newsreader under the SIL Open Font License (`web/fonts`). Its wallpaper is drawn by `tools/wallpaper`. The Noctalia palette comes from Noctalia (MIT). The Claude and Vercel styles only take after those sites; Oberon has no connection with Anthropic or Vercel.
