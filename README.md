# Oberon

Oberon turns an old PC or laptop into a TV: a home screen of big tiles, with your phone as the remote. Apps and websites open fullscreen, and you install more from the sofa.

![The Oberon home screen](docs/img/home.png)

**[Website](https://omardardery.github.io/oberon/)** · **[Guide: apps, Steam, a 3D printer and other services with Nix](docs/guide.md)**

You don't need to know Linux to use it. If you do, and you like your setup in files, there is [a part for that](#optional-your-setup-in-files) at the end.

## What it does

- **Your phone is the remote.** Arrows, OK, Back and volume like any remote, and also a touchpad and your phone's own keyboard, in any language. Nothing to install: it is a page that the TV serves in your home.
- **Apps.** Search about 2,700 of them on the TV or the phone, press **Install** and enter your PIN. They are free programs for Linux, such as VLC, plus some proprietary ones such as Spotify.
- **Websites as tiles.** Add any address, and it opens fullscreen like an app.
- **It remembers where you were.** Apps stay open while you use another, so going back is instant.
- **Your look.** Five styles, your own wallpaper, and a screensaver with orbiting moons.
- **It looks after itself.** Updates come at night and are used after the next restart. If one doesn't start, most computers go back to the one before by themselves.

<img src="docs/img/remote.png" alt="The remote on a phone" width="220"> <img src="docs/img/remote-apps.png" alt="Apps on the remote" width="220"> <img src="docs/img/remote-style.png" alt="Choosing a style on the remote" width="220">

## Install it

**You need**

- a PC or laptop with a 64-bit Intel or AMD processor, 4 GB of memory and a disk of 30 GB or more. Most computers from the last ten years are fine;
- a USB stick of 4 GB or more. What is on it will be erased;
- a TV or screen. A laptop's own works too.

> **Installing erases the whole disk that you choose**, with Windows and every file on it. Copy what you want to keep to another place first.

1. **Download** the file that ends in `.iso` from [the newest release](https://github.com/OmarDardery/oberon/releases/latest).
2. **Put it on the USB stick** with [balenaEtcher](https://etcher.balena.io), a free program for Windows, Mac and Linux: choose the file, choose the stick, press **Flash!**.
3. **Start the computer from the stick.** Leave it in, restart, and press the key for the boot menu again and again right after the start. It is mostly F12, F11, F9 or Esc. Choose the USB stick there. If the computer refuses it, turn off "Secure Boot" in its settings.
4. **Answer seven questions** on the screen: language, keyboard, internet, time, names, disk, and one last check. Nothing changes on the computer before you type `erase` at the end.
5. **Restart and pull out the stick.** The home screen comes up.
6. **Get your remote.** On your phone, in the same Wi-Fi, open the address that the TV shows, for example `http://tv.local:8095`. Tap **Show code on TV** and type the code.

<img src="docs/img/installer.png" alt="The installer asks which disk to use" width="420"> <img src="docs/img/store.png" alt="Get apps on the TV" width="420">

Something isn't clear, or doesn't work? [More about each step](docs/os.md), or [ask here](https://github.com/OmarDardery/oberon/issues).

## Using it

| To | Do this |
|---|---|
| Get an app | **Get apps** on the TV, or **Apps › Get apps** on the phone |
| Add a website | **Apps › Add a website** on the phone |
| Remove something | **✕** next to it under **Apps** on the phone, or **Options** on its tile |
| Use a laptop with a TV | Plug it in. **Settings › Screens** on the phone also has the same picture on both, or an app on each |
| Change the look | **Settings › Style** on the phone, or **Style** on the TV |
| Move to another TV | **Settings › Backup** on the phone makes a file with a password, which the other one reads |
| Pair another phone | Open the same address on it. Pair only phones you trust: a paired phone can type and click on the TV |

Good to know: Oberon can't share a disk with Windows, and streaming services with copy protection, such as Netflix, don't play in its browser.

## Optional: your setup in files

**Skip this if you only want a TV.** Underneath, Oberon is [NixOS](https://nixos.org), a Linux whose whole setup can be written in a few files. Keep them on GitHub, and a new TV is set up like the old one in one go, every change has a history, and a change that doesn't work is undone.

- **You don't have to write them.** Set the TV up on the screen, then export it: **Settings › Setup on GitHub › Export this TV's setup**. **[Your setup in a repository](docs/config.md)** goes from there to a TV that follows your repository.
- **You want something that isn't on the screen,** such as Steam, a 3D printer, Jellyfin or your own flake? **[Set up Oberon with Nix](docs/guide.md)** has whole files to paste.
- **You have a repository already?** The installer and the phone can use it, private ones too: [Following a repository](docs/github.md).
- **You have NixOS already?** Then you need no ISO: import the flake and set `programs.oberon.enable = true;`. [Oberon on NixOS](docs/nixos.md) has the options.

## More

- [Oberon as an operating system](docs/os.md): the installer, apps, updates and what is where
- [How it works, security and tests](docs/how-it-works.md)

## Built on Umbriel

Oberon is built on [Umbriel](https://github.com/noctalia-dev/umbriel), the Wayland compositor (the program that puts windows on the screen) from the [Noctalia](https://github.com/noctalia-dev) developers, and it exists because Umbriel is unusually pleasant to build on. Its IPC gives full JSON snapshots of windows, workspaces and outputs, with typed actions and clear errors. Optional config includes let Oberon add workspaces and window rules without touching anyone's config. It ships `umbriel config validate`, which Oberon's CI runs on every config it generates. Its virtual keyboard and pointer follow the same security rules as everything else, and its NixOS module made bundling it straightforward.

Oberon changes nothing inside the compositor. Everything here was possible with what Umbriel already offers, which says a lot about how carefully it was designed. Thank you to [Lemmy](https://github.com/ItsLemmy), [Lysec](https://github.com/Ly-sec) and everyone else working on Umbriel and Noctalia.

The name comes from Umbriel's neighbour among the moons of Uranus.

## Credits

Oberon includes the fonts Geist, Geist Mono and Newsreader under the SIL Open Font License (`web/fonts`). The Noctalia palette comes from Noctalia (MIT). The Claude and Vercel styles only take after those sites; Oberon has no connection with Anthropic or Vercel. The photo of the moon Oberon on the website is from NASA/JPL ([PIA00034](https://science.nasa.gov/photojournal/oberon-at-voyager-closest-approach), Voyager 2, 1986).

## License

Copyright (C) 2026 Omar El Dardery. Oberon is free software under the [GNU Affero General Public License, version 3](LICENSE).
