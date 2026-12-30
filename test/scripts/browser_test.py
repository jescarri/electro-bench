#!/usr/bin/env python3
"""test/browser/check.sh with a fake jig and a fake node: which token it gives the browser (R32)."""
import json
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
JIG = r"""#!/bin/sh
case "$*" in *"--input -"*) cat >/dev/null ;; esac
case "$1 $2" in
  "hold take") echo '{"observed":{"run":"run-1"}}' ;;
  "board status") echo '{"observed":{"chip":"esp32"}}' ;;
  "bundle upload") echo '{"observed":{"bundle":"b1"}}' ;;
  "board flash") echo '{"observed":{"job":"j1"}}' ;;
  "job wait") echo '{"observed":{"state":"succeeded"}}' ;;
  "serial write") echo '{"observed":{"position":1}}' ;;
  "serial wait") echo '{"observed":{"groups":["192.168.4.1"]}}' ;;
  "run timeline") echo '{"type":"proxy_request"} {"type":"proxy_tunnel"} ws message hello' ;;
  *) echo '{}' ;;
esac
"""


class Browser(unittest.TestCase):
    def check(self, env, saved=None):
        """Runs the check; gives its exit status, its output and the token that node got (None: node never ran)."""
        with tempfile.TemporaryDirectory() as tmp:
            tmp = pathlib.Path(tmp)
            (tmp / "test/browser/node_modules/playwright").mkdir(parents=True)
            shutil.copy(ROOT / "test/browser/check.sh", tmp / "test/browser/check.sh")
            for name, text in (("bin/jig", JIG), ("fake/node", '#!/bin/sh\nprintf %s "$JIG_TOKEN" >"$SEEN"\n')):
                (tmp / name).parent.mkdir()
                (tmp / name).write_text(text)
                (tmp / name).chmod(0o755)
            home = tmp / "home/.config/jig"
            home.mkdir(parents=True)
            if saved:
                (home / "config.json").write_text(json.dumps({"url": "http://pi:8080", "token": saved}))
            seen = tmp / "seen"
            base = {k: v for k, v in os.environ.items() if not k.startswith("JIG_")}
            r = subprocess.run(
                ["bash", str(tmp / "test/browser/check.sh"), "pi"], capture_output=True, text=True, timeout=30,
                env={**base, "HOME": str(tmp / "home"), "SEEN": str(seen), "PATH": f"{tmp}/fake:{base['PATH']}", **env})
            return r.returncode, r.stdout + r.stderr, seen.read_text() if seen.exists() else None

    def test_jig_token_without_a_saved_login(self):
        code, out, token = self.check({"JIG_TOKEN": "from-env"})
        self.assertEqual((code, token), (0, "from-env"), out)

    def test_jig_token_wins_over_the_saved_login(self):
        code, out, token = self.check({"JIG_TOKEN": "from-env"}, saved="from-login")
        self.assertEqual((code, token), (0, "from-env"), out)

    def test_the_saved_login_otherwise(self):
        code, out, token = self.check({}, saved="from-login")
        self.assertEqual((code, token), (0, "from-login"), out)

    def test_no_token_at_all_stops_the_check(self):
        code, out, token = self.check({})
        self.assertNotEqual(code, 0, out)
        self.assertIsNone(token, "the browser ran without a token")


if __name__ == "__main__":
    unittest.main()
