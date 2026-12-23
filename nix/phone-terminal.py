# What a phone does: pair, log in, and use the shell, for boot-test.nix.
import json
import sys
import time
import urllib.request
from websockets.sync.client import connect

code, password = sys.argv[1:]
req = urllib.request.Request("http://127.0.0.1:8095/api/pair", json.dumps({"code": code, "device": "Test phone"}).encode())
token = json.load(urllib.request.urlopen(req))["token"]


def login(user, password):
    ws = connect("ws://127.0.0.1:8095/api/terminal?token=" + token)
    ws.send(json.dumps({"user": user, "password": password, "rows": 30, "cols": 100}))
    return ws, json.loads(ws.recv(30)).get("error", "")


def run(ws, command, want):
    ws.send(json.dumps({"text": command + "\r"}))
    got = ""
    end = time.time() + 30
    while want not in got:
        assert time.time() < end, f"{command}: no {want!r} in {got!r}"
        got += ws.recv(30).decode(errors="replace")
    print(got)


for user, word, want in [("admin", "wrong", "Wrong password"), ("root", password, "may not use"), ("tv", password, "may not use")]:
    error = login(user, word)[1]
    assert want in error, f"{user}: {error!r}"
ws, error = login("admin", password)
assert not error, error
# The quotes keep the typed line from matching.
run(ws, "echo ''I''am $(id -un) in $PWD, $(stty size), $TERM", "Iam admin in /home/admin, 30 100, xterm-256color")
run(ws, "sudo -n true || echo no''root", "noroot")
run(ws, "echo '" + password + "' | sudo -S sh -c 'echo; echo ro\"\"ot $(id -u)'", "root 0")
run(ws, "nohup sleep 4321 >/dev/null 2>&1 &", "$")
run(ws, "(trap '' HUP TERM; exec setsid sleep 4322) & echo do''ne", "done")
run(ws, "sudo setsid sleep 4323 & sleep 1; echo th''ere", "there")
run(ws, "echo count=$(pgrep -af 'sleep 432[123]' | grep -c '^[0-9]* sleep')", "count=3")
ws.close()
