# The "Oberon" login session: Umbriel started with Oberon's own Umbriel config,
# with the Oberon daemon running inside it.
{ lib, writeTextFile, symlinkJoin, writeShellScript, umbriel, systemd, coreutils, gnugrep }:

let
  script = writeShellScript "oberon-session" ''
    # Umbriel's start-umbriel copies this environment into the systemd user
    # manager. OBERON_SESSION starts oberon.service; OBERON_UMBRIEL_ARGS points
    # umbriel.service at Oberon's config (see the module's umbriel.service override).
    export OBERON_SESSION=1
    export OBERON_UMBRIEL_ARGS="-c /etc/oberon/umbriel.toml"
    export XDG_SESSION_DESKTOP=oberon
    # Umbriel's config includes $XDG_STATE_HOME/oberon/umbriel-shortcuts.toml,
    # where the daemon writes website shortcut rules; give it the same default.
    export XDG_STATE_HOME="''${XDG_STATE_HOME:-$HOME/.local/state}"
    # If the last session's script died without its compositor, end that one:
    # Umbriel refuses to start twice.
    if ${systemd}/bin/systemctl --user show-environment | ${gnugrep}/bin/grep -qx OBERON_SESSION=1; then
      ${systemd}/bin/systemctl --user stop umbriel.service
    fi
    started=$(${coreutils}/bin/date +%s)
    ${umbriel}/bin/start-umbriel
    status=$?
    ${systemd}/bin/systemctl --user unset-environment OBERON_SESSION OBERON_UMBRIEL_ARGS 2>/dev/null
    # greetd logs in again as soon as this ends. If Umbriel can't start at
    # all, don't spin.
    if [ $(($(${coreutils}/bin/date +%s) - started)) -lt 10 ]; then
      ${coreutils}/bin/sleep 5
    fi
    exit $status
  '';
in
symlinkJoin {
  name = "oberon-session";
  paths = [
    (writeTextFile {
      name = "oberon-session-bin";
      destination = "/bin/oberon-session";
      executable = true;
      text = ''
        #!/bin/sh
        exec ${script} "$@"
      '';
    })
    (writeTextFile {
      name = "oberon-session-desktop";
      destination = "/share/wayland-sessions/oberon.desktop";
      text = ''
        [Desktop Entry]
        Name=Oberon
        Comment=TV home screen with a phone remote, on Umbriel
        Exec=oberon-session
        Type=Application
        DesktopNames=Oberon;Umbriel
      '';
    })
  ];
  passthru.providedSessions = [ "oberon" ];
  meta.mainProgram = "oberon-session";
}
