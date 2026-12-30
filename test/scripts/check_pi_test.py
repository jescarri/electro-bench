#!/usr/bin/env python3
"""deploy/check-pi.sh with a Pi that is this machine: the test flags arrive as they were given."""
import json
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
PI_TEST = """#!/usr/bin/env python3
import json, os, sys
json.dump(sys.argv[1:], open(os.environ["SEEN"], "w"))
sys.exit(int(os.environ.get("PI_TEST_EXIT", "0")))
"""
FAKES = {
    # As the real one does, ssh joins its arguments with spaces and gives them to a shell.
    "ssh": '#!/bin/bash\nshift\nexec bash -c "$*"\n',
    "scp": '#!/bin/bash\n[[ $1 == -q ]] && shift\nto=${!#}\ncp "${@:1:$#-1}" "${to#*:}"\n',
    "sudo": '#!/bin/sh\nexec "$@"\n',
    "go": '#!/bin/bash\nwhile [[ $# -gt 0 && $1 != -o ]]; do shift; done\n[[ $# -eq 0 ]] || install -m 755 "$PI_TEST" "$2"\n',
}


class CheckPi(unittest.TestCase):
    def check(self, *flags, **env):
        """Runs the script; gives its exit status, its output, the flags that the tests got, and what it left on the Pi."""
        with tempfile.TemporaryDirectory() as tmp:
            tmp = pathlib.Path(tmp)
            for d in ("deploy", "bin/arm64", "fake", "pi"):
                (tmp / d).mkdir(parents=True)
            shutil.copy(ROOT / "deploy/check-pi.sh", tmp / "deploy")
            for name, text in FAKES.items():
                (tmp / "fake" / name).write_text(text)
                (tmp / "fake" / name).chmod(0o755)
            (tmp / "pi.test").write_text(PI_TEST)
            seen = tmp / "seen"
            r = subprocess.run(
                ["bash", str(tmp / "deploy/check-pi.sh"), "me@pi", *flags], capture_output=True, text=True, timeout=30,
                env={**os.environ, "PATH": f"{tmp}/fake:{os.environ['PATH']}", "TMPDIR": str(tmp / "pi"),
                     "PI_TEST": str(tmp / "pi.test"), "SEEN": str(seen), **env})
            got = json.loads(seen.read_text()) if seen.exists() else None
            return r.returncode, r.stdout + r.stderr, got, list((tmp / "pi").iterdir())

    def flags_arrive(self, *flags):
        code, out, got, left = self.check(*flags)
        self.assertEqual((code, got, left), (0, ["-test.v", "-test.timeout", "20m", *flags], []), out)

    def test_a_filter_with_characters_of_the_shell(self):
        self.flags_arrive("-test.run", "Bluetooth|Serial", "-test.skip", "^Test(A b|C)$")

    def test_a_plain_filter(self):
        self.flags_arrive("-test.run", "Bluetooth")

    def test_no_flags(self):
        self.flags_arrive()

    def test_a_failing_test_fails_the_script(self):
        code, out, _, left = self.check(PI_TEST_EXIT="1")
        self.assertEqual((code, left), (1, []), out)


if __name__ == "__main__":
    unittest.main()
