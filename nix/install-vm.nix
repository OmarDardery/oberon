# What the tests that install from the stick share: the stick, a computer with
# two disks, and helpers for the driver. The stick is the released one plus the
# test driver's back door.
{ pkgs, installer, efi, cached ? [ ], live ? [ ], network ? "-nic user,model=virtio-net-pci,restrict=on" }:

let
  inherit (pkgs) lib;
in
rec {
  iso = (installer {
    extra = "nix/install-test-host.nix";
    live = [
      ({ modulesPath, ... }: {
        imports = [ "${modulesPath}/testing/test-instrumentation.nix" ];
        isoImage.squashfsCompression = "zstd -Xcompression-level 3";
      })
    ]
    ++ live;
  }).config.system.build.isoImage;

  # A second disk that must survive. It has the app, and the tools that a real
  # TV downloads to rebuild itself.
  otherDisk = pkgs.runCommand "other-disk.qcow2" { nativeBuildInputs = [ pkgs.e2fsprogs pkgs.qemu-utils ]; } ''
    mkdir root
    cp -r ${pkgs.mkBinaryCache { rootPaths = [ pkgs.galculator ] ++ cached ++ import ./offline.nix { inherit pkgs; }; }}/* root/
    echo "keep me" > root/photo
    truncate -s 40G disk
    mkfs.ext4 -q -L cache -d root disk
    qemu-img convert -O qcow2 disk $out
  '';

  computer = stick: lib.concatStringsSep " " (
    [
      "${pkgs.qemu_test}/bin/qemu-system-x86_64 -machine q35,accel=kvm:tcg -cpu max -smp 4 -m 4096"
      "-vga none -device virtio-gpu-pci,xres=1280,yres=720"
      network
      # The other disk is there to be left alone.
      "-drive id=other,file=$DISKS/other.qcow2,if=none -device ide-hd,bus=ide.0,drive=other,serial=OTHER,model=OtherDisk"
      "-drive id=target,file=$DISKS/target.qcow2,if=none,discard=unmap -device ide-hd,bus=ide.1,drive=target,serial=TARGET,model=TestDisk,bootindex=2"
    ]
    ++ lib.optional stick "-device qemu-xhci -drive id=stick,file=$(echo ${iso}/iso/*.iso),if=none,format=raw,readonly=on -device usb-storage,drive=stick,bootindex=1"
    ++ lib.optionals efi [
      "-drive if=pflash,format=raw,unit=0,readonly=on,file=${pkgs.OVMF.firmware}"
      "-drive if=pflash,format=raw,unit=1,file=$DISKS/vars.fd"
    ]
  );

  # The driver doesn't stop machines that a script makes, and then waits for
  # them forever.
  testScript = script: ''
    made = []
    try:
    ${lib.concatMapStringsSep "\n" (line: "    " + line) (lib.splitString "\n" (helpers + script))}
    finally:
        for machine in made:
            machine.crash()
  '';

  helpers = ''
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

    def as_user(user):
        return f"runuser -u {user} -- env XDG_RUNTIME_DIR=/run/user/$(id -u {user})"

    TV = as_user("tv")

    def windows(user):
        return as_user(user) + f" UMBRIEL_SOCKET=$(ls /run/user/$(id -u {user})/umbriel-*.sock) umbriel windows"

    def pause(seconds=1):
        time.sleep(seconds * (1 if kvm else 3))

    def press(machine, *keys):
        for key in keys:
            machine.send_key(key)
            pause()

    stick = create_machine("""${computer true}""", name="stick")
    made.append(stick)

    def step(name, timeout=120):
        stick.wait_until_succeeds(f"{windows('nixos')} | grep 'Install Oberon: {name}'", timeout=timeout * slow)
        pause(2)
        stick.screenshot(f"installer-{name.lower()}")

    # The kernel numbers the disks in the order it finds them, which changes.
    def choose_disk():
        names = [d["name"] for d in json.loads(stick.succeed("curl -s http://127.0.0.1:8096/api/disks"))]
        press(stick, *["down"] * names.index("TestDisk"), "ret")

    def installed(window=True):
        started = time.monotonic()
        while True:
            job = json.loads(stick.succeed("curl -s http://127.0.0.1:8096/api/job"))
            print(job["phase"], job["progress"], round(time.monotonic() - started))
            if job["phase"] == "failed":
                raise Exception(job["error"] + "\n" + job.get("log", ""))
            if job["phase"] == "done":
                break
            pause(5)
        if window:
            step("Done")

    tv = create_machine("""${computer false}""", name="tv")
    made.append(tv)

    def status_has(text, timeout=300):
        tv.wait_until_succeeds(f"{TV} oberon status | grep -E '{text}'", timeout=timeout * slow)

    def home():
        status_has("^showing: +home$")
        status_has("loaded=true")
        pause(3)

  '';
}
