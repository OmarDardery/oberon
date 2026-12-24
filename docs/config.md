# Your setup in a repository

This is optional. A TV works without it, and keeps what you add on the screen by itself.

With it, the TV's whole setup is in a few files on GitHub, and the TV follows them. A new TV can start from the same files, and you see what changed and when. You need a free [GitHub](https://github.com) account, and no Nix: the TV writes the files.

- [From the screen to a repository](#from-the-screen-to-a-repository)
- [Change something](#change-something)
- [What the repository looks like](#what-the-repository-looks-like)
- [Declare apps, websites and settings](#declare-apps-websites-and-settings)
- [How a TV imports a repository](#how-a-tv-imports-a-repository)

## From the screen to a repository

<img src="img/export-phone.png" alt="After an export, the phone says what to do with the files" width="220" align="right">

Set the TV up as you like it first: apps, websites, style. Then:

1. **Export.** On the phone, or on a computer that is paired like one, open **Settings › Setup on GitHub** and press **Export this TV's setup**. You get a zip file. Unzip it.
2. **Look through the files** if the repository will be public. What you wrote into `configuration.nix` by hand is in there as you wrote it. The page says so if a line looks like a password.
3. **Upload.** [Make a repository](https://github.com/new): give it a name such as `my-tv`, choose **Private** if you like, and press **Create repository**. On the next page choose **uploading an existing file**, drop the files in, not the folder around them, and press **Commit changes**.
4. **Follow it.** Back in **Settings › Setup on GitHub**, press **Choose a repository**. For a private one, sign in to GitHub first. Pick it, and press **Use it on this TV**.

The TV builds the same setup from the files. The apps and websites are in the config from then on, so each is there once. You can't remove them on the screen any more; you do that in the repository.

**A new TV** takes the repository in the installer, on the Internet screen, and comes up with the same apps, websites and look.

### What stays on the TV

| Not in the files | Why | How it gets to another TV |
|---|---|---|
| Environment variables | They may be secret | **Settings › Backup** on the phone |
| A website whose address has a password or a key in it | Anyone who reads the file could use it | **Settings › Backup** on the phone |
| A script that seems to have a password or a key in it | The same | **Settings › Backup** on the phone |
| The PIN, the admin password | They are secret | You choose them when you install |
| Wi-Fi, paired phones, the sign-in to GitHub | They belong to one TV | Set them up there |
| Disks and how the computer starts (`machine.nix`) | They belong to one computer | The installer writes them |

An app that Oberon doesn't have in its list, because somebody added it in a terminal, is named in a comment in `tv.nix` and on the page.

## Change something

**In the repository:** open a file on GitHub, press the pencil, change it and press **Commit changes**. Then press **Sync now** on the phone. The TV builds the new setup first. If there is a mistake in it, the TV says so and stays as it is.

**On the TV:** add apps and websites as always. They stay on this TV until you export again: **Export what you added** gives you a new `tv.nix`, which has everything from the old one, also what you wrote there. Upload it in the same way; GitHub replaces the old file. Then sync.

## What the repository looks like

```
my-tv
├── flake.nix           where the system comes from; it names the two files below
├── configuration.nix   the settings: name, language, time, and what you add by hand
├── tv.nix              apps, websites and look, as they were on the screen
└── tv-wallpaper.jpg    your wallpaper, if you sent one from the phone
```

`flake.nix` is short, and you rarely touch it:

```nix
{
  inputs.oberon.url = "github:OmarDardery/oberon/release";

  outputs = { oberon, ... }: {
    nixosConfigurations = oberon.lib.tv [ ./configuration.nix ./tv.nix ];
  };
}
```

`tv.nix` has one line for each thing:

```nix
{ lib, pkgs, ... }:
{
  # The next export starts from this file.
  environment.etc."oberon/tv.nix".source = ./tv.nix;

  # Apps. A name after “pkgs.” is one from https://search.nixos.org/packages
  programs.oberon.apps.vlc.package = pkgs.vlc;
  programs.oberon.apps.kate.package = pkgs.kdePackages.kate;

  # Websites
  programs.oberon.apps.web-news = { name = "News"; url = "https://example.com"; icon = "globe"; order = 1000; startOnBoot = false; };

  # The look
  programs.oberon.style = "claude";
  programs.oberon.wallpaper.image = ./tv-wallpaper.jpg;
}
```

You can split it up as you like: any file that you name in the list in `flake.nix` counts.

There is no `flake.lock` on purpose. Without one, the TV gets the newest Oberon and its apps every night, as it did before. With one, it stays at that version until you change the file; `nix flake lock` makes it, and `nix flake update` moves it on.

## Declare apps, websites and settings

Four rules are enough for all of this:

- A line is `name = value;` with the semicolon at the end.
- Text goes in `"quotes"`. Numbers, `true` and `false` don't.
- Everything goes between the first `{` and the last `}` of the file.
- After `#`, the rest of the line is a note for people.

**An app.** Find its name on [search.nixos.org/packages](https://search.nixos.org/packages) and put it after `pkgs.`. What comes after `apps.` is a short name of your own, in small letters:

```nix
programs.oberon.apps.gimp.package = pkgs.gimp;

# With another name on its tile:
programs.oberon.apps.films = { package = pkgs.vlc; name = "Films"; };
```

It needs a window; a program for the terminal has nothing to show. To remove an app, delete its line.

**A proprietary app** needs this line once. By adding it you agree to the licences of such apps:

```nix
nixpkgs.config.allowUnfree = true;
```

**A website:**

```nix
programs.oberon.apps.youtube = { name = "YouTube"; url = "https://www.youtube.com/tv"; icon = "play"; };
```

The icons are listed [here](nixos.md#options). Websites open at the start, so they are there at once; `startOnBoot = false;` saves the memory. `order = 5;` moves a tile: the lowest number comes first.

**A script with a button** on the phone, as [here](nixos.md#script-buttons):

```nix
programs.oberon.scripts.free-space = { name = "Free space"; text = "df -h /"; };
```

**The look:**

```nix
programs.oberon.style = "vercel";                           # noctalia, claude, vercel, dardery or wallpaper
programs.oberon.styles.vercel.colors.accent = "#E0A040";
programs.oberon.idle.screensaverAfter = 600;                # seconds
```

All of Oberon's options are in [Oberon on NixOS](nixos.md#options).

**Anything else** that the computer can do is a setting of NixOS. Find it on [search.nixos.org/options](https://search.nixos.org/options) and put it into `configuration.nix`:

```nix
time.timeZone = "Africa/Cairo";
services.tailscale.enable = true;                           # reach the TV from elsewhere
services.jellyfin = { enable = true; openFirewall = true; }; # a media server on the same machine
```

Some apps need both, a setting and a tile. [Set up Oberon with Nix](guide.md) has whole files for [Steam](guide.md#steam), [a 3D printer](guide.md#a-3d-printer), [other services](guide.md#services) and [a program from your own flake](guide.md#something-from-your-own-flake).

**A password or a key** never goes into these files as it is, not even in a private repository: every program on the TV can read a config. Set it on the phone under **Settings › Environment variables**, or see [Secrets](github.md#secrets).

**The same setting twice.** If two files say different things, the TV refuses both and names them. Delete one, or write `lib.mkForce` before the value that should win, as in `programs.oberon.style = lib.mkForce "claude";`. The export does that when it has to.

**Several TVs** can share a repository. Each needs a name of its own, so give them a small file each, with `networking.hostName` in it instead of in `configuration.nix`:

```nix
nixosConfigurations = {
  living-room = (oberon.lib.tv [ ./configuration.nix ./tv.nix ./living-room.nix ]).default;
  kitchen = (oberon.lib.tv [ ./configuration.nix ./tv.nix ./kitchen.nix ]).default;
};
```

The TV asks which one it is when you choose the repository.

## How a TV imports a repository

In Nix, a file gets another one with `import ./other.nix`, or by naming it in a list such as `imports = [ ./other.nix ];`. That is for files on the same computer.

A whole repository comes in as an **input of a flake**. A flake is a folder with a `flake.nix`, which says what it needs (`inputs`) and what it has to offer (`outputs`). An input can be an address on GitHub, and Nix downloads it. This is Nix's own way, and nothing special to Oberon.

So the TV keeps one small file of its own, `/etc/nixos/flake.nix`:

```nix
{
  inputs.config.url = "github:me/my-tv";        # your repository

  outputs = { config, ... }: {
    # What it offers, plus what belongs to this computer alone.
    nixosConfigurations.default = config.nixosConfigurations."default".extendModules {
      modules = [ ./machine.nix ];
    };
  };
}
```

`flake.lock` next to it notes the exact commit in use. **Sync now** moves that note to the newest commit, builds the system, and switches to it when that worked. That is why a repository that is broken or gone doesn't break the TV: it goes on with the commit it has.

Oberon writes this file for you when you choose a repository. [Following a repository](github.md) has the details: private repositories, automatic syncs, going back, and whom you trust with it.
