"""What Oberon and Nix use of GitHub, for github-test.nix. One user, omar, has
the private repository in /omar/tv.git.

The test steers it with files in /run/github:
  approved   somebody typed the code
  lifetime   how many seconds an access token lasts
  valid      the access and refresh token that work now; remove it to revoke them
"""

import json
import os
import ssl
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs

STATE = "/run/github/"
REPO = "/omar/tv.git"


def read(name, default=""):
    try:
        with open(STATE + name) as f:
            return f.read().strip()
    except FileNotFoundError:
        return default


def git(*args):
    return subprocess.run(["git", "-C", REPO, *args], check=True, capture_output=True).stdout


def grant():
    n = int(read("count", "0")) + 1
    access, refresh = f"ghu_access{n:08}", f"ghr_refresh{n:08}"
    for name, text in ("count", str(n)), ("valid", access + " " + refresh):
        with open(STATE + name, "w") as f:
            f.write(text)
    return {
        "access_token": access,
        "expires_in": int(read("lifetime", "28800")),
        "refresh_token": refresh,
        "refresh_token_expires_in": 15897600,
        "token_type": "bearer",
        "scope": "",
    }


class Handler(BaseHTTPRequestHandler):
    def send(self, body, code=200, kind="application/json"):
        if not isinstance(body, bytes):
            body = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        form = parse_qs(self.rfile.read(int(self.headers["Content-Length"])).decode())
        one = {k: v[0] for k, v in form.items()}
        if one.get("client_id") != "Iv1.test":
            return self.send({"error": "Not Found"}, 404)
        if self.path == "/login/device/code":
            return self.send({"device_code": "dev", "user_code": "WDJB-MJHT", "verification_uri": "https://github.com/login/device", "expires_in": 900, "interval": 1})
        if self.path != "/login/oauth/access_token":
            return self.send({}, 404)
        if one["grant_type"] == "refresh_token":
            good = one["refresh_token"] in read("valid").split()[1:]
            return self.send(grant() if good else {"error": "bad_refresh_token"})
        self.send(grant() if os.path.exists(STATE + "approved") else {"error": "authorization_pending"})

    def do_GET(self):
        token = self.headers.get("Authorization", "").split(" ")[-1]
        if token and token not in read("valid").split()[:1]:
            return self.send({"message": "Bad credentials"}, 401)
        path = self.path.split("?")[0]
        if not token:
            # A private repository looks like none.
            return self.send({"message": "Not Found"}, 404)
        if path == "/user":
            return self.send({"login": "omar"})
        if path == "/user/installations":
            return self.send({"installations": [{"id": 7}]})
        if path == "/user/installations/7/repositories":
            return self.send({"repositories": [{"full_name": "omar/tv", "private": True}]})
        if path.startswith("/repos/omar/tv/commits/"):
            ref = path.rsplit("/", 1)[1]
            try:
                rev, tree = git("rev-parse", f"{ref}^{{commit}}", f"{ref}^{{tree}}").decode().split()
            except subprocess.CalledProcessError:
                return self.send({"message": "No commit found"}, 422)
            return self.send({"sha": rev, "commit": {"tree": {"sha": tree}}})
        if path.startswith("/repos/omar/tv/tarball/"):
            rev = path.rsplit("/", 1)[1]
            return self.send(git("archive", "--format=tar.gz", f"--prefix=omar-tv-{rev[:7]}/", rev), kind="application/x-gzip")
        self.send({"message": "Not Found"}, 404)


server = ThreadingHTTPServer(("", 443), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(sys.argv[1] + "/cert.pem", sys.argv[1] + "/key.pem")
server.socket = context.wrap_socket(server.socket, server_side=True)
server.serve_forever()
