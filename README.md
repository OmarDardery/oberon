# Oberon

A TV-style home screen and phone remote for [Umbriel](https://github.com/noctalia-dev/umbriel), the Wayland compositor from the [Noctalia](https://github.com/noctalia-dev) developers.

![The Oberon home screen](docs/img/home.png)

## Thanks to the Umbriel and Noctalia developers

Oberon exists because Umbriel is unusually pleasant to build on. Its IPC gives full JSON snapshots of windows, workspaces and outputs, with typed actions and clear errors. Optional config includes let another program add workspaces and window rules without touching your config. It ships `umbriel config validate`, which Oberon's CI uses to check every config it generates. Its virtual keyboard and pointer follow the same security rules as everything else, and its NixOS and Home Manager modules made the Nix side here a matter of following their lead.

Oberon changes nothing inside the compositor. Everything here was possible with what Umbriel already offers, which says a lot about how carefully it was designed. Thank you to everyone working on Umbriel and Noctalia.

Oberon is named after Umbriel's neighbour among the moons of Uranus.

## What it does

- **Home screen:** big tiles for the apps you list in your Nix config, a clock, and a screensaver with a slowly drifting clock and orbiting moons. In the style of Plasma Bigscreen.
- **Apps open fullscreen and keep running.** Each app lives on its own Umbriel workspace, so switching back is instant. Web apps run in their own kiosk browser profile.
- **Phone remote**, like a TV maker's remote app but for any application:
  - d-pad, OK, Back (hold for Home), Home, volume, media keys, Umbriel's workspace overview, screen on and off;
  - **touchpad**: drag to move the pointer, tap to click, two-finger tap to right click, two-finger drag to scroll, hold then drag to select;
  - **keyboard**: opens your phone's keyboard and types into the app on the TV as you go, in any language;
  - app list with open, restart and stop.
- **Pairing** with a 6-digit code shown on the TV. Paired phones get their own token.
- **Idle hooks** for Noctalia's idle service: screensaver, screen off, and "holds" that keep the screen on (for example while a 3D print runs).

<img src="docs/img/remote.png" alt="The Oberon phone remote" width="300">

## Install with Nix

Add the flake:

```nix
{
  inputs.oberon.url = "github:OmarDardery/oberon";

  outputs = { nixpkgs, oberon, ... }: {
    nixosConfigurations.tv = nixpkgs.lib.nixosSystem {
      modules = [
        oberon.nixosModules.default
        {
          programs.oberon = {
            enable = true;
            user = "tv";                 # whose Umbriel session runs it
            output = "eDP-1";            # the TV screen
            listenAddress = "0.0.0.0";   # reach the remote on the LAN
            openFirewall = true;
            apps = {
              mainsail = { name = "Printer"; icon = "printer"; order = 1; url = "http://127.0.0.1/"; };
              system   = { name = "System";  icon = "cpu";     order = 2; command = [ "foot" "--app-id" "oberon.system" "btop" ]; };
            };
          };
        }
      ];
    };
  };
}
```

There is also `oberon.homeModules.default` with the same options for Home Manager. Without Nix, `go build ./cmd/oberon` and write `~/.config/oberon/config.json` by hand (see `internal/config/config.go` for every key).

Then include Oberon's generated workspaces and window rules once in `~/.config/umbriel/config.toml`. Oberon writes `oberon.toml` next to it, and Umbriel reloads when it appears:

```toml
[include.optional]
files = ["oberon.toml"]
```

With Home Manager's `programs.umbriel.settings`, set `programs.oberon.umbrielInclude = true` instead.

To have Noctalia's idle service drive the screensaver and screen power, add to Noctalia's config:

```toml
[idle.behavior.screensaver]
timeout = 300
action = "command"
command = "oberon screensaver on"
resume_command = "oberon screensaver off"

[idle.behavior.screen-off]
timeout = 1800
action = "command"
command = "oberon screen off"
resume_command = "oberon screen wake"
```

## Using the remote

Open `http://<tv>:8095` on your phone, tap **Show code on TV**, then type the code. Add it to your home screen for an app icon.

On plain HTTP, anyone on the same network can read the token in transit. For anything beyond a home LAN, keep `listenAddress = "127.0.0.1"`, put a reverse proxy with HTTPS in front, and set `publicURL` so the TV shows the right address.

## Command line

The daemon runs as a systemd user service. The same binary controls it:

```
oberon status                 what is on screen, which apps run
oberon open APP | home        show an app, or the home screen
oberon key KEY                up, down, left, right, select, back, home, playpause, volup, ...
oberon combo ctrl+v           press a key combo
oberon text "hello"           type into the focused app
oberon screen wake|off        screen power (off only dims while a hold is active)
oberon hold printing 600      keep the screen on for 10 minutes
oberon screensaver on|off     for the idle service
oberon pair                   show a pairing code and print it
oberon devices / unpair --all paired phones
oberon check --config FILE    validate a config and print the Umbriel fragment
```

Other programs can hold the screen on through the local socket, for example from a print-start hook.

## How it works

- **Umbriel IPC.** Oberon subscribes to `windows`, `workspaces`, `outputs` and `theme`, and uses `workspace-switch`, `window-focus`, `window-toggle-fullscreen`, `window-move-to-workspace-silent`, `overview-toggle` and `dpms-on`/`dpms-off`.
- **Placement.** The generated fragment declares a named workspace per app and a window rule that opens the app there fullscreen without stealing focus. Chromium (`--kiosk --class`) and Firefox (`--kiosk --name`) both set the Wayland app_id those rules match; this was checked with real browsers. A window with another app_id is matched by process ID and moved.
- **Remote input.** The daemon is a small Wayland client (no libwayland, just the wire protocol) with a `zwp_virtual_keyboard_v1` and a `zwlr_virtual_pointer_v1`, which Umbriel provides through wlroots. Its keymap is built on the fly with one key per character, so any language types without a layout.
- **The phone** gets state over Server-Sent Events and sends input over a WebSocket. The home screen and remote are plain HTML, CSS and JS embedded in the Go binary. No JS build step and no Go dependencies.
- **Security.** The API listens on 127.0.0.1 unless you choose otherwise. Every call needs a paired token; tokens are stored hashed. Five wrong codes lock pairing for 10 minutes. Holds and idle hooks only work on the local socket. Virtual input cannot approve Umbriel's permission prompts, by Umbriel's own design.

## What is tested

- `go test ./...` covers config, the Umbriel client against a fake socket, the Wayland wire protocol against a fake compositor, pairing and lockout, the HTTP and WebSocket API, and window placement.
- The flake check `virtual-input` runs a headless wlroots compositor (sway) with `wev`, then types "Hi é", presses Ctrl+V and Enter, moves, clicks and scrolls, and checks what `wev` received.
- The flake check `module-config` builds a NixOS config with the module, runs `oberon check` on its config, and validates the generated fragment with `umbriel config validate`.
- Not tested yet: a full run inside a real Umbriel session. Umbriel's renderer needs a GPU device, which CI doesn't have.

## Status

Young, and not yet run on real hardware. Bug reports welcome.

## License

Not chosen yet. MIT would match Umbriel.
