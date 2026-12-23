# Oberon as an operating system

The Oberon ISO turns a PC or an old laptop into a TV. You need no Linux or Nix knowledge: put the ISO on a USB stick, start the computer from it and answer seven short questions. Underneath it is NixOS, and everything stays an ordinary Nix config that you can edit.

## Install it

**You need** a 64-bit Intel or AMD computer with 4 GB of memory and a disk of 30 GB or more, and a USB stick of 4 GB or more. **The disk you choose is erased completely.** Oberon can't share a disk with Windows.

1. Get the ISO from [the newest release](https://github.com/OmarDardery/oberon/releases/latest). For one of a pull request, take the artifact `oberon-iso` of its [CI run](https://github.com/OmarDardery/oberon/actions/workflows/ci.yml).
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

- **Proprietary apps** such as Spotify say so, and are installed only after you agree to that for this app.
- **A few, such as Steam,** change the system itself. The TV doesn't install them; it shows the lines to add to the Nix config instead.
- **If something goes wrong** (no internet, a full disk, a power cut), the TV stays as it was. Every change is a complete new version that is switched to at the end, and older versions of the system stay in the start menu for two weeks.
- **Updates** are fetched every night and used from the next restart. The TV's **Settings** can also look for them now.

Without a phone or keyboard at hand: `oberon store search`, `install`, `remove`, `update` and `status` in a terminal, as root. `oberon store` lists all of them.

## Edit it by hand

Press Ctrl+Alt+F2 and log in as `admin` with the password from the installation. The system is in `/etc/nixos`:

| File | What it is |
|---|---|
| `configuration.nix` | The TV's settings. Yours to edit; Oberon never writes to it after the installation |
| `machine.nix`, `hardware-configuration.nix` | What belongs to this computer: its disks, its parts, how it starts |
| `flake.nix`, `flake.lock` | Where the system comes from, and which version |

An app can be here too, and is then part of the config:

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

Apps from **Get apps** aren't in these files. Oberon adds them with `nix profile add` to a profile of its own, `/nix/var/nix/profiles/oberon/apps`, from the same nixpkgs as the system. An update of the system brings them along. If the config brings an app itself, it leaves the profile. The remote says for each app which of the two it is.

All of it can also be in a repository, with the apps and websites from the screen: see **[Your setup in a repository](config.md)**.

## Variables and backup

**Settings › Environment variables** on the remote sets variables for all apps or one, such as an API key. They stay on the TV, in a file that only its user can read, and an app gets them when it starts. Others can be in the config, with `programs.oberon.env`, `programs.oberon.apps.<id>.env`, and `environmentFiles` for files with secrets.

**Settings › Backup** exports one file with what you added on the TV: variables, apps, websites, scripts, the style and its wallpaper. A new TV imports it, after showing what is in it and what it replaces. It is locked with a password in the format of [age](https://age-encryption.org), so `age -d` opens it too. **Nobody can recover a lost password.** Not in it: the Nix config, the PIN, the admin password, the Wi-Fi, paired phones and the sign-in to GitHub.

## On a NixOS machine you already have

The ISO isn't needed for the app installer. With `programs.oberon` imported as in [Oberon on NixOS](nixos.md):

```nix
programs.oberon.store = {
  enable = true;
  # flake = "/etc/nixos";        where flake.nix is on the machine
  # configuration = "tv";        its name under nixosConfigurations
  # autoUpdate = true;           update the inputs every night
};
```

Rebuild, then set the PIN with `sudo oberon store set-pin`. For updates the service writes `flake.lock` in that folder, so the folder has to be on the machine itself. It is off by default, and without it nothing of this runs.

`oberon.nixosModules.os` is the whole system of the ISO as a module, and `oberon.lib.tv [ ./configuration.nix ]` makes the `nixosConfigurations` of an installed TV.

## Who may install, and why

An installed app runs as the `tv` user and can do what that user can. So installing is more than pressing buttons on a remote, and it is held to more:

- **Everything that changes the system, a variable, a script, a backup or an export takes the PIN**, from the phone and from the TV itself. A paired phone alone isn't enough, so pairing a guest's phone doesn't let the guest install things. Five wrong PINs lock it for ten minutes, five more for twenty, and so on up to a day, until the right one is typed. A restart doesn't reset that.
- **The part with root rights is a small service of its own.** It accepts a short list of requests: install or remove an app, update, go back, connect a repository, restart and turn off. The last two need no PIN, and turning off works only from the TV itself. An app is named by its entry in Oberon's list, and a repository by its name on GitHub; it takes no other address, no file and no Nix code.
- **Connecting a repository hands the system to whoever can push to it.** That is what it is for, so the remote shows the repository and its newest commit and says so before it asks for the PIN.
- **Only root and the TV's own user can reach it**, over a local socket. Websites can't: the remote refuses requests for other host names and without a paired token.
- **Only what nixpkgs offers is installed**, at the version Oberon was tested with, checked against the signature of cache.nixos.org. The installer says no to packages that it would have to compile for a long time.

What remains: over plain HTTP the PIN crosses your Wi-Fi unencrypted, like everything the remote sends: also a variable's value when you set it, and the password of a backup when you export or import one. Someone who is on your Wi-Fi and can read other people's traffic could read them, and the page says so where you type them. With `https` nobody can. That is also why the PIN and the admin password are two different things.

The installer on the stick listens only on the computer itself, and the live system opens no port.

## How it is built

- `nix/os.nix` is the system around Oberon: Wi-Fi, firmware, a name on the network, quiet start, updates.
- `nix/iso.nix` is the stick: NixOS's minimal installer, which has no desktop, with one browser window for the setup. If the graphics don't work, you find out before anything is erased.
- `internal/installer` partitions the disk (EFI with systemd-boot, or older computers with GRUB), writes `/etc/nixos` and runs `nixos-install`. The system it installs is on the stick, together with the tools to adapt it to the computer.
- `internal/store/catalog.json` is the app list, made by `tools/catalog` from the package files, names and pictures of nixpkgs. `skipped.txt` next to it says what was left out and why.
- `.github/workflows/update.yml` opens a pull request every week with the newest nixpkgs and app list. **Merging it is what brings installed TVs security updates.** Without it they stay as they are.

Build the ISO yourself with `nix build .#iso`.

## What is tested, and what isn't

`nix/install-test.nix` runs in CI on every pull request, once for a computer with EFI and once for an old one. It starts a virtual computer from the stick, answers the questions with the keyboard, checks that the second disk is untouched, restarts, installs an app on the TV with the PIN, opens it, edits `configuration.nix` by hand, rebuilds, restarts, and checks that both are still there. That computer has no internet.

`nix/github-test.nix` does it from a private repository, with a stand-in for GitHub: signing in on the stick, a sync, configs with a mistake, that don't build, without Oberon and that break the network, no internet, a wrong name, variables, sops-nix, going back, a renewed and a revoked sign-in, a deploy key, and the way back to the config on the TV. Then it exports what was added on the screen, follows that, and installs another computer from it, which has to look the same.

Only a real computer can show:

- graphics on real hardware, above all NVIDIA cards, which use the open driver;
- Wi-Fi and Bluetooth hardware, a TV on a laptop's HDMI port and its sound, suspend and the laptop's lid;
- starting from a stick on various makers' firmware. Secure Boot isn't supported.

Not there yet: installing next to another system, disk encryption, an ISO for ARM computers, and an installer in other languages than English.
