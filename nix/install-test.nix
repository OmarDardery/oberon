# Installs Oberon the way a person does: starts a computer from the stick,
# answers the installer's questions with the keyboard, restarts into the TV,
# gets an app with the keyboard, edits the config by hand and rebuilds. The
# computer has no network, so this also shows that the stick has everything.
{ pkgs, installer, efi }:

let
  vm = import ./install-vm.nix { inherit pkgs installer efi; };
in
pkgs.testers.runNixOSTest {
  name = "oberon-install-${if efi then "efi" else "bios"}";
  nodes = { };
  globalTimeout = 4 * 3600; # for computers without KVM
  passthru = { inherit (vm) iso; };

  testScript = vm.testScript ''
    with subtest("The installer comes up"):
        stick.start()
        stick.wait_for_unit("oberon-installer.service", timeout=300 * slow)
        step("Language", 300)
        print(stick.succeed("free -m; systemctl --no-legend list-units --type=service --state=running; ss -tulpn"))

    with subtest("Its questions are answered"):
        stick.send_chars("egypt")
        press(stick, "ret", "ret")
        step("Keyboard")
        press(stick, "ret")
        step("Internet")
        press(stick, "ret")
        step("Time")
        press(stick, "ret")
        step("Names")
        press(stick, "tab")
        stick.send_chars("2468")
        press(stick, "tab")
        stick.send_chars("correct horse")
        press(stick, "tab")
        stick.send_chars("correct horse")
        press(stick, "ret")
        step("Disk")
        # The second disk in the list.
        press(stick, "down", "ret")
        stick.screenshot("installer-disk-chosen")
        press(stick, "ret")
        step("Check")
        stick.send_chars("erase")
        press(stick, "ret")
        step("Installing")

    with subtest("It installs"):
        installed()
        stick.succeed("mkdir /other && mount -o ro /dev/disk/by-label/cache /other && grep 'keep me' /other/photo && umount /other")
        press(stick, "ret")
        stick.wait_for_shutdown()

    with subtest("The TV starts from its own disk"):
        tv.start()
        home()
        tv.screenshot("tv-first-start")
        tv.succeed("test $(hostname) = tv")
        tv.succeed("test $(readlink /etc/localtime | grep -c Africa/Cairo) = 1")
        tv.succeed("localectl | grep 'X11 Layout: us,eg'")
        tv.succeed("getent shadow admin | grep -F 'admin:$'")
        tv.succeed("oberon store status | grep 'PIN set: true'")
        tv.succeed("! ls /etc/nixos/*.pem && ! grep -r 'correct horse' /etc/nixos")
        print(tv.succeed("free -m; systemctl --no-legend list-units --type=service --state=running; ps -eo rss,args --sort=-rss | head -25"))

    with subtest("An app is installed from the TV"):
        press(tv, "up", "left", "left", "left", "left", "left", "left", "ret")
        pause(3)
        tv.screenshot("tv-store")
        tv.send_chars("galculator")
        pause(3)
        tv.screenshot("tv-search")
        press(tv, "ret", "ret")
        tv.screenshot("tv-app")
        press(tv, "ret")
        tv.send_chars("2468")
        press(tv, "ret")
        tv.wait_until_succeeds("oberon store status | grep 'last change: install Galculator'", timeout=60 * slow)
        tv.screenshot("tv-installing")
        tv.wait_until_succeeds("oberon store status | grep -E 'install Galculator: (done|failed)'", timeout=600 * slow)
        print(tv.succeed("oberon store status"))
        tv.succeed("oberon store status | grep 'install Galculator: done'")
        print(tv.succeed("nix --extra-experimental-features 'nix-command flakes' profile list --profile /nix/var/nix/profiles/oberon/apps"))
        tv.succeed(f"{TV} oberon home")
        pause(3)
        tv.screenshot("tv-home-with-app")

    with subtest("It opens"):
        tv.succeed(f"{TV} oberon open galculator")
        status_has("^showing: +galculator$")
        tv.wait_until_succeeds(f"{windows('tv')} | grep -i galculator", timeout=60 * slow)
        pause(3)
        tv.screenshot("tv-app-open")
        tv.succeed(f"{TV} oberon home")

    with subtest("Editing the files by hand and rebuilding keeps the app"):
        tv.succeed(
            """sed -i 's|^  # Apps can be here too|  programs.oberon.apps.byhand = { name = "By hand"; url = "http://localhost/"; };\\n&|' /etc/nixos/configuration.nix""",
            "grep byhand /etc/nixos/configuration.nix",
        )
        tv.succeed("nixos-rebuild switch --flake /etc/nixos#default >&2", timeout=900 * slow)
        status_has("byhand")
        status_has("galculator")
        home()
        tv.screenshot("tv-by-hand")

    with subtest("Both are there after a restart"):
        tv.shutdown()
        tv.start()
        home()
        status_has("byhand")
        status_has("galculator")
        tv.screenshot("tv-second-start")

    with subtest("Removing the app on the TV leaves the config alone"):
        tv.succeed("oberon store remove galculator >&2", timeout=900 * slow)
        status_has("byhand")
        tv.fail(f"{TV} oberon status | grep galculator")
        tv.succeed("grep 'By hand' /etc/nixos/configuration.nix")
  '';
}
