#!/usr/bin/env python3
"""test/local-mosquitto.sh with fake package tools, for each set of libraries that is installed already (R34)."""
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
# Package, the library it holds, and its folder. libdlt is in another folder than the rest.
LIBS = {
    "libmosquitto1": ("libmosquitto.so.1", "usr/lib/x86_64-linux-gnu"),
    "libwebsockets19t64": ("libwebsockets.so.19", "usr/lib/x86_64-linux-gnu"),
    "libcjson1": ("libcjson.so.1", "usr/lib/x86_64-linux-gnu"),
    "libdlt3": ("libdlt.so.3", "lib/other"),
}
FAKES = {
    "apt-cache": """case $1 in
  madison) echo " $2 | 1.0 | http://archive x Packages" ;;
  depends) echo "mosquitto"; echo "  Depends: adduser"; for p in $ALL; do echo "  Depends: $p"; done ;;
esac""",
    "apt-get": """[ "$1" = download ] || exit 9
: >"${2%%=*}.deb" """,
    "dpkg-query": """for last; do :; done
case " $INSTALLED " in *" $last "*) printf 'install ok installed' ;; *) exit 1 ;; esac""",
    "dpkg-deb": """[ "$1" = -x ] || exit 9
p=$(basename "$2" .deb)
if [ "$p" = mosquitto ]; then
  mkdir -p "$3/usr/sbin"
  printf '#!/bin/sh\\necho "ran $*"\\nldd "$0"\\n' >"$3/usr/sbin/mosquitto"
  chmod +x "$3/usr/sbin/mosquitto"
else
  file=$(echo "$FILES" | tr ' ' '\\n' | sed -n "s|^$p=||p")
  mkdir -p "$3/$(dirname "$file")"; : >"$3/$file"
fi""",
    # As the real one: a library is found on LD_LIBRARY_PATH or, when its package is installed, in the system.
    "ldd": """for f in $FILES; do
  p=${f%%=*}; lib=$(basename "${f#*=}"); where=
  case " $INSTALLED " in *" $p "*) where=/usr/lib ;; esac
  old=$IFS; IFS=:
  for d in $LD_LIBRARY_PATH; do [ -n "$d" ] && [ -e "$d/$lib" ] && where=$d; done
  IFS=$old
  if [ -n "$where" ]; then echo "	$lib => $where/$lib (0x1)"; else echo "	$lib => not found"; fi
done""",
}


class LocalMosquitto(unittest.TestCase):
    def check(self, *installed):
        with tempfile.TemporaryDirectory() as tmp:
            tmp = pathlib.Path(tmp)
            (tmp / "test").mkdir()
            (tmp / "fake").mkdir()
            shutil.copy(ROOT / "test/local-mosquitto.sh", tmp / "test")
            for name, text in FAKES.items():
                (tmp / "fake" / name).write_text("#!/bin/sh\n" + text + "\n")
                (tmp / "fake" / name).chmod(0o755)
            env = {**os.environ, "PATH": f"{tmp}/fake:{os.environ['PATH']}", "ALL": " ".join(LIBS),
                   "INSTALLED": " ".join(installed),
                   "FILES": " ".join(f"{p}={folder}/{lib}" for p, (lib, folder) in LIBS.items())}
            env.pop("LD_LIBRARY_PATH", None)
            r = subprocess.run(["bash", str(tmp / "test/local-mosquitto.sh")], capture_output=True, text=True, env=env, timeout=30)
            self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
            # The wrapper that it wrote starts the program with every library found.
            r = subprocess.run([str(tmp / "bin/mosquitto/mosquitto"), "-h"], capture_output=True, text=True, env=env, timeout=30)
            self.assertEqual(r.returncode, 0, r.stdout + r.stderr)
            self.assertIn("ran -h", r.stdout)
            self.assertNotIn("not found", r.stdout)
            self.assertEqual(r.stdout.count("=>"), len(LIBS))

    def test_no_library_installed(self):
        self.check()

    def test_each_library_installed_by_itself(self):
        for p in LIBS:
            with self.subTest(p):
                self.check(p)

    def test_only_one_library_missing(self):
        for p in LIBS:
            with self.subTest(p):
                self.check(*(q for q in LIBS if q != p))

    def test_every_library_installed(self):
        self.check(*LIBS)


if __name__ == "__main__":
    unittest.main()
