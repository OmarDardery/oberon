# Your config on GitHub

A TV can take its NixOS config from a repository on GitHub and follow it. You push, it syncs. The repository can stay private. Everything is on the remote's page under **Settings › Config from GitHub**, and the installer offers it on its Internet screen, so a new TV starts from your config.

<img src="img/github-sign-in.png" alt="Signing in to GitHub in the installer with a QR code" width="480"> <img src="img/github-phone.png" alt="The TV's config on the phone remote" width="150">

## What goes into the repository

A flake with one of these; when there are several, you choose:

- `nixosConfigurations.NAME`: a whole system, with Oberon in it.
- `nixosModules.NAME`: a part of one that imports Oberon. The TV builds the system around it with the `nixpkgs` input of your flake, or else Oberon's.

The easiest start is a TV set up without it. Copy `flake.nix`, `flake.lock` and `configuration.nix` from its `/etc/nixos`, take `./machine.nix` out of `flake.nix`, and push:

```nix
{
  inputs.oberon.url = "github:OmarDardery/oberon";
  outputs = { oberon, ... }: {
    nixosConfigurations = oberon.lib.tv [ ./configuration.nix ];
  };
}
```

**What belongs to one computer stays on it**, in `/etc/nixos/machine.nix`: its disks, how it starts, its parts, and the user `admin`. It is added to your config and wins over it, so one repository can serve several TVs. A config that needs another disk than those is refused.

Apps from **Get apps**, websites and variables added on the remote aren't in the repository either; **Settings › Backup** keeps those. On the home screen's options and in the remote's app list each app says where it comes from.

## How it syncs

| When | What |
|---|---|
| **Sync now**, or `sudo oberon store sync` | Uses the newest commit at once |
| Every night, with `store.autoUpdate` | Prepares it for the next restart |
| `store.syncEvery = "15min"` | Looks that often, and uses a new commit at once |

A sync evaluates the config, checks it, builds it, and only then switches. If any of that fails, the TV keeps the system and the commit it has, and says why.

After the switch, the home screen has to come back and GitHub has to answer within three minutes, if they did before. Otherwise the TV goes back by itself, because you couldn't mend it from outside. On computers with EFI, a system that fails to start twice also gives way to the one before. **Go back to the version before** undoes the newest change by hand; automatic syncs then skip that commit.

Nothing runs in between: a sync is a request to the service that installs apps, and the two schedules are systemd timers.

The TV pulls. With [deploy-rs](https://github.com/serokell/deploy-rs) your laptop pushes, which needs the TV to be on and root access over SSH from outside; the check after the switch is borrowed from there. [comin](https://github.com/nlewo/comin) pulls too, with a service that is always running. The repository is an ordinary flake, so either works with it as well; use only one of them on a TV.

## Reading a private repository

**Sign in with a code.** The installer and the TV show a QR code for github.com/login/device and a code to type there; the remote has a link and a copy button. You sign in to a GitHub App that may read the files of the repositories that you pick for it, and nothing else. The sign-in is renewed by itself. It ends when you take the App's access away on GitHub, or when the TV was off for six months.

**Or with a key.** The TV makes an SSH key, and you add its public half to one repository under **Settings › Deploy keys**, without write access.

Either is kept in `/var/lib/oberon-store`, which only root can read. It is never in the Nix store, in a log or on a page.

### Registering the GitHub App

Signing in needs a GitHub App, which has to be registered once for Oberon. Until then there is only the key. On GitHub, open **Settings › Developer settings › GitHub Apps › New GitHub App**:

| Field | Value |
|---|---|
| GitHub App name | A free name of at most 34 characters, for example `oberon-tv` |
| Homepage URL | `https://github.com/OmarDardery/oberon` |
| Callback URL | Leave it empty |
| Expire user authorization tokens | Leave it on |
| Request user authorization (OAuth) during installation | Leave it off |
| **Enable Device Flow** | **Turn it on** |
| Webhook › Active | Turn it off |
| Permissions › Repository permissions › **Contents** | **Read-only** (Metadata is added by itself) |
| Where can this GitHub App be installed? | Any account, or only yours if nobody else will use it |

Create it. You need no client secret and no private key. Put the **Client ID** and the App's short name (the end of its address, github.com/apps/**oberon-tv**) into [`nix/github.nix`](../nix/github.nix), for the installer and every TV, or into one config:

```nix
programs.oberon.store.github = { clientId = "Iv23li…"; app = "oberon-tv"; };
```

Both are public.

## Secrets

Don't put a password into the repository as it is, not even a private one: everything in a Nix config can be read by every program on the TV.

- **Simple:** add it on the remote under **Settings › Environment variables**. It stays on the TV, the page never shows it again, and an app gets it when it starts. **Settings › Backup** exports it, locked with a password.
- **In the repository, encrypted:** use [sops-nix](https://github.com/Mic92/sops-nix) or agenix in your own flake. Oberon has nothing to do with it, and it works alongside:

  ```nix
  sops.secrets.tv-env.owner = "tv";
  programs.oberon.environmentFiles = [ config.sops.secrets.tv-env.path ];
  ```

  Set up its key yourself on the TV. `machine.nix` is a good place to say where it is.

## On a NixOS machine that you have already

With `programs.oberon.store.enable`, move what belongs only to that machine from `/etc/nixos/configuration.nix` into `/etc/nixos/machine.nix`, with:

```nix
{
  imports = [ ./hardware-configuration.nix ];
  # boot loader, disks, users with their passwords
  system.stateVersion = "26.05"; # as it was
  programs.oberon.store = { enable = true; flake = "/etc/nixos"; configuration = "default"; };
}
```

Rebuild once, then connect the repository. The old `flake.nix` is kept in `/etc/nixos/local`, and **Stop using GitHub** brings it back. If `/etc/nixos` is a Git repository itself, Oberon leaves it alone; pull there instead.

## Whom you trust

**Whoever can push to the repository controls the TV**, as root. So connecting one takes the PIN, shows the repository and its newest commit first, and says so. Protect the branch, and use two-factor sign-in on GitHub.
