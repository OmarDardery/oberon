# Boots a machine with Oberon and checks that the TV really comes up: the
# login, Umbriel, the daemon and the home page. Then it uses it a little and
# crashes the compositor, which must bring everything back.
{ pkgs, module }:

let
  phone = pkgs.writers.writePython3 "phone" { libraries = [ pkgs.python3Packages.websockets ]; doCheck = false; } ./phone-terminal.py;
in
pkgs.testers.runNixOSTest {
  name = "oberon-boot";

  nodes.machine =
    { pkgs, ... }:
    {
      imports = [ module ];
      virtualisation = {
        cores = 4;
        memorySize = 4096;
        # Umbriel needs a real DRM device.
        qemu.options = [ "-vga none" "-device virtio-gpu-pci,xres=1366,yres=768" ];
      };
      environment.systemPackages = [ pkgs.foot pkgs.btop ];
      # `udevadm trigger` says that a screen was plugged in or out, as a cable does.
      services.udev.extraRules = ''
        ACTION=="change", SUBSYSTEM=="drm", KERNEL=="card[0-9]", ENV{HOTPLUG}="1"
      '';
      services.pipewire.extraConfig.pipewire."90-test"."context.objects" =
        map
          (name: {
            factory = "adapter";
            args = {
              "factory.name" = "support.null-audio-sink";
              "node.name" = name;
              "media.class" = "Audio/Sink";
              "audio.position" = "FL,FR";
            };
          })
          [ "test.speakers" "test.hdmi-stereo" ];
      services.nginx = {
        enable = true;
        # A page with a text field, which tells the log what is in it.
        virtualHosts.localhost = {
          root = pkgs.writeTextDir "index.html" ''
            <!doctype html><title>Website</title><textarea id="t" autofocus></textarea><script>
            const t = document.getElementById('t');
            t.addEventListener('input', () => fetch('/typed?' + encodeURIComponent(t.value)));
            </script>
          '';
          locations."/typed".return = "204";
        };
      };
      users.users.admin = {
        isNormalUser = true;
        extraGroups = [ "wheel" ];
        password = "pa ss@1";
      };
      programs.oberon = {
        enable = true;
        terminal = {
          enable = true;
          users = [ "admin" ];
        };
        apps = {
          site = {
            name = "Website";
            order = 1;
            url = "http://localhost/";
          };
          system = {
            name = "System";
            order = 2;
            command = [ "foot" "--app-id" "oberon.system" "btop" ];
          };
        };
      };
    };

  testScript = ''
    import json
    import shlex
    from urllib.parse import quote

    def tv(cmd):
        return f"runuser -u tv -- env XDG_RUNTIME_DIR=/run/user/$(id -u tv) {cmd}"

    def status_has(text, timeout=900):
        machine.wait_until_succeeds(tv("oberon status") + f" | grep -E '{text}'", timeout=timeout)

    def umbriel_pid():
        return machine.succeed(tv("systemctl --user show -P MainPID umbriel")).strip()

    def tv_is_up():
        # Home on screen, its page loaded, and the boot app running.
        status_has("^showing: +home$")
        status_has("loaded=true")
        status_has("^  site +(running|showing)")
        status_has("keyboard=true pointer=true umbriel=true")
        for unit in ["umbriel", "oberon"]:
            machine.succeed(tv(f"systemctl --user is-active {unit}"))

    machine.wait_for_unit("greetd.service")
    tv_is_up()
    machine.succeed("systemctl is-active greetd")
    machine.sleep(5)
    machine.screenshot("home")

    with subtest("Tiles open"):
        for app in ["site", "system"]:
            machine.succeed(tv(f"oberon open {app}"), timeout=120)
            status_has(f"^showing: +{app}$", 60)
        machine.succeed(tv("oberon home"))
        status_has("^showing: +home$", 60)

    with subtest("Text from the remote arrives in a website as it was typed"):
        text = "".join(chr(c) for c in range(0x20, 0x7F)) + "é ع @"
        machine.succeed(tv("oberon open site"), timeout=120)
        status_has("^showing: +site$", 60)
        machine.sleep(3)
        machine.succeed(tv("oberon text " + shlex.quote(text)))
        # The way Chromium writes it in an address.
        want = "/typed?" + quote(text, safe="!()*") + " "
        seen = "/var/log/nginx/access.log"
        try:
            machine.wait_until_succeeds("grep -F " + shlex.quote(want) + " " + seen, timeout=60)
        except Exception:
            print("wanted", want, "but the page said:", machine.execute(f"tail -n 5 {seen}")[1])
            raise
        machine.succeed(tv("oberon home"))
        status_has("^showing: +home$", 60)

    with subtest("A paired phone gets a shell with a password, and it ends with the page"):
        code = machine.succeed(tv("oberon pair") + " | grep -oE '[0-9]{6}' | head -n1").strip()
        print(machine.succeed(f"${phone} {code} 'pa ss@1'", timeout=120))
        # Also what ignored that the terminal is gone, and what sudo started.
        machine.wait_until_fails("pgrep -af 'sleep 432[123]'", timeout=30)
        machine.wait_until_fails("systemctl list-units --no-legend 'oberon-terminal@*' | grep .", timeout=30)
        machine.fail("runuser -u nobody -- ${pkgs.netcat}/bin/nc -zU /run/oberon-terminal/terminal.sock")
        machine.succeed("journalctl -b -u 'oberon-terminal@*' | grep 'a shell is open'")
        machine.fail("journalctl -b | grep -F 'pa ss@1'")

    with subtest("The style changes, and the wallpaper is read"):
        machine.succeed(tv("oberon style") + " | grep -F '* noctalia'")
        machine.succeed(tv("oberon style wallpaper"))
        machine.succeed(tv("oberon style") + " | grep -F 'wallpaper: oberon'")
        machine.sleep(3)
        machine.screenshot("wallpaper")
        machine.succeed(tv("oberon style claude"))

    with subtest("Opening a tile turns a dark screen on"):
        machine.succeed(tv("oberon screen off"))
        status_has("on=false", 60)
        machine.succeed(tv("oberon open site"), timeout=120)
        status_has("on=true", 60)
        status_has("^showing: +site$", 60)

    def umbriel(cmd):
        return tv(f"sh -c 'UMBRIEL_SOCKET=$(ls $XDG_RUNTIME_DIR/umbriel-*.sock | head -n1) umbriel {cmd}'")

    def ask(what):
        # A slow Umbriel drops a request now and then.
        return json.loads(machine.wait_until_succeeds(umbriel(f"{what} --json"), timeout=60))

    def screens_are(want):
        # What each screen that is on shows, and * where the focus is.
        for _ in range(60):
            on = [o["name"] for o in ask("outputs") if o["enabled"]]
            shown = [w for w in ask("workspaces") if w["active"] and w["output"] in on]
            got = " ".join(sorted(w["output"] + ":" + w["name"] + "*" * w["focused"] for w in shown))
            if got == want:
                return
            machine.sleep(1)
        print(machine.execute(tv("oberon screens"))[1])
        raise Exception(f"the screens are {got!r}, not {want!r}")

    def cable(state):
        machine.succeed(f"echo {state} > /sys/class/drm/card0-Virtual-1/status")
        machine.succeed("udevadm trigger -c change /sys/class/drm/card0")

    def sound_is_on(name):
        machine.wait_until_succeeds(tv("wpctl inspect @DEFAULT_AUDIO_SINK@") + f" | grep -F '{name}'", timeout=60)

    def windows():
        return sorted(w["id"] for w in ask("windows") if w["app_id"] != "at.yrlf.wl_mirror")

    def mirrors():
        return [w["output"] for w in ask("windows") if w["app_id"] == "at.yrlf.wl_mirror" and w["fullscreen"]]

    with subtest("A TV is plugged into a laptop, and pulled out"):
        before = windows()
        speakers = [o["id"] for o in json.loads(machine.succeed(tv("pw-dump"))) if o.get("info", {}).get("props", {}).get("node.name") == "test.speakers"]
        machine.succeed(tv(f"wpctl set-default {speakers[0]}"))
        sound_is_on("test.speakers")
        machine.succeed(umbriel("output-create eDP-1 1280x720"))
        screens_are("Virtual-1:app-site*")
        sound_is_on("test.hdmi-stereo")
        cable("off")
        screens_are("eDP-1:app-site*")
        sound_is_on("test.speakers")
        status_has("^showing: +site$", 60)
        cable("on")
        screens_are("Virtual-1:app-site*")
        sound_is_on("test.hdmi-stereo")
        assert windows() == before, "a window was closed or opened"

    with subtest("Both screens have the same picture"):
        machine.succeed(tv("oberon screens same"))
        machine.wait_until_succeeds("pgrep -a wl-mirror", timeout=60)
        for _ in range(60):
            if mirrors():
                break
            machine.sleep(1)
        assert mirrors() == ["eDP-1"], mirrors()
        machine.succeed(tv("oberon screens") + " | grep -E '^[*] Virtual-1 .*shows site, the TV'")

    with subtest("Each screen has its own app"):
        machine.succeed(tv("oberon screens each"))
        machine.wait_until_fails("pgrep -a wl-mirror", timeout=30)
        screens_are("Virtual-1:app-site* eDP-1:home")
        machine.succeed(tv("oberon screens control eDP-1"))
        screens_are("Virtual-1:app-site eDP-1:home*")
        machine.succeed(tv("oberon open system"), timeout=120)
        screens_are("Virtual-1:app-site eDP-1:app-system*")
        # The pointer stays on the screen that is controlled.
        machine.succeed(tv("oberon screens control Virtual-1"))
        for move in ['{"t":"move","dx":2000,"dy":2000}'] * 6 + ['{"t":"click"}']:
            machine.succeed(tv(f"curl -fsS --unix-socket /run/user/$(id -u tv)/oberon.sock http://tv/api/pointer -d '{move}'"))
        machine.sleep(3)
        screens_are("Virtual-1:app-site* eDP-1:app-system")
        cable("off")
        screens_are("eDP-1:app-site*")
        cable("on")
        screens_are("Virtual-1:app-site* eDP-1:home")
        machine.succeed(tv("oberon screens tv"))
        screens_are("Virtual-1:app-site*")
        machine.succeed(umbriel("output-destroy eDP-1"))
        sound_is_on("test.speakers")
        machine.fail("journalctl -b | grep 'arrange the screens'")

    # Twice: greetd logs in differently after the first session and after the
    # later ones.
    for time in ["once", "twice"]:
        with subtest(f"The TV comes back after the compositor crashes {time}"):
            old = umbriel_pid()
            machine.succeed(f"kill -KILL {old}")
            machine.wait_until_succeeds(tv(f"systemctl --user show -P MainPID umbriel | grep -vx -e 0 -e {old}"), timeout=300)
            tv_is_up()
    machine.screenshot("after-crash")

    with subtest("The style outlives the restarts, until it is reset"):
        machine.succeed(tv("oberon style") + " | grep -F '* claude'")
        machine.succeed(tv("oberon style reset"))
        machine.succeed(tv("oberon style") + " | grep -F '* noctalia'")

    machine.fail("journalctl -b | grep -i 'ordering cycle'")
  '';
}
