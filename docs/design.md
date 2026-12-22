# Oberon design

Status: built (first version, 21 Dec 2026). This was the plan; "Settled while building" below says where the code differs.

Oberon turns an [Umbriel](https://github.com/noctalia-dev/umbriel) session into a TV-style screen: a home screen with an app row, apps that open fullscreen and keep running in the background, a phone remote over the LAN, and hooks for a screensaver and screen sleep. It is named after Umbriel's neighbour among the moons of Uranus.

It is a separate, optional program. It talks to Umbriel only through Umbriel's public IPC, config includes and standard Wayland protocols, and it changes nothing inside the compositor. The goal is to build it, run it for real on one machine, and then offer it to the Umbriel/Noctalia developers as an optional component.

The first user is a NixOS homeserver whose laptop screen becomes a TV-style status screen. Its configuration lives in that server's own repository; nothing about it is in Oberon.

## Goals

- Turn on with one Nix line: `programs.oberon.enable = true;`, plus an app list.
- Apps and web apps listed in config. Each runs as its own window on its own workspace, keeps running when hidden, and comes to the front fullscreen when picked.
- Phone remote over the LAN: app grid, arrows/select/back/home, text input, wake and sleep the screen.
- Hooks for an idle service: show a screensaver app, turn the screen off, and let other programs hold the screen on.
- Publish state as an event stream, so a Noctalia plugin or anything else can draw it.
- An optional Noctalia plugin with an app row and a pairing-code card.

## Non-goals

- No changes to Umbriel, and no network code inside the compositor.
- No status cards for particular services (printers, DNS, and so on). Users add those as their own Noctalia widgets or apps.
- No endpoint that runs arbitrary commands, reads files or changes config. A paired phone does have the TV's keyboard and pointer, so it can type into any app on screen; compositor shortcuts (Super, Ctrl+Alt) are refused from phones by default so it can't open a terminal through Umbriel. See the README's Security section.
- No own idle timer: an idle service (Noctalia's by default) calls Oberon.
- No audio or video streaming.

## Pieces

```
 phone ──HTTP (LAN)──► [reverse proxy, optional] ──► oberon daemon (Go)
                                                        │        │        │
                       Umbriel IPC socket ◄─────────────┘        │        └──► SSE /api/events
                       (windows, workspaces, actions, theme)     │              ▲
                       Wayland virtual keyboard ◄────────────────┘              │
                                                          Noctalia plugin (app row, pairing card)
 Noctalia idle service ──► `oberon screensaver on|off`, `oberon screen idle|wake`
```

| Piece | What it is |
|---|---|
| `oberon` | Go daemon and CLI in one binary, runs as a systemd user service inside the Umbriel session |
| Generated Umbriel config fragment | workspaces and window rules for the apps, picked up through Umbriel's `[include]` |
| App units | one systemd user service per app, `oberon-app-<id>.service` |
| Remote web app | plain JS and CSS embedded in the binary with `go:embed` |
| Noctalia plugin `oberon` | app row and pairing card on the desktop, reads the daemon's event stream |

Go suits a small long-running daemon with an HTTP server and a static binary. Umbriel itself is C++23; if its developers want Oberon in their organisation they may prefer another language, which is a question for when it works.

Repository layout:

```
cmd/oberon/          daemon and CLI
internal/umbriel/    IPC client: requests and subscriptions
internal/apps/       app list, units, window matching, config fragment
internal/remote/     HTTP API, pairing, tokens, SSE
internal/input/      virtual keyboard (uinput fallback)
web/remote/          phone remote: index.html, app.js, style.css
noctalia-plugin/     plugin.toml and Luau entries
nix/                 NixOS and Home Manager modules
docs/                this file, later user docs
```

No JS build step. If tooling is needed later (tests, linting), it uses bun, with dependencies declared in the flake's dev shell.

## What Oberon needs from Umbriel

Checked against the [IPC reference](https://docs.noctalia.dev/umbriel/ipc/), the [actions list](https://docs.noctalia.dev/umbriel/actions/), the [configuration page](https://docs.noctalia.dev/umbriel/configuration/) and the [security page](https://docs.noctalia.dev/umbriel/security/).

| Need | Umbriel feature | Status |
|---|---|---|
| Know which windows and workspaces exist, which is focused, fullscreen flags, PIDs | `subscribe` to `windows`, `workspaces`, `outputs` (full snapshots) | Confirmed in docs |
| Follow the shell's colours in the remote UI | `subscribe` to `theme` | Not used; the styles have their own palettes |
| Show an app | `workspace-switch <name>` | Confirmed |
| Go home | `workspace-switch home` | Confirmed |
| Put a stray window on its app's workspace | `window-move-to-workspace-silent` | Confirmed (CLI form; JSON field names to check) |
| Make an app fullscreen | `default_fullscreen` window rule, `window-toggle-fullscreen` | Confirmed, but the action only toggles |
| Close an app window | `window-close <id>` | Confirmed |
| Apps view | `overview-open`, `overview-close` | Confirmed |
| Screen off and on | `dpms-off`, `dpms-on` | Confirmed |
| Add workspaces and rules without touching the user's config | `[include.optional]`; `[[workspace]]` and `[[window_rule]]` lists append across includes; optional includes are watched and reload when created | Confirmed |
| Type keys and text into the focused app | Wayland virtual keyboard | The security page says virtual keyboards exist and can't approve prompts; the exact protocol isn't named on the pages read |
| Move a pointer (phone touchpad) | virtual pointer or EI | Not confirmed |
| Know when the session is idle | not in IPC | Noctalia's idle service calls Oberon's CLI |

Things that would make Oberon simpler, to raise with the developers later. Each is useful without Oberon, and none is needed to start:

- a non-toggling `window-set-fullscreen <id> <true|false>`;
- `spawn` replying with the new process ID, or a `match.pid` window rule, to tie windows to apps without relying on app_id;
- an `idle` event family in `subscribe`, so Oberon could work without Noctalia.

## Apps and workspaces

Each app gets a named workspace `app-<id>` on the chosen output ([workspace config](https://docs.noctalia.dev/umbriel/workspaces-configuration/)) and a window rule that sends its window there fullscreen ([placement rules](https://docs.noctalia.dev/umbriel/window-rules-placement/)). Hidden workspaces don't draw unless `background_render` is set ([behaviour rules](https://docs.noctalia.dev/umbriel/window-rules-behavior/)), so background apps cost memory but little CPU. Noctalia's desktop widgets sit on the bottom layer, so they show on the empty `home` workspace.

Scratchpads were the first idea. They're documented ([scratchpads](https://docs.noctalia.dev/umbriel/scratchpads/)), but the docs don't say how scratchpad windows behave in fullscreen ([window states](https://docs.noctalia.dev/umbriel/window-states/) is silent on it), and pad windows float by default. Phase 1 tests them; if they work well, only `open` and `home` change.

The daemon writes the fragment to `$XDG_CONFIG_HOME/umbriel/oberon.toml` whenever the app list changes, and the user's Umbriel config includes it once:

```toml
[include.optional]
files = ["oberon.toml"]
```

Generated fragment for an app `mainsail`:

```toml
[[workspace]]
name = "home"
home_output = "eDP-1"

[[workspace]]
name = "app-mainsail"
home_output = "eDP-1"
layout.mode = "stacking"

[[window_rule]]
match.app_id = "^oberon\\.mainsail$"
default_workspace = "app-mainsail"
default_fullscreen = true
default_focused = false
```

Only list-type keys are written, because plain arrays and scalars in an include would override the user's own settings. `default_focused = false` stops an app that starts in the background from pulling the screen away from home.

Web apps run in their own browser process and profile so they start and stop one at a time. The window has to report app_id `oberon.<id>`. Firefox (`--kiosk --no-remote --profile <dir> --name <app_id>`) and Chromium (`--app=<url> --user-data-dir=<dir> --class=<app_id>`) both have a flag meant for this; which one works on Wayland is checked in phase 1. If neither does, the daemon matches the window by its unit's PID (Umbriel's `windows` snapshot includes PIDs) and moves it with `window-move-to-workspace-silent`.

Opening an app: start its unit if needed and wait up to 15 s for its window, `workspace-switch app-<id>`, and toggle fullscreen once if the snapshot says it isn't.

## Remote input

Remote keys go to the focused window through a Wayland virtual keyboard owned by the daemon. That keeps Oberon inside Umbriel's own security model: the security page says virtual input cannot approve Umbriel's permission prompts and is discarded while the session is locked. It also needs no `/dev/uinput` access. If the virtual keyboard doesn't fit, `/dev/uinput` is the fallback.

Keys by view:

- On home: arrows move the highlight in the app row and select opens it. The daemon handles these itself.
- In an app: arrows, select = Enter, back = Escape (per-app `backKey`, for example Alt+Left for web apps), play/pause = Space.
- Home always returns home. Holding back for a second does too.

Text is typed key by key for a US layout. Characters it can't type go through the clipboard (`wl-copy`, then Ctrl+V).

## Screen and idle

Oberon has no idle timer of its own. It exposes commands that an idle service calls. The Nix module can write this Noctalia idle config ([idle service](https://docs.noctalia.dev/noctalia/v5.8.0/services/idle/)):

```toml
[idle.behavior.screensaver]
timeout = 300
action = "command"
command = "oberon screensaver on"
resume_command = "oberon screensaver off"

[idle.behavior.screen-off]
timeout = 1800
action = "command"
command = "oberon screen idle"
resume_command = "oberon screen wake"
```

- `screensaver on`: remember the current view and show the configured screensaver app (any app from the list, usually a web page). Apps with `keepOnIdle` stay on screen instead.
- `screensaver off`: go back to the remembered view.
- `screen idle`: `dpms-off`, unless a **hold** is active (`screen off`, the power button, always turns it off). A hold is how other programs keep the screen on: any local client can `POST /api/screen/hold {"reason":"printing","ttl":600}` and renew it. While held, `screen idle` runs a dim command instead, and the screen goes off when the last hold ends (default `noctalia msg brightness-set current 30%`, from [Noctalia's system controls](https://docs.noctalia.dev/noctalia/v5.8.0/ipc/system-controls/)).
- Remote presses wake the screen, because virtual keyboard input should count as activity. If it doesn't, the daemon calls `dpms-on` itself on every remote request.

## Command API

The daemon listens on `127.0.0.1:<port>` and on `$XDG_RUNTIME_DIR/oberon.sock` (CLI and idle hooks). LAN access goes through a reverse proxy, or the daemon binds a LAN address itself if the user sets one.

| Method and path | CLI | Does |
|---|---|---|
| `GET /api/state` | `oberon status` | apps (running, showing), current view, highlight, screen state, holds, theme |
| `GET /api/events` | | the same state as Server-Sent Events on every change |
| `POST /api/apps/{id}/open` | `oberon open <id>` | open an app |
| `POST /api/apps/{id}/restart` | `oberon restart <id>` | restart its unit |
| `POST /api/apps/{id}/stop` | `oberon stop <id>` | stop its unit |
| `POST /api/home` | `oberon home` | go home |
| `POST /api/overview` | `oberon overview` | toggle Umbriel's workspace overview |
| `POST /api/key` `{"key":"up"}` | `oberon key up` | `up down left right select back home playpause` |
| `POST /api/text` `{"text":"..."}` | `oberon text ...` | type text |
| `POST /api/screen` `{"action":"wake"}` | `oberon screen wake\|off` | screen power |
| `POST /api/screen/hold` `{"reason":"...","ttl":600}` | `oberon hold <reason> <ttl>` | keep the screen on (local socket only) |
| | `oberon screensaver on\|off` | idle hooks (local socket only) |
| `POST /api/pair` `{"code":"482913"}` | `oberon pair` | exchange the on-screen code for a token |
| `DELETE /api/pair` | `oberon unpair --all` | revoke tokens |

## Phone remote

Plain JS, mobile-first. Colours come from the style in use (`internal/style`), served as `/theme.css` to the TV page and the remote. Umbriel's `theme` event is not used for this: it carries only Umbriel's own few colours, and Noctalia doesn't run in the Oberon session. Screens:

1. **Pair**: enter the 6-digit code shown on the screen.
2. **Home**: app grid and a "now showing" bar with Home.
3. **Remote**: d-pad with select, Back, Home, play/pause, apps view, screen wake/sleep.
4. **Keyboard**: text field and Send, plus Enter, Backspace and Tab.
5. **Apps**: restart or stop each app.

A full installable web app (service worker, offline shell) needs HTTPS. Over plain HTTP, "Add to Home Screen" still gives an icon.

## Security

- Binds `127.0.0.1` by default. LAN exposure is an explicit option.
- Every `/api` call except `/api/pair` needs `Authorization: Bearer <token>`. Tokens are 32 random bytes, stored hashed in `$XDG_STATE_HOME/oberon/tokens.json`, revocable from the CLI.
- Pairing shows a 6-digit code on screen for 2 minutes. Five wrong tries lock out that device for 10 minutes, and 30 wrong tries an hour from all devices lock pairing for everyone. Guesses while no code shows don't count.
- `hold` and `screensaver` work only on the local socket.
- The remote can open listed apps and press keys, nothing else.
- On plain HTTP, someone on the same network can read a token in transit. The docs say so and show how to put Oberon behind an HTTPS proxy.
- The Noctalia plugin is trusted, unsandboxed code ([runtime API](https://docs.noctalia.dev/noctalia/v5.8.0/plugins/development/runtime-api/)), so it stays small and only draws.

## Nix modules

Two modules, mirroring how Umbriel and Noctalia ship theirs (`nixosModules.default` and `homeModules.default`):

```nix
programs.oberon = {
  enable = true;
  user = "tv";                   # NixOS module: whose Umbriel session it runs in
  output = "eDP-1";
  port = 8095;
  listenAddress = "127.0.0.1";
  apps = {
    mainsail = { name = "Printer"; icon = "printer"; order = 1; url = "http://127.0.0.1/"; };
    system   = { name = "System";  icon = "cpu";     order = 2; command = [ "foot" "--app-id" "oberon.system" "btop" ]; };
    clock    = { name = "Clock";   url = "http://127.0.0.1:8096/"; hidden = true; };
  };
  screensaver.app = "clock";
  noctalia.idle.enable = true;    # write the idle behaviours above
  noctalia.plugin.enable = true;  # install and enable the app row plugin
};
```

**Why `programs.oberon` and not `services.oberon`:** Umbriel and Noctalia both use `programs.*` (`programs.umbriel`, `programs.noctalia`), and Oberon runs inside a user's graphical session as a user service, not as a system service. `services.*` in NixOS usually means a system-wide daemon, which Oberon isn't. Using its own name rather than `programs.umbriel.remote` also avoids adding options inside Umbriel's namespace from another flake, which would clash if Umbriel ever added a `remote` option.

Per app: `name`, `icon`, `order`, `url` or `command`, `appId` (override), `startOnBoot` (default `true` for web apps), `keepOnIdle`, `hidden` (not in the app row, for a screensaver app), `backKey`, `insecureLocalhost` (accept a self-signed certificate on loopback only).

The modules generate the app units, `apps.json` for the daemon, the daemon's user service, and, where Umbriel's Home Manager settings are used, the `[include.optional]` line.

## Noctalia plugin

A Luau plugin ([plugins](https://docs.noctalia.dev/noctalia/v5.8.0/plugins/), [entries](https://docs.noctalia.dev/noctalia/v5.8.0/plugins/development/entries/)):

- one `[[service]]` entry holding `noctalia.httpStream` to `/api/events` and storing the state in `noctalia.state`;
- an **app row** desktop widget: tiles in order, the highlight follows the remote, running apps marked;
- a **pairing** desktop widget: code and QR, visible only while pairing.

## License and going upstream

**License: MIT.** Umbriel's README says it is under the MIT License, so the same license lets its developers take Oberon in, or parts of it, without any license question. The LICENSE file needs a copyright line with your name, so it's yours to add.

**Visibility:** this repository is private for now. It has to be public before showing it to the developers.

What should make it acceptable later:

- **No compositor changes.** Everything goes through IPC, config includes and Wayland protocols. Network code stays in a separate, optional process.
- **Generic.** No machine names, addresses or particular services. Extension happens through the app list, holds and the event stream.
- **Their conventions.** TOML config, `programs.*` modules, `nixosModules.default` and `homeModules.default`, docs written like their docs pages. Read their `CONTRIBUTING.md` and `SCOPE.md` first, since feature requests are judged against `SCOPE.md`.
- **Their security model.** Virtual input that can't approve prompts, nothing while locked, privileged commands on the local socket only.
- **Tested.** CI runs Oberon against a nested Umbriel or a virtual output (`output-create`) and checks open, home and fullscreen.
- **A small wishlist, not demands.** The three IPC additions above.

## Build plan

1. **Spike on the real machine.** Umbriel and Noctalia running, two apps placed by hand-written rules. Check: which browser sets app_id, scratchpads with fullscreen, the virtual keyboard protocol and whether its input resets idle, the `theme` payload.
2. **Core.** IPC client, app list, config fragment, app units, CLI `open`/`home`/`status`, NixOS module, flake.
3. **Remote.** HTTP API, pairing, tokens, virtual keyboard, phone remote.
4. **Plugin.** App row and pairing cards.
5. **Idle.** Hooks, holds, Noctalia idle config.
6. **Upstream-ready.** Home Manager module, nested/virtual-output CI test, user docs, touchpad mode, theme following, public repo, then show it to the developers.

## Settled while building

Checked against Umbriel's source (commit 1d5ea17, 21 Dec 2026) and real programs:

- **Virtual input:** Umbriel creates `zwp_virtual_keyboard_manager_v1` and `zwlr_virtual_pointer_manager_v1` (`src/server/server.cpp`), so the touchpad and typing need no `/dev/uinput`. Oberon speaks the Wayland wire protocol itself. Tested on headless sway with `wev`: text including "é", Ctrl+V, Enter, pointer motion, clicks and finger scrolling all arrive. Create and keymap go in one write, because a compositor that sees the keyboard first may announce it without a keymap.
- **Text:** no clipboard fallback is needed. The keymap holds one key per character (like `wtype`) and is re-uploaded when a new character appears.
- **Browser app_id:** Chromium 159 sets the Wayland app_id from `--class`, but not with `--app` (then it reports `chrome-<url>-Default`), so web apps run as `--kiosk <url>`. Firefox 162 sets it from `--name`. Both checked on sway. The PID fallback stays for other apps.
- **Scratchpads:** not used. Fullscreen is cleared when a window enters a scratchpad and a shown scratchpad draws over fullscreen windows, so a workspace per app stays simpler.
- **Moving a stray window:** `window-move-to-workspace-silent` only acts on the focused window, so Oberon focuses it first.
- **Window JSON:** `workspace` is the workspace ID, not its name; Oberon maps it through the `workspaces` snapshot.
- **Config fragment:** validated with `umbriel config validate` in the flake checks.
- **Home screen:** a web page in the same kiosk browser on the `home` workspace, instead of a Noctalia plugin first. Arrow keys from the remote arrive as real key presses, so it navigates like any page. The Noctalia plugin is left for later.
- **App processes:** the daemon starts and supervises them itself instead of one systemd unit per app, so it works the same with or without Nix.
- **Remote:** a web app served by the daemon, not a native app. It needs no app store or signing, works on Android and iPhone, and updates with the daemon. Input goes over a WebSocket.
- **Shipping Umbriel:** the flake pins Umbriel's latest release (v1.1.0) and its `nixosModules.default` imports Umbriel's own module, so `programs.oberon.enable = true` is the whole setup.
- **Login session:** an "Oberon" Wayland session runs `start-umbriel` with `OBERON_SESSION=1` and `OBERON_UMBRIEL_ARGS="-c /etc/oberon/umbriel.toml"`. `start-umbriel` copies its environment into the systemd user manager, a drop-in on `umbriel.service` passes those args, and `oberon.service` has `ConditionEnvironment=OBERON_SESSION=1`. A plain Umbriel session and the user's own Umbriel config are untouched.
- **Idle:** Umbriel offers `ext_idle_notifier_v1` and counts keyboard input, virtual keyboards included, as activity (`src/input/keyboard.cpp`), so Oberon runs its own idle timers instead of needing Noctalia. Tested on sway.
- **Website shortcuts:** added from the remote, saved in the state dir, with their window rules in `~/.local/state/oberon/umbriel-shortcuts.toml`, which the session config includes optionally (Umbriel reloads it when it changes).
- **HTTPS:** an nginx proxy with a Let's Encrypt certificate from a DNS challenge, so phones install the remote as an app without opening a port to the internet.
- **Not run yet:** a full session in Umbriel itself. Its renderer needs a DRM device, which the build machine doesn't have.

## Open questions

1. **License file.** Add MIT now (needs your name for the copyright line)?
2. **Browser.** Settled: both work; Chromium is the default.
3. **Scratchpads.** Settled: a workspace per app.
4. **Language.** Go for now. Revisit if the developers want it in their organisation.
5. **Pointer.** Settled: the touchpad is in the first version.

## Sources

- Umbriel README (license, config, Nix): https://github.com/noctalia-dev/umbriel
- Umbriel install (NixOS): https://docs.noctalia.dev/umbriel/installation/
- Umbriel IPC: https://docs.noctalia.dev/umbriel/ipc/
- Umbriel actions: https://docs.noctalia.dev/umbriel/actions/
- Umbriel configuration (includes): https://docs.noctalia.dev/umbriel/configuration/
- Umbriel security: https://docs.noctalia.dev/umbriel/security/
- Umbriel scratchpads: https://docs.noctalia.dev/umbriel/scratchpads/
- Umbriel workspaces config: https://docs.noctalia.dev/umbriel/workspaces-configuration/
- Umbriel placement and behaviour rules: https://docs.noctalia.dev/umbriel/window-rules-placement/, https://docs.noctalia.dev/umbriel/window-rules-behavior/
- Umbriel window states: https://docs.noctalia.dev/umbriel/window-states/
- Noctalia on Umbriel: https://docs.noctalia.dev/noctalia/v5.8.0/compositor-settings/umbriel/
- Noctalia NixOS: https://docs.noctalia.dev/noctalia/v5.8.0/getting-started/nixos/
- Noctalia idle service: https://docs.noctalia.dev/noctalia/v5.8.0/services/idle/
- Noctalia plugins: https://docs.noctalia.dev/noctalia/v5.8.0/plugins/, https://docs.noctalia.dev/noctalia/v5.8.0/plugins/development/entries/, https://docs.noctalia.dev/noctalia/v5.8.0/plugins/development/runtime-api/
- Noctalia IPC: https://docs.noctalia.dev/noctalia/v5.8.0/ipc/system-controls/

Not confirmed from the docs: scratchpad windows in fullscreen, the virtual keyboard protocol name and whether its input resets idle, virtual pointer support, the `theme` event payload, exact JSON fields for some actions, browser app_id flags on Wayland.
