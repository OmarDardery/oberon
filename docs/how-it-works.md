# How Oberon works

- **The session.** `oberon-session` starts Umbriel with Oberon's config (`/etc/oberon/umbriel.toml`), which holds a workspace and a fullscreen window rule for every app. The Oberon daemon starts with the session and launches the home screen, a web page in a kiosk browser, then the other websites one by one. If Umbriel crashes, greetd logs in again and everything comes back.
- **Umbriel IPC.** Oberon follows Umbriel's `windows`, `workspaces` and `outputs` events and uses its workspace, focus, fullscreen, overview and screen power actions.
- **Placement.** Chromium (`--kiosk --class`) and Firefox (`--kiosk --name`) both set the window name the rules match; this was checked with real browsers. A window that doesn't is matched by process ID and moved.
- **Two screens.** When a screen comes or goes, Umbriel moves its workspaces with their windows. The daemon then turns screens on or off, moves what is still in the wrong place and shows again what was showing. The TV is the screen that isn't built in, and the laptop's own only goes off once the TV is on. The screens lie far apart in Umbriel's layout, so the touchpad's pointer stays on one of them. The sound moves with `pw-dump` and `wpctl`, to an output with HDMI or DisplayPort in its name, or to such a profile of the sound card.
- **Remote input.** The daemon is a small Wayland client with a virtual keyboard and a virtual pointer, which Umbriel provides. It is a US keyboard with every key at its real number, because browsers look at that too. Other characters are added to its keymap on the fly, so any language types without a layout. Umbriel reports over the same connection when input at the machine stops (`ext_idle_notifier_v1`), and the daemon counts the idle time from that or from the last thing a phone did.
- **The phone** gets state over Server-Sent Events and sends input over a WebSocket. The home screen and remote are plain HTML, CSS and JS embedded in the Go binary. No JS build step, and one Go dependency: [age](https://age-encryption.org), for the backup.

## Security

**What a paired phone can do.** Pairing a phone gives it the TV's keyboard and pointer: it can type into whatever is on screen and click anywhere, as the `tv` user. Pair only phones you trust, and forget lost ones in the remote's settings or with `oberon unpair NAME`, which also cuts off a phone that is connected at that moment. Two limits apply by default:

- A phone can't send key combos with Super, or with Ctrl and Alt together, because those are what Umbriel shortcuts use (open a terminal, close a window, quit). The Oberon session defines no shortcuts of its own; add some under `[keybinds]` in `umbrielConfig` if you want a keyboard way to a terminal. Turn on `remote.compositorKeys` to let phones use them too. If your Umbriel shortcuts in the Oberon session use Alt alone, a phone can still reach those.
- Holds, idle hooks and the screensaver switch only work on the local socket (`oberon` on the machine itself).

**On the network.**

- The API listens on 127.0.0.1 unless you choose otherwise. Over plain HTTP on the LAN, a phone's token crosses Wi-Fi unencrypted; on a shared network, use `https`.
- Every API call needs a paired token, except asking for a pairing code, entering one, and the health check. Tokens are random, stored hashed, and never expire until you forget the phone.
- Five wrong codes from one device lock that device out for 10 minutes; other phones can still pair. Thirty wrong codes within an hour from all devices together lock pairing for everyone until the oldest of them is an hour old, and for at least 10 minutes. Guesses while no code is showing don't count. One device can ask for a new code (which shows the home screen on the TV) at most every 30 seconds, and the app it interrupted comes back when the code goes.
- Requests must name this machine: an IP address, `localhost`, its host name (also with `.local` and `.lan`), the `publicURL` host or one in `allowedHosts`. This stops a web page from reaching the remote by pointing its own name at the TV (DNS rebinding).
- The style's colours can be read without pairing, so the pages look right from the start. The wallpaper, which may be a private photo, can't. A picture sent from the phone is scaled down on the phone first, which also drops the place it was taken.
- With `https`, nginx doesn't log `/api/` requests, because the event stream and the input socket carry the token in the address.
- The pages send a strict Content-Security-Policy.

**Installing apps and following a repository** (`store.enable`, off by default) takes a PIN, and goes through a small root service that accepts only names from Oberon's app list and of repositories on GitHub. [What it accepts and why](os.md#who-may-install-and-why).

**The terminal** (`terminal.enable`, off by default) gives a phone a shell on the machine.

- A paired phone isn't enough. It takes the password of one of the users in `terminal.users`, every time. The remote doesn't keep it.
- Five wrong passwords lock the terminal for ten minutes, five more for twenty, and so on up to a day, for every phone and until the right one is typed. A restart doesn't reset that.
- Root can't log in, and neither can the `tv` user or a user without a password. For root there is `sudo`, which asks again.
- Nothing of it runs as root. systemd starts a small service for each terminal, as a user without rights; it types the password into the system's own `su`. When the page goes away, systemd ends everything that was started there, also programs that ignore that the terminal is gone.
- Forgetting a phone closes its terminal at once. The log (`journalctl -u 'oberon-terminal@*'`) has every login and every refusal with the phone's name.
- Over plain HTTP, somebody on your Wi-Fi who can read other people's traffic can read the password, and with an administrator's password they control the machine. The page says so before you type. With `https` they can't.

A program that opens its terminal by name, such as `screen`, can't in there, as after any `su`.

**Script buttons.** A script runs as the TV's user, never as root, and can do on the TV what that user can.

- Any paired phone can run and stop the scripts that are there, and see what they wrote. Don't make one for what a guest shouldn't do.
- Adding, changing, removing or reading one takes the PIN, so a paired phone alone can't bring its own. Those in the config can't be changed from a phone.
- A script runs once at a time. **Stop** ends it with everything it started; so does a restart of Oberon. What a script leaves running when it ends by itself goes on, such as an app that it opened.
- The log has every run with the phone's name, and not what the script wrote.

**On the machine.** The home screen browser gets a one-time token on its command line, which other local users could read, and swaps it at once for a session token that only works from this machine. The local socket is owner-only. Virtual input cannot approve Umbriel's permission prompts, by Umbriel's own design.

A paired phone can also type and press keys in the browser. So that this doesn't reach the TV's files, the NixOS module turns off Chromium's developer tools, its file dialogs and `file://` addresses (`programs.oberon.restrictBrowser`). This doesn't cover Firefox.

## What is tested

- `go test ./...`: config, the Umbriel client against a fake socket, the Wayland wire protocol against a fake compositor (including long mixed-script text and a compositor that stops answering), pairing limits, host checks, the contrast of every style and of palettes from difficult wallpapers, style overrides and resets, scripts (output, stopping, changes of the config), what a phone may send, installing apps (failures, power cuts, edits in the middle, wrong PINs), the installer's choice of disk, the HTTP and WebSocket API, website shortcuts, window placement, and the daemon's idle timers, screensaver, holds, views, two screens, app opening and restart after a compositor crash.
- `nix flake check`:
  - `virtual-input`: a headless wlroots compositor (sway) with `wev` receives "Hi é", Ctrl+V, Enter, pointer motion, a click and a scroll from Oberon, and its idle notifications fire and end on a key press. Then every ASCII character, other languages and Ctrl+A go into a text field in a real Chromium;
  - `module-config`: the module's config passes `oberon check`, the session's Umbriel config passes the pinned Umbriel's `umbriel config validate`, and the daemon's PATH finds system packages;
  - `https-config`: the HTTPS option sets up nginx and the certificate, keeps tokens out of the log, and refuses a DNS token in the Nix store;
  - `pages`: in a headless Chromium, the remote's page at phone size (the website form, typing the way Android keyboards compose words, style and wallpaper), the settings for two screens, the terminal, script buttons, the app store on the phone and on the TV with keys only, and the installer from the first question to the last;
  - `catalog`: every app in the list is in the pinned nixpkgs;
  - `guide`: every example in [the guide](guide.md) (also in `docs/examples`) is evaluated with the whole system, alone and all together;
  - `guide-services`: the guide's printer, Jellyfin and AdGuard Home start in a virtual machine and answer. There is no printer in it;
  - `github`: a virtual computer is installed from a private repository on a stand-in for GitHub, and syncs with everything that can go wrong. What was added on its screen is exported, and a new computer installed from that is the same;
  - `install-efi`, `install-bios`: a virtual computer is installed from the ISO, starts, gets an app from the TV, is edited by hand and rebuilt; see [here](os.md#what-is-tested-and-what-isnt);
  - `boot`: a virtual machine boots into the TV. The login works, the home page loads, tiles open, text from the remote arrives in a website, a phone gets a shell with the right password only and it ends with the page, a dark screen wakes, a second screen is plugged in and out with its windows and sound in every mode, a chosen style survives restarts, and everything comes back after Umbriel is killed;
  - `example-host`: a whole NixOS system with Oberon builds.
- Not covered by tests: real graphics hardware, a real HDMI port and its sound, and the remote on a real phone.

## Roadmap

- Packages for other distributions (Arch, Fedora, a Flatpak-style bundle), so Oberon isn't NixOS-only.
- A Home Manager-only setup is partly there (`homeModules.default`), without the login session.
- QR code pairing, and showing a website's own icon on its tile.
