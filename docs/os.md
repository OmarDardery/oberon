# Oberon as an operating system

The Oberon ISO turns a PC or an old laptop into a TV. You need no Linux or Nix knowledge: put the ISO on a USB stick, start the computer from it and answer seven short questions. Underneath it is NixOS, and everything stays an ordinary Nix config that you can edit.

## Install it

**You need** a 64-bit Intel or AMD computer with 4 GB of memory and a disk of 30 GB or more, and a USB stick of 4 GB or more. **The disk you choose is erased completely.** Oberon can't share a disk with Windows.

1. Get the ISO. Until there is a release, it is the `oberon-iso` artifact of the newest [CI run](https://github.com/OmarDardery/oberon/actions/workflows/ci.yml); you have to be signed in to GitHub, and the download is a zip with the ISO in it.
2. Write it to the stick with [balenaEtcher](https://etcher.balena.io) or Rufus (in Rufus choose "DD image"). This erases the stick.
3. Start the computer from the stick. Most computers show a boot menu for F12, F11, F9 or Esc right after the power button. If it refuses the stick, turn off Secure Boot in its setup.
4. Answer the questions:

| Screen | What it asks |
|---|---|
| Language | Your language and country, for apps, the clock and the keyboard |
| Keyboard | The layout, with a field to try it |
| Internet | Wi-Fi or a cable; you can skip it, everything needed is on the stick |
| Time | The nearest city, already chosen from your country |
| Names | The TV's name, a PIN for installing apps, a password for changing files |
| Disk | Every disk with its size and what is on it. None is chosen for you, and the stick isn't in the list |
| Check | The disk once more. You have to type `erase` |

5. Restart and pull out the stick. The home screen comes up by itself. On your phone open `http://<name>.local:8095` and tap **Show code on TV**.

Nothing on the computer changes before the last question. If the computer changed in the meantime, for example because a disk was unplugged, the installer notices and asks again.

## Get apps

**Get apps** on the TV, or **Apps › Get apps** on the phone, has about 2,700 programs from nixpkgs that have a window. Search or pick a category, choose the app, press **Install** and enter the PIN. It downloads, appears as a tile, and nothing else on the screen is interrupted. **Remove this app** is in the tile's options.

- **Proprietary apps** such as Spotify or Steam say so, and are installed only after you agree to that for this app.
- **If something goes wrong** (no internet, a full disk, a power cut), the TV stays as it was. Every change is a complete new version of the system that is switched to at the end, and older versions stay in the start menu for two weeks.
- **Updates** are fetched every night and used from the next restart. The TV's **Settings** can also look for them now.

Without a phone or keyboard at hand: `oberon store search`, `install`, `remove`, `update` and `status` in a terminal, as root.

## Edit it by hand

Press Ctrl+Alt+F2 and log in as `admin` with the password from the installation. The system is in `/etc/nixos`:

| File | What it is |
|---|---|
| `configuration.nix` | The TV's settings. Yours to edit; Oberon never writes to it after the installation |
| `apps.json` | The apps from **Get apps**. Oberon and you both edit it |
| `flake.nix`, `flake.lock` | Where the system comes from, and which version |
| `hardware-configuration.nix` | What the installer found in this computer |

Installing VLC on the TV writes this, and nothing else:

```json
{
  "apps": {
    "vlc": {
      "package": "vlc"
    }
  }
}
```

An entry takes every option of `programs.oberon.apps.<id>`, such as `"name"`, `"color"` or `"order"`, and `"allowUnfree": true` for a proprietary package. Any package of nixpkgs works here, also those that **Get apps** doesn't list; give it a `"command"` if it has no menu entry. Oberon changes only the entry it installs or removes and keeps the rest of the file, also what it doesn't know.

The same app in Nix looks like this, and wins where both set something:

```nix
programs.oberon.apps.vlc = {
  package = pkgs.vlc;
  name = "Films";
};
```

Then rebuild. Apps that are open stay open:

```sh
sudo nixos-rebuild switch --flake /etc/nixos#default
```

If you save one of these files while the TV is installing something, your version stays and the installation is tried again on top of it, or stops and says so.

## On a NixOS machine you already have

The ISO isn't needed for the app installer. With `programs.oberon` imported as in the [README](../README.md):

```nix
programs.oberon.store = {
  enable = true;
  file = ./apps.json; # start with { "apps": {} }
  # flake = "/etc/nixos";        where flake.nix is on the machine
  # configuration = "tv";        its name under nixosConfigurations
  # autoUpdate = true;           update the inputs every night
};
```

Rebuild, then set the PIN with `sudo oberon store set-pin`. The service writes `apps.json` and, for updates, `flake.lock` in that folder, so the folder has to be on the machine itself. It is off by default, and without it nothing of this runs.

`oberon.nixosModules.os` is the whole system of the ISO as a module, and `oberon.lib.tv [ ./configuration.nix ]` makes the `nixosConfigurations` of an installed TV.

## Who may install, and why

An installed app runs as the `tv` user and can do what that user can. So installing is more than pressing buttons on a remote, and it is held to more:

- **Installing, removing and updating take the PIN every time**, from the phone and from the TV itself. A paired phone alone isn't enough, so pairing a guest's phone doesn't let the guest install things. Five wrong PINs lock it for ten minutes, and a restart doesn't reset that.
- **The part with root rights is a small service of its own.** It accepts these requests: install or remove an app, update, restart and turn off. The last two need no PIN, and turning off works only from the TV itself. An app is named by its entry in Oberon's list. It takes no address, no file and no Nix code, so neither a paired phone nor a program on the TV can use it to run something else as root.
- **Only root and the TV's own user can reach it**, over a local socket. Websites can't: the remote refuses requests for other host names and without a paired token.
- **Only what nixpkgs offers is installed**, at the version Oberon was tested with, checked against the signature of cache.nixos.org. The installer says no to packages that it would have to compile for a long time.

What remains: over plain HTTP the PIN crosses your Wi-Fi unencrypted, like everything the remote sends. Someone who is on your Wi-Fi and can read other people's traffic could read it. Use `https` on a network you don't trust. That is also why the PIN and the admin password are two different things.

The installer on the stick listens only on the computer itself, and the live system opens no port.

## How it is built

- `nix/os.nix` is the system around Oberon: Wi-Fi, firmware, a name on the network, quiet start, updates.
- `nix/iso.nix` is the stick. It runs the same Umbriel, browser and home screen as the installed TV, with the installer's page in place of the tiles. If the graphics don't work, you find out before anything is erased.
- `internal/installer` partitions the disk (EFI with systemd-boot, or older computers with GRUB), writes `/etc/nixos` and runs `nixos-install`. The system it installs is on the stick, together with the tools to adapt it to the computer.
- `internal/store/catalog.json` is the app list, made by `tools/catalog` from the package files, names and pictures of nixpkgs. `skipped.txt` next to it says what was left out and why.
- `.github/workflows/update.yml` opens a pull request every week with the newest nixpkgs and app list. **Merging it is what brings installed TVs security updates.** Without it they stay as they are.

Build the ISO yourself with `nix build .#iso`.

## What is tested, and what isn't

`nix/install-test.nix` runs in CI on every pull request, once for a computer with EFI and once for an old one. It starts a virtual computer from the stick, answers the questions with the keyboard, checks that the second disk is untouched, restarts, installs an app on the TV with the PIN, opens it, edits `configuration.nix` and `apps.json` by hand, rebuilds, restarts, and checks that both are still there. That computer has no internet.

Only a real computer can show:

- graphics on real hardware, above all NVIDIA cards, which use the open driver;
- Wi-Fi and Bluetooth hardware, sound over HDMI, suspend and the laptop's lid;
- starting from a stick on various makers' firmware. Secure Boot isn't supported.

Not there yet: installing next to another system, disk encryption, an ISO for ARM computers, and an installer in other languages than English.
