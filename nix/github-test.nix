# A TV whose config is in a private repository: installs it from the stick with a
# sign-in to a stand-in for GitHub, then syncs, with everything that can go wrong.
# At the end it exports what was added on the TV, and installs another from that.
{ pkgs, installer, self, lock }:

let
  inherit (pkgs) lib;

  # GitHub's certificate, from an authority that only this test knows.
  certs = pkgs.runCommand "github-certs" { nativeBuildInputs = [ pkgs.openssl ]; } ''
    mkdir $out && cd $out
    openssl req -x509 -newkey rsa:2048 -nodes -days 36500 -subj "/CN=Test authority" -keyout ca.key -out ca.pem
    openssl req -newkey rsa:2048 -nodes -subj "/CN=github.com" -keyout key.pem -out req.pem
    openssl x509 -req -in req.pem -CA ca.pem -CAkey ca.key -days 36500 -out cert.pem \
      -extfile <(echo "subjectAltName=DNS:github.com,DNS:api.github.com")
    ${pkgs.openssh}/bin/ssh-keygen -q -t ed25519 -N "" -f host
    echo "github.com $(cut -d' ' -f1,2 host.pub)" > known_hosts
  '';

  # sops-nix is not part of Oberon. This shows that a config can bring it along.
  sops-nix = builtins.fetchGit {
    url = "https://github.com/Mic92/sops-nix";
    rev = "031cadb3ecf121a36c6808fd920bc7475e4215e7";
  };
  sops-install-secrets = (pkgs.callPackage sops-nix { }).sops-install-secrets;

  configuration = pkgs.writeText "configuration.nix" ''
    { pkgs, lib, ... }:
    {
      networking.hostName = "living-room";
      time.timeZone = "Africa/Cairo";
      programs.oberon.apps.first = { name = "First"; url = "http://localhost/"; };
      programs.oberon.store.github = {
        clientId = "Iv1.test";
        app = "oberon-tv";
        knownHosts = ./known_hosts;
      };
      # Another authority for the whole system would rebuild Nix's own list,
      # which needs the internet.
      systemd.services.oberon-store.environment = rec { SSL_CERT_FILE = "''${./ca.pem}"; NIX_SSL_CERT_FILE = SSL_CERT_FILE; };
      # more
    }
  '';
  # The whole repository: like /etc/nixos on a TV, without machine.nix.
  template = pkgs.callPackage ./template.nix { inherit self lock; extra = "nix/install-test-host.nix"; };
  repo = pkgs.runCommand "repo" { } ''
    mkdir $out && cd $out
    sed 's| ./machine.nix||' ${template}/flake.nix > flake.nix
    cp ${template}/flake.lock flake.lock
    cp ${configuration} configuration.nix
    cp ${certs}/ca.pem ${certs}/known_hosts .
    ! grep -F "[ ./configuration.nix ./machine.nix" flake.nix
  '';

  # Oberon as GitHub gives it: a config without a flake.lock asks for the newest.
  oberon = pkgs.runCommand "oberon.tar.gz" { } ''
    tar -czf $out --sort=name --mtime=@${toString self.lastModified} --owner=0 --group=0 \
      --transform 's|^\.|oberon|' -C ${self} .
  '';

  vm = import ./install-vm.nix {
    inherit pkgs;
    installer = args: installer (args // { github = import ./github.nix // { clientId = "Iv1.test"; app = "oberon-tv"; }; });
    efi = true;
    cached = [ sops-install-secrets ];
    live = [
      {
        security.pki.certificateFiles = [ "${certs}/ca.pem" ];
        # In place of the internet, as in install-test-host.nix.
        nix.settings.substituters = lib.mkForce [ "file:///cache?trusted=1" ];
        nix.settings.extra-substituters = lib.mkForce [ ];
        systemd.mounts = [
          { what = "/dev/disk/by-label/cache"; where = "/cache"; type = "ext4"; options = "ro"; wantedBy = [ "multi-user.target" ]; }
        ];
      }
    ];
    network = "-netdev vde,id=net,sock=$QEMU_VDE_SOCKET_1 -device virtio-net-pci,netdev=net";
  };
in
pkgs.testers.runNixOSTest {
  name = "oberon-github";
  globalTimeout = 5 * 3600;

  # The home network's router and GitHub in one.
  nodes.github = {
    networking.firewall.enable = false;
    services.dnsmasq = {
      enable = true;
      settings = {
        interface = "eth1";
        dhcp-range = "192.168.1.100,192.168.1.200";
        address = "/github.com/192.168.1.1";
        no-resolv = true;
      };
    };
    systemd.services.fake-github = {
      wantedBy = [ "multi-user.target" ];
      path = [ pkgs.gitMinimal ];
      environment.GIT_CONFIG_COUNT = "1";
      environment.GIT_CONFIG_KEY_0 = "safe.directory";
      environment.GIT_CONFIG_VALUE_0 = "*";
      serviceConfig.RuntimeDirectory = "github";
      serviceConfig.RuntimeDirectoryPreserve = true;
      serviceConfig.ExecStart = "${pkgs.python3}/bin/python ${./fake-github.py} ${certs} ${self.rev or "none"} ${oberon}";
    };
    # For the deploy key.
    services.openssh = {
      enable = true;
      hostKeys = [ { type = "ed25519"; path = "/etc/ssh/github"; } ];
    };
    environment.etc."ssh/github" = { source = "${certs}/host"; mode = "0400"; };
    users.users.git = { isNormalUser = true; shell = "${pkgs.gitMinimal}/bin/git-shell"; };
    programs.git = {
      enable = true;
      config = {
        user.name = "Omar";
        user.email = "omar@example.org";
        safe.directory = "*";
        init.defaultBranch = "main";
      };
    };
    environment.systemPackages = [ pkgs.sops pkgs.age ];
  };

  testScript = vm.testScript ''
    import base64
    import contextlib

    github.start()
    github.wait_for_unit("fake-github.service")
    github.succeed(
        "cp -r ${repo} /root/tv && chmod -R u+w /root/tv",
        "git init --bare /omar/tv.git && chown -R git /omar",
        "cd /root/tv && git init && git add -A && git commit -m first && git remote add origin /omar/tv.git && git push origin main",
    )

    def push(change, message):
        github.succeed(f"cd /root/tv && {change} && git add -A && git commit -m '{message}' && git push origin main")
        return github.succeed("git -C /root/tv rev-parse HEAD").strip()

    def config(line):
        "Replaces the last lines of the config."
        return f"sed -i '/# more/,$d' configuration.nix && printf '%s\\n' '# more' '{line}' '}}' >> configuration.nix"

    with subtest("The installer reads a private repository"):
        stick.start()
        stick.wait_for_unit("oberon-installer.service", timeout=300 * slow)
        step("Language", 300)
        press(stick, "down", "ret", "ret")
        step("Keyboard")
        press(stick, "ret")
        step("Internet")
        stick.wait_until_succeeds("curl -sf --max-time 5 https://github.com/ -o /dev/null -w '%{http_code}' | grep 404 || curl -s https://github.com | grep 'Not Found'", timeout=60 * slow)
        stick.screenshot("installer-internet")
        press(stick, "shift-tab", "shift-tab", "ret")
        step("GitHub")
        # From the field past "Look" to "Sign in to GitHub".
        press(stick, "tab", "tab", "ret")
        stick.wait_until_succeeds("curl -s http://127.0.0.1:8096/api/github | grep WDJB-MJHT", timeout=30 * slow)
        pause(2)
        stick.screenshot("installer-github-code")
        github.succeed("touch /run/github/approved")
        stick.wait_until_succeeds("curl -s http://127.0.0.1:8096/api/github | grep '\"user\":\"omar\"'", timeout=60 * slow)
        pause(4)
        stick.screenshot("installer-github-repos")
        press(stick, "ret")  # the only repository
        # Asks for the same as the page, which got its answer when this comes.
        look = stick.succeed("curl -s -H 'X-Oberon: installer' -d '{\"repo\":\"omar/tv\"}' http://127.0.0.1:8096/api/github/look", timeout=300 * slow)
        assert "nixosConfigurations.default" in look, look
        pause(2)
        stick.screenshot("installer-github-look")
        press(stick, "ret")
        step("Names", 600)
        stick.send_chars("2468")
        press(stick, "tab")
        stick.send_chars("correct horse")
        press(stick, "tab")
        stick.send_chars("correct horse")
        press(stick, "ret")
        step("Disk")
        choose_disk()
        press(stick, "ret")
        step("Check")
        stick.send_chars("erase")
        press(stick, "ret")
        step("Installing")
        installed()
        press(stick, "ret")
        stick.wait_for_shutdown()

    def store(command, timeout=900):
        return tv.succeed(f"oberon store {command} 2>&1", timeout=timeout * slow)

    def refused(command, why, timeout=900):
        said = tv.fail(f"oberon store {command} 2>&1", timeout=timeout * slow)
        print(said)
        assert why in said, f"expected {why!r}"

    def running():
        return tv.succeed("readlink /run/current-system /nix/var/nix/profiles/system").split()[0]

    def commit():
        return json.loads(tv.succeed("cat /etc/nixos/flake.lock"))["nodes"]["config"]["locked"]["rev"]

    with subtest("The TV starts with the config from the repository"):
        tv.start()
        home()
        tv.screenshot("tv-first-start")
        tv.succeed("test $(hostname) = living-room")
        status_has("first")
        first = commit()
        print(store("status"))
        tv.succeed("test $(stat -c %a:%U /var/lib/oberon-store/github.json) = 600:root")
        # No token in the config, the Nix store's own files of it, or the log.
        tv.fail("grep -r ghu_ /etc/nixos || journalctl | grep -E 'gh[ur]_'")

    # Getting here takes most of an hour, so one run finds every mistake.
    failed = []

    @contextlib.contextmanager
    def part(name):
        try:
            with subtest(name):
                yield
        except Exception as e:
            failed.append(f"{name}: {e}")

    with part("A sync uses a new commit without a restart"):
        second = push(config('programs.oberon.apps.second = { name = "Second"; url = "http://localhost/2"; };'), "second")
        print(store("sync"))
        assert commit() == second
        status_has("second")
        home()
        tv.screenshot("tv-synced")
        good = running()

    with part("An app from the TV stays through syncs"):
        store("install galculator")
        status_has("galculator")

    with part("Environment variables reach an app"):
        tv.succeed("umask 077; echo 'FROM_FILE=file' > /run/tv.env; chown tv /run/tv.env")
        push(config('programs.oberon.env.FROM_CONFIG = "config"; programs.oberon.environmentFiles = [ "/run/tv.env" ];'), "variables")
        store("sync")
        tv.succeed(f"{TV} oberon open galculator")
        tv.wait_until_succeeds("pgrep -u tv galculator", timeout=60 * slow)
        found = tv.succeed("tr '\\0' '\\n' < /proc/$(pgrep -u tv galculator | head -1)/environ")
        assert "FROM_CONFIG=config" in found and "FROM_FILE=file" in found, found
        tv.succeed(f"{TV} oberon home")
        good, last = running(), commit()

    def unchanged():
        assert running() == good and commit() == last, f"{running()} {commit()}"

    with part("A config with a mistake changes nothing"):
        push(config("this is not Nix"), "typo")
        refused("sync", "The configuration has an error")
        unchanged()

    with part("One that doesn't build changes nothing"):
        push(config('system.extraDependencies = [ (pkgs.runCommand "broken" { } "echo broken on purpose; exit 1") ];'), "broken")
        refused("sync", "Building it failed")
        unchanged()

    with part("One without Oberon is refused"):
        push(config("programs.oberon.enable = lib.mkForce false;"), "no TV")
        refused("sync", "take the TV’s screen away")
        unchanged()

    with part("One that breaks the network is undone"):
        push(config('networking.hosts."127.0.0.9" = [ "github.com" "api.github.com" ];'), "no network")
        refused("sync", "couldn’t reach the internet any more")
        unchanged()
        home()
        tv.succeed("curl -sk https://github.com | grep 'Not Found'")
        # The next look leaves that commit alone.
        store("sync --if-new")
        unchanged()

    with part("One prepared at night is checked after the start, and kept"):
        fine = push(config('programs.oberon.title = "Night";'), "night")
        store("update --later")
        assert running() == good
        tv.shutdown()
        tv.start()
        home()
        tv.wait_until_succeeds("test ! -e /var/lib/oberon-store/trial.json", timeout=300 * slow)
        assert commit() == fine and running() != good, f"{running()} {commit()}"
        good, last = running(), fine

    with part("A bad one prepared at night is undone, with one restart"):
        push(config('networking.hosts."127.0.0.9" = [ "github.com" "api.github.com" ];'), "no network at night")
        store("update --later")
        tv.shutdown()
        tv.start()
        # The TV goes back and restarts by itself, which ends this machine.
        tv.wait_for_shutdown()
        tv.start()
        home()
        unchanged()
        tv.succeed("test ! -e /var/lib/oberon-store/trial.json")
        store("sync --if-new")
        unchanged()

    with part("Without the internet it says so"):
        github.succeed("systemctl stop fake-github dnsmasq")
        try:
            refused("sync", "can’t reach")
        finally:
            github.succeed("systemctl start dnsmasq fake-github")
        tv.wait_until_succeeds("curl -sk https://github.com | grep 'Not Found'", timeout=60 * slow)
        unchanged()

    with part("A repository that isn't there"):
        refused("connect omar/nope", "GitHub finds no omar/nope")
        refused("connect not-a-repo", "OWNER/NAME")

    with part("sops-nix in the repository works"):
        secret = github.succeed("age-keygen 2>/dev/null | tee /root/key").strip().splitlines()[-1]
        key = github.succeed("age-keygen -y /root/key").strip()
        tv.succeed(f"mkdir -p /var/lib/sops && echo {secret} > /var/lib/sops/key")
        push(
            "cp -r ${sops-nix} sops-nix && chmod -R u+w sops-nix && echo 'env: TOPSECRET=yes' > secrets.yaml && "
            + f"SOPS_AGE_RECIPIENTS={key} sops encrypt -i secrets.yaml && "
            + "sed -i 's|^{ pkgs, lib, ... }:|{ config, pkgs, lib, ... }:|' configuration.nix && "
            + config('imports = [ ./sops-nix/modules/sops ]; sops = { defaultSopsFile = ./secrets.yaml; age.keyFile = "/var/lib/sops/key"; age.sshKeyPaths = [ ]; gnupg.sshKeyPaths = [ ]; secrets.env.owner = "tv"; }; programs.oberon.environmentFiles = [ config.sops.secrets.env.path ];'),
            "secrets",
        )
        print(store("sync"))
        tv.succeed("grep TOPSECRET=yes /run/secrets/env")
        tv.succeed(f"{TV} oberon restart galculator || {TV} oberon open galculator")
        tv.wait_until_succeeds("tr '\\0' '\\n' < /proc/$(pgrep -u tv galculator | head -1)/environ | grep TOPSECRET=yes", timeout=60 * slow)
        tv.succeed(f"{TV} oberon home")
        good, last = running(), commit()

    with part("Going back, and forth again"):
        store("back")
        assert running() != good and commit() != last
        store("back")
        unchanged()

    with part("An old sign-in is renewed, and a revoked one is said"):
        github.succeed("echo 60 > /run/github/lifetime")
        # Two renewals: the first still gets a long one.
        tv.succeed("sed -i 's/\"expires\":\"[^\"]*\"/\"expires\":\"2026-01-01T00:00:00Z\"/' /var/lib/oberon-store/github.json")
        before = github.succeed("cat /run/github/count")
        store("sync")
        store("sync")
        assert int(github.succeed("cat /run/github/count")) >= int(before) + 2
        github.succeed("rm /run/github/valid")
        refused("sync", "Sign in again")
        unchanged()

    with part("A deploy key instead of a sign-in"):
        key = store("deploy-key").strip().splitlines()[-1]
        assert key.startswith("ssh-ed25519 "), key
        refused("connect --key omar/tv < /dev/null", "Add the key to that repository")
        github.succeed(f"install -d -o git -m 700 /home/git/.ssh && echo '{key}' > /home/git/.ssh/authorized_keys && chown git /home/git/.ssh/authorized_keys")
        print(tv.succeed("echo yes | oberon store connect --key omar/tv default 2>&1", timeout=900 * slow))
        assert "git+ssh" in tv.succeed("cat /etc/nixos/flake.nix")
        third = push(config('programs.oberon.apps.third = { name = "Third"; url = "http://localhost/3"; };'), "third")
        store("sync")
        assert commit() == third
        status_has("third")

    with part("Everything is there after a restart"):
        tv.shutdown()
        tv.start()
        home()
        status_has("third")
        status_has("galculator")
        tv.screenshot("tv-second-start")

    with part("Back to the config on the TV"):
        print(store("disconnect"))
        assert "Oberon TV" in tv.succeed("cat /etc/nixos/flake.nix")
        status_has("galculator")
        tv.fail(f"{TV} oberon status | grep third")
        # Before the screensaver would bring it back.
        status_has("^showing: +home$", timeout=20)
        home()

    def api(method, path, body):
        send = body if body.startswith("@") else f"'{body}'"
        return tv.succeed(f"{TV} curl -sS --fail-with-body --unix-socket /run/user/$(id -u tv)/oberon.sock -X {method} -H 'Content-Type: application/json' --data-binary {send} http://localhost/api/{path}")

    def setup():
        "What a person sees: the tiles in their order, and the look with its picture."
        s = json.loads(api("GET", "state", ""))
        # The state has the address of a site added on the TV, for editing it.
        declared = json.loads(tv.succeed("cat /etc/oberon/config.json"))["apps"]
        return [(a["id"], a["name"], a.get("url") or declared.get(a["id"], {}).get("url")) for a in s["apps"]], [(x["id"], x["name"], x.get("ask")) for x in s.get("scripts", [])], s["style"]["id"], s["style"]["rev"]

    def added():
        s = json.loads(api("GET", "state", ""))
        return [a["id"] for a in s["apps"] if a.get("installed") or a.get("shortcut")] + [x["id"] for x in s.get("scripts", []) if not x.get("config")] + ["style"] * s["style"]["overridden"]

    def runs():
        "What the script says, wherever it comes from."
        api("POST", "scripts/run", '{"id": "who"}')
        tv.wait_until_succeeds(f"{TV} curl -sS --unix-socket /run/user/$(id -u tv)/oberon.sock http://localhost/api/state | grep '\"last\":\"ok\"'", timeout=30 * slow)
        return json.loads(api("GET", "scripts/who/output", ""))["output"]

    with part("An export has what was added on the TV"):
        api("POST", "shortcuts", '{"name": "News", "url": "http://localhost/news", "icon": "globe"}')
        api("POST", "shortcuts", '{"name": "A film", "url": "http://localhost/film", "icon": "film"}')
        api("PUT", "wallpaper", "@${self}/internal/style/wallpaper.jpg")
        api("PATCH", "style", '{"style": "claude", "tune": {"for": "claude", "roundness": 30}, "dim": 40}')
        api("POST", "env", '{"app": "", "name": "API_KEY", "value": "s3cret", "pin": "2468"}')
        # What Nix could take for its own: a dollar sign, quotes and new lines.
        script = json.dumps({"name": "Who", "text": 'x=me\nif true; then\n\techo "It is ''${x} $(id -un) in $PWD, $API_KEY"\nfi', "ask": True, "pin": "2468"})
        tv.succeed(f"echo {base64.b64encode(script.encode()).decode()} | base64 -d > /tmp/script.json && chmod 644 /tmp/script.json")
        api("POST", "scripts/save", "@/tmp/script.json")
        assert runs() == "It is me tv in /home/tv, s3cret"
        mine = setup()
        print(mine, added())
        assert added() == ["galculator", "web-news", "web-a-film", "who", "style"], added()
        export = json.loads(api("POST", "export", '{"pin": "2468"}'))
        assert export["whole"] and export["files"] == ["configuration.nix", "flake.nix", "tv-wallpaper.jpg", "tv.nix"], export["files"]
        assert "API_KEY" in " ".join(export["notes"])
        with open(f"{disks}/export.zip", "wb") as f:
            f.write(base64.b64decode(export["zip"]))
        github.copy_from_host(f"{disks}/export.zip", "/root/export.zip")
        print(github.succeed(
            "mkdir /root/home && cd /root/home && ${pkgs.python3}/bin/python -m zipfile -e /root/export.zip . && head -50 *.nix",
        ))
        github.fail("grep -r s3cret /root/home")
        github.succeed(
            "git init --bare /omar/home.git && chown -R git /omar/home.git",
            "cd /root/home && git init && git add -A && git commit -m export && git remote add origin /omar/home.git && git push origin main",
        )

    with part("The same TV follows it, and nothing is there twice"):
        print(tv.succeed("echo yes | oberon store connect omar/home 2>&1", timeout=900 * slow))
        home()
        tv.wait_until_succeeds(f"{TV} oberon status | grep web-news", timeout=60 * slow)
        assert setup() == mine, f"{setup()} {mine}"
        assert added() == [], added()
        assert runs() == "It is me tv in /home/tv, s3cret"
        tv.screenshot("tv-follows-export")

    with part("What is added later goes into the same file"):
        api("POST", "shortcuts", '{"name": "Radio", "url": "http://localhost/radio", "icon": "music"}')
        export = json.loads(api("POST", "export", '{"pin": "2468"}'))
        assert export["adds"] and export["files"] == ["tv.nix"], export
        with open(f"{disks}/more.zip", "wb") as f:
            f.write(base64.b64decode(export["zip"]))
        github.copy_from_host(f"{disks}/more.zip", "/root/more.zip")
        print(github.succeed("cd /root/home && ${pkgs.python3}/bin/python -m zipfile -e /root/more.zip . && git diff && git commit -am more && git push origin main"))
        mine = setup()
        store("sync")
        home()
        assert setup() == mine and added() == [], f"{setup()} {mine} {added()}"

    with part("A new computer installed from it is the same"):
        tv.shutdown()
        stick.start()
        stick.wait_for_unit("oberon-installer.service", timeout=300 * slow)
        stick.wait_for_unit("cache.mount", timeout=60 * slow)
        stick.wait_until_succeeds("curl -s https://github.com | grep 'Not Found'", timeout=60 * slow)

        def ask(what, body, timeout=600):
            return json.loads(stick.succeed(f"curl -sS --fail-with-body -H 'X-Oberon: installer' -d '{json.dumps(body)}' http://127.0.0.1:8096/api/{what}", timeout=timeout * slow))

        look = ask("github/look", {"repo": "omar/home"})
        repo = {"repo": "omar/home", "key": False, "output": look["best"], "commit": look["commit"]}
        host = ask("github/check", repo)["host"]
        disk = next(d for d in json.loads(stick.succeed("curl -s http://127.0.0.1:8096/api/disks")) if d["name"] == "TestDisk")
        ask("install", {
            "locale": "en_US", "keyboard": "us", "timezone": "Africa/Cairo", "name": host, "pin": "1357",
            "password": "correct horse", "disk": disk["id"], "erase": disk["name"], "repo": repo,
        })
        installed(window=False)
        stick.shutdown()
        tv.start()
        home()
        tv.wait_until_succeeds(f"{TV} oberon status | grep web-radio", timeout=60 * slow)
        assert setup() == mine and added() == [], f"{setup()} {mine} {added()}"
        tv.succeed(f"{TV} oberon open galculator")
        tv.wait_until_succeeds("pgrep -u tv galculator", timeout=60 * slow)
        tv.succeed(f"{TV} oberon home")
        pause(3)
        tv.screenshot("tv-from-export")

    assert not failed, failed
  '';
}
