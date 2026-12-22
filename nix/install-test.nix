# Installs Oberon the way a person does: starts a computer from the stick,
# answers the installer's questions with the keyboard, restarts into the TV,
# gets an app with the keyboard, edits the config by hand and rebuilds. The
# computer has no network, so this also shows that the stick has everything.
#
# The stick is the released one plus the test driver's back door.
{ pkgs, installer, efi }:

let
  inherit (pkgs) lib;
  iso = (installer {
    extra = "nix/install-test-host.nix";
    live = [
      ({ modulesPath, ... }: {
        imports = [ "${modulesPath}/testing/test-instrumentation.nix" ];
        isoImage.squashfsCompression = "zstd -Xcompression-level 3";
      })
    ];
  }).config.system.build.isoImage;

  # A second disk that must survive. It has the app, and the tools that a real
  # TV downloads to rebuild itself.
  otherDisk = pkgs.runCommand "other-disk.qcow2" { nativeBuildInputs = [ pkgs.e2fsprogs pkgs.qemu-utils ]; } ''
    mkdir root
    cp -r ${pkgs.mkBinaryCache { rootPaths = [ pkgs.galculator ] ++ import ./offline.nix { inherit pkgs; }; }}/* root/
    echo "keep me" > root/photo
    truncate -s 40G disk
    mkfs.ext4 -q -L cache -d root disk
    qemu-img convert -O qcow2 disk $out
  '';

  machine = stick: lib.concatStringsSep " " (
    [
      "${pkgs.qemu_test}/bin/qemu-system-x86_64 -machine q35,accel=kvm:tcg -cpu max -smp 4 -m 4096"
      "-vga none -device virtio-gpu-pci,xres=1280,yres=720"
      "-nic user,model=virtio-net-pci,restrict=on"
      # The other disk comes first, so taking the first one would be noticed.
      "-drive id=other,file=$DISKS/other.qcow2,if=none -device ide-hd,bus=ide.0,drive=other,serial=OTHER,model=OtherDisk"
      "-drive id=target,file=$DISKS/target.qcow2,if=none,discard=unmap -device ide-hd,bus=ide.1,drive=target,serial=TARGET,model=TestDisk,bootindex=2"
    ]
    ++ lib.optional stick "-device qemu-xhci -drive id=stick,file=$(echo ${iso}/iso/*.iso),if=none,format=raw,readonly=on -device usb-storage,drive=stick,bootindex=1"
    ++ lib.optionals efi [
      "-drive if=pflash,format=raw,unit=0,readonly=on,file=${pkgs.OVMF.firmware}"
      "-drive if=pflash,format=raw,unit=1,file=$DISKS/vars.fd"
    ]
  );

  script = ''
    import json, os, subprocess, time

    # Without KVM everything takes about ten times as long.
    kvm = os.path.exists("/dev/kvm")
    slow = 1 if kvm else 8
    disks = os.path.join(os.environ.get("TMPDIR", "/tmp"), "disks")
    os.makedirs(disks)
    os.environ["DISKS"] = disks
    for cmd in [
        ["cp", "${otherDisk}", f"{disks}/other.qcow2"],
        ["cp", "${pkgs.OVMF.variables}", f"{disks}/vars.fd"],
        ["chmod", "u+w", f"{disks}/other.qcow2", f"{disks}/vars.fd"],
        ["${pkgs.qemu-utils}/bin/qemu-img", "create", "-q", "-f", "qcow2", f"{disks}/target.qcow2", "40G"],
    ]:
        subprocess.run(cmd, check=True)

    TV = "runuser -u tv -- env XDG_RUNTIME_DIR=/run/user/$(id -u tv)"
    WINDOWS = TV + " UMBRIEL_SOCKET=$(ls /run/user/$(id -u tv)/umbriel-*.sock) umbriel windows"

    def pause(seconds=1):
        time.sleep(seconds * (1 if kvm else 3))

    def press(machine, *keys):
        for key in keys:
            machine.send_key(key)
            pause()

    with subtest("The installer comes up"):
        stick = create_machine("""${machine true}""", name="stick")
        made.append(stick)
        stick.start()

        def step(name, timeout=120):
            stick.wait_until_succeeds(f"{WINDOWS} | grep 'Install Oberon: {name}'", timeout=timeout * slow)
            pause(2)
            stick.screenshot(f"installer-{name.lower()}")

        stick.wait_for_unit("oberon-installer.service", timeout=300 * slow)
        step("Language", 300)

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
        started = time.monotonic()
        while True:
            job = json.loads(stick.succeed("curl -s http://127.0.0.1:8096/api/job"))
            print(job["phase"], job["progress"], round(time.monotonic() - started))
            if job["phase"] == "failed":
                raise Exception(job["error"] + "\n" + job.get("log", ""))
            if job["phase"] == "done":
                break
            pause(5)
        step("Done")
        stick.succeed("mkdir /other && mount -o ro /dev/disk/by-label/cache /other && grep 'keep me' /other/photo && umount /other")
        press(stick, "ret")
        stick.wait_for_shutdown()

    tv = create_machine("""${machine false}""", name="tv")
    made.append(tv)

    def status_has(text, timeout=300):
        tv.wait_until_succeeds(f"{TV} oberon status | grep -E '{text}'", timeout=timeout * slow)

    def home():
        status_has("^showing: +home$")
        status_has("loaded=true")
        pause(3)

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
        print(tv.succeed("cat /etc/nixos/apps.json"))
        tv.succeed(f"{TV} oberon home")
        pause(3)
        tv.screenshot("tv-home-with-app")

    with subtest("It opens"):
        tv.succeed(f"{TV} oberon open galculator")
        status_has("^showing: +galculator$")
        tv.wait_until_succeeds(f"{WINDOWS} | grep -i galculator", timeout=60 * slow)
        pause(3)
        tv.screenshot("tv-app-open")
        tv.succeed(f"{TV} oberon home")

    with subtest("Editing the files by hand and rebuilding keeps both"):
        tv.succeed(
            """sed -i 's|^  # How this computer starts|  programs.oberon.apps.byhand = { name = "By hand"; url = "http://localhost/"; };\\n&|' /etc/nixos/configuration.nix""",
            """${pkgs.jq}/bin/jq '.apps.galculator.name = "Sums" | .note = "mine"' /etc/nixos/apps.json > /tmp/a && cp /tmp/a /etc/nixos/apps.json""",
        )
        tv.succeed("nixos-rebuild switch --flake /etc/nixos#default >&2", timeout=900 * slow)
        status_has("byhand")
        status_has("galculator")
        tv.succeed("grep Sums /etc/oberon/config.json")
        home()
        tv.screenshot("tv-by-hand")

    with subtest("Both are there after a restart"):
        tv.shutdown()
        tv.start()
        home()
        status_has("byhand")
        status_has("galculator")
        tv.screenshot("tv-second-start")

    with subtest("Removing the app on the TV leaves the rest of the files alone"):
        tv.succeed("oberon store remove galculator >&2", timeout=900 * slow)
        status_has("byhand")
        tv.fail(f"{TV} oberon status | grep galculator")
        tv.succeed("grep '\"note\": \"mine\"' /etc/nixos/apps.json", "grep 'By hand' /etc/nixos/configuration.nix")
        print(tv.succeed("cat /etc/nixos/apps.json"))
  '';
in
pkgs.testers.runNixOSTest {
  name = "oberon-install-${if efi then "efi" else "bios"}";
  nodes = { };
  globalTimeout = 4 * 3600; # for computers without KVM
  passthru = { inherit iso; };

  # The driver doesn't stop machines that a script makes, and then waits for
  # them forever.
  testScript = ''
    made = []
    try:
    ${lib.concatMapStringsSep "\n" (line: "    " + line) (lib.splitString "\n" script)}
    finally:
        for machine in made:
            machine.crash()
  '';
}
