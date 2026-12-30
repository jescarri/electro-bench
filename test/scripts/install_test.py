#!/usr/bin/env python3
"""deploy/install.sh as a whole, against a "Pi" that is a temporary folder with fake programs (R28 to R31).

pi-setup.sh and net-rollback.sh put JIG_ROOT in front of every system path. Anything they need that is not faked here
is a harmless tool such as cmp or install.
"""
import os
import pathlib
import re
import shutil
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
OURS = "#!/bin/sh\nexit 101\n"
PACKAGES = "hostapd mosquitto dnsmasq-base wpasupplicant iw rfkill nftables iproute2".split()
JIGD_PID, BROKER_PID, OTHER_PID = 100, 101, 200

# $S is the folder with the fake Pi's state; every call is logged there.
FAKES = {
    "ssh": """while [ $# -gt 0 ]; do case $1 in -o) shift 2 ;; -*) shift ;; *) break ;; esac; done
shift
case "$*" in *confirm) [ ! -e "$S/no-new-connection" ] || exit 255
  [ ! -e "$S/undone-before-confirm" ] || "$JIG_ROOT/opt/jig/net-rollback.sh" restore ;; esac
status=0; sh -c "$*" || status=$?
case "$*" in *pi-setup.sh*) [ ! -e "$S/connection-breaks" ] || exit 255 ;; esac
exit $status""",
    "scp": """for last; do :; done
to=${last#*:}
case $to in "$TMPDIR"/*) ;; *) echo "scp outside the test folder: $to" >&2; exit 9 ;; esac
for f; do case $f in -q|"$last") ;; *) cp "$f" "$to" ;; esac; done""",
    "sudo": """case $1 in /opt/jig/*) p=$JIG_ROOT$1; shift; exec "$p" "$@" ;; esac
if [ "$1" = rm ]; then case $3 in "$TMPDIR"/*) ;; *) echo "rm outside the test folder: $3" >&2; exit 9 ;; esac; fi
exec "$@" """,
    "dpkg-query": """for last; do :; done
grep -qx "$last" "$S/installed" && printf installed""",
    "apt-get": """[ "$1" = install ] || exit 0
cat "$JIG_ROOT/usr/sbin/policy-rc.d" >"$S/policy-during-apt" 2>/dev/null
if [ -e "$S/apt-fails" ]; then echo "E: apt failed" >&2; exit 100; fi
shift; for p; do case $p in -*) ;; *) echo "$p" >>"$S/installed" ;; esac; done""",
    "systemctl": """name=; for a; do case $a in -*) ;; *) [ "$a" = "$1" ] || name=$a ;; esac; done
case $1 in
  is-enabled) cat "$S/enabled-$name" 2>/dev/null || { echo disabled; exit 1; } ;;
  is-active) [ -e "$S/active-$name" ] ;;
  mask) echo masked >"$S/enabled-$name" ;;
  enable) echo enabled >"$S/enabled-$name" ;;
  stop) rm -f "$S/active-$name"
    [ "$name" != mosquitto.service ] || sed -i '/debian-mosquitto/d' "$S/listeners" ;;
  restart) : >"$S/active-$name"
    echo x >>"$S/restarts"
    n=$(wc -l <"$S/restarts")
    ports=$(sed -n "${n}p" "$S/ports-after-restart")
    sed -i '/pid=100,/d' "$S/listeners"
    for p in $ports; do echo "LISTEN 0 4096 192.168.2.97:$p 0.0.0.0:* users:((\\"jigd\\",pid=100,fd=9))" >>"$S/listeners"; done ;;
esac""",
    "systemd-run": """[ ! -e "$S/no-countdown" ] || { echo "systemd-run failed" >&2; exit 1; }
: >"$S/active-jig-net-rollback.timer" """,
    "nmcli": """case "$*" in
  "radio wifi") cat "$S/radio" ;;
  "radio wifi on") echo enabled >"$S/radio" ;;
  "general reload conf") [ ! -e "$S/reload-fails" ] || { echo "nmcli failed" >&2; exit 1; } ;;
esac""",
    "iw": """case "$*" in "reg get") cat "$S/country" ;; "reg set CA") echo "country CA: DFS-FCC" >"$S/country" ;; esac""",
    "rfkill": """case $1 in unblock) echo unblocked >"$S/rfkill-$2" ;; *) for last; do :; done; cat "$S/rfkill-$last" ;; esac""",
    # Only the forms that the scripts use: every listener, or one port.
    "ss": """case "$*" in
  *sport*) p=$(echo "$*" | sed 's/.*:\\([0-9]*\\).*/\\1/'); grep -E "^LISTEN +[0-9]+ +[0-9]+ [^ ]*:$p " "$S/listeners" || true ;;
  -ltnpH) cat "$S/listeners" ;;
  *) echo "the fake ss does not know: $*" >&2; exit 9 ;;
esac""",
    "ps": """[ "$1 $2 $3" = "-o unit= -p" ] || { echo "the fake ps does not know: $*" >&2; exit 9; }
case $4 in 100|101) echo jigd.service ;; 200) echo other.service ;; *) exit 1 ;; esac""",
    "journalctl": "echo 'the log of jigd'",
    "hostname": "echo '192.168.2.97 fe80::1'",
    "sleep": "",
}
JIGD = """#!/bin/sh
case "$1 $2" in
  "token list") cat "$S/tokens" 2>/dev/null ;;
  "token create") echo "$3" >>"$S/tokens"; echo secret-token ;;
  *) exit 9 ;;
esac
"""


def listener(port, name, pid, address="0.0.0.0"):
    return f'LISTEN 0 4096 {address}:{port} 0.0.0.0:* users:(("{name}",pid={pid},fd=7))\n'


class Install(unittest.TestCase):
    def setUp(self):
        self.assertNotEqual(os.geteuid(), 0, "do not run this test as root: a mistake could change this machine")
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.tmp = pathlib.Path(tmp.name)
        self.pi, self.s = self.tmp / "pi", self.tmp / "state"
        for d in ("usr/sbin", "etc/modprobe.d", "etc/systemd/system", "etc/NetworkManager/conf.d",
                  "run/systemd/system", "var/lib", "opt/jig/esptool-5.7.0"):
            (self.pi / d).mkdir(parents=True)
        for d in (self.s, self.tmp / "tmp", self.tmp / "fake", self.tmp / "repo/bin/arm64"):
            d.mkdir(parents=True)
        self.program(self.pi / "opt/jig/esptool-5.7.0/esptool", "#!/bin/sh\n")
        shutil.copytree(ROOT / "deploy", self.tmp / "repo/deploy")
        self.program(self.tmp / "repo/bin/arm64/jigd", JIGD)
        for name, text in FAKES.items():
            self.program(self.tmp / "fake" / name, f'#!/bin/sh\necho "{name} $*" >>"$S/log"\n{text}\n')
        self.state("installed", "iw\nrfkill\niproute2\n")
        self.state("radio", "disabled\n")
        self.state("country", "country 00: DFS-UNSET\n")
        self.state("rfkill-wlan", "blocked\n")
        self.state("rfkill-bluetooth", "unblocked\n")
        self.state("listeners", listener(22, "sshd", 7))
        self.state("ports-after-restart", "8080 8081\n" * 5)
        self.policy = self.pi / "usr/sbin/policy-rc.d"
        self.nm = self.pi / "etc/NetworkManager/conf.d/90-jig.conf"

    def program(self, path, text):
        path.write_text(text)
        path.chmod(0o755)

    def state(self, name, text=""):
        (self.s / name).write_text(text)

    def add_listener(self, *args, **kw):
        with open(self.s / "listeners", "a") as f:
            f.write(listener(*args, **kw))

    def log(self):
        return (self.s / "log").read_text()

    def install(self, **env):
        r = subprocess.run(
            ["bash", str(self.tmp / "repo/deploy/install.sh"), "me@pi"], capture_output=True, text=True, timeout=60,
            env={"PATH": f"{self.tmp}/fake:{os.environ['PATH']}", "HOME": str(self.tmp), "S": str(self.s),
                 "TMPDIR": str(self.tmp / "tmp"), "JIG_ROOT": str(self.pi), **env})
        self.out = r.stdout + r.stderr
        self.assertNotRegex(self.out, "does not know|outside the test folder")
        return r.returncode

    def installs(self):
        self.assertEqual(self.install(), 0, self.out)

    def fails(self, *texts):
        self.assertNotEqual(self.install(), 0, self.out)
        for t in texts:
            self.assertIn(t, self.out)

    # --- the test itself, and what works already

    def test_every_system_path_has_the_prefix(self):
        for name in ("pi-setup.sh", "net-rollback.sh"):
            for n, line in enumerate((ROOT / "deploy" / name).read_text().splitlines(), 1):
                if not line.lstrip().startswith("#"):
                    self.assertNotRegex(line, r"(?<!\$root)(?<![\w}])/(usr/s?bin|opt|etc|run|var)/", f"{name}:{n}")

    def test_a_full_install_uses_every_fake_and_a_second_one_changes_nothing(self):
        self.installs()
        self.assertIn("token: secret-token", self.out)
        self.assertIn("changed: network configuration confirmed", self.out)
        self.assertIn("the jig runs on http://pi:8080", self.out)
        self.assertNotIn("rollback-armed", self.out)
        self.assertFalse((self.s / "active-jig-net-rollback.timer").exists())
        self.assertFalse(self.policy.exists())
        used = {line.split(" ")[0] for line in self.log().splitlines()}
        self.assertEqual(set(FAKES) - used - {"journalctl", "sleep"}, set())  # those two only when something is wrong
        self.installs()
        self.assertIn("nothing changed", self.out)
        self.assertNotIn("changed:", self.out)

    # --- R28

    def test_apt_fails_and_leaves_no_policy(self):
        self.state("apt-fails")
        self.fails("E: apt failed")
        self.assertEqual((self.s / "policy-during-apt").read_text(), OURS)
        self.assertFalse(self.policy.exists())

    def test_a_policy_left_by_an_earlier_failure_is_removed(self):
        for missing in (True, False):
            with self.subTest(packages_missing=missing):
                self.policy.write_text(OURS)
                if not missing:
                    self.state("installed", "\n".join(PACKAGES) + "\n")
                self.installs()
                self.assertFalse(self.policy.exists())

    def test_the_policy_of_someone_else_stays(self):
        for fails in (True, False):
            with self.subTest(apt_fails=fails):
                self.policy.write_text("#!/bin/sh\nexit 101\n# mine\n")
                (self.s / "apt-fails").unlink(missing_ok=True)
                if fails:
                    self.state("apt-fails")
                self.assertEqual(self.install() != 0, fails, self.out)
                self.assertEqual(self.policy.read_text(), "#!/bin/sh\nexit 101\n# mine\n")

    # --- R29

    def test_a_failed_install_shows_the_steps_it_had_done(self):
        self.state("ports-after-restart", "\n" * 5)  # jigd never listens
        self.fails("changed: installed hostapd mosquitto", "changed: masked mosquitto.service", "changed: started jigd",
                   "the Pi undoes its network change within 90 seconds")
        self.assertNotIn("confirm", self.log())
        self.assertNotIn("the jig runs on", self.out)
        self.assertNotIn("rollback-armed", self.out)
        self.assertTrue((self.s / "active-jig-net-rollback.timer").exists())

    def test_a_failure_right_after_the_rollback_was_started(self):
        self.state("reload-fails")
        self.fails("changed: installed hostapd mosquitto", "the Pi undoes its network change within 90 seconds")
        self.assertNotIn("confirm", self.log())

    def test_a_failure_before_the_network_change_does_not_mention_it(self):
        self.state("apt-fails")
        self.fails()
        self.assertNotIn("network", self.out)

    def test_a_connection_that_breaks_may_undo_the_change(self):
        self.nm.write_text("x\n")
        self.state("connection-breaks")
        self.fails("changed: installed hostapd mosquitto", "the Pi undoes its network change within 90 seconds")
        (self.s / "active-jig-net-rollback.timer").unlink()
        self.fails("the Pi may undo its network change within 90 seconds")  # nothing was seen of a change this time
        self.assertNotIn("confirm", self.log())

    def test_an_install_during_the_countdown_keeps_the_change(self):
        self.state("reload-fails")
        self.fails("undoes its network change")
        (self.s / "reload-fails").unlink()
        self.installs()  # again at once, before the 90 seconds are over
        self.assertIn("network configuration confirmed", self.out)
        self.assertFalse((self.s / "active-jig-net-rollback.timer").exists())
        self.assertIn("wlan0", self.nm.read_text())

    def test_an_install_during_the_countdown_starts_it_again(self):
        self.nm.write_text("before\n")
        self.state("reload-fails")
        self.fails("undoes its network change")
        (self.s / "reload-fails").unlink()
        self.state("no-new-connection")
        self.fails("no new SSH connection")
        self.assertEqual(self.log().count("\nsystemd-run "), 2)  # 90 seconds from the second install on
        saved = self.pi / "var/lib/jig-install/90-jig.conf.before"
        self.assertEqual(saved.read_text(), "before\n")  # what is restored is still from before the first

    def test_a_countdown_that_cannot_start_again_undoes_the_change(self):
        self.nm.write_text("before\n")
        self.state("reload-fails")
        self.fails("undoes its network change")
        (self.s / "reload-fails").unlink()
        self.state("no-countdown")
        self.fails("systemd-run failed", "install: failed")
        self.assertEqual(self.nm.read_text(), "before\n")
        self.assertNotIn("the jig runs on", self.out)

    def test_a_change_that_was_undone_is_not_confirmed(self):
        self.state("undone-before-confirm")
        self.fails("undone")
        self.assertNotIn("network configuration confirmed", self.out)
        self.assertNotIn("the jig runs on", self.out)

    # --- R30

    def test_a_port_held_by_another_program(self):
        before = (self.s / "listeners").read_text()
        for port in (8080, 8081, 1883, 18830):
            for address in ("0.0.0.0", "127.0.0.1", "[::]"):
                with self.subTest(port=port, address=address):
                    self.state("listeners", before)
                    self.add_listener(port, "squatter", OTHER_PID, address)
                    self.fails("squatter", str(port))
                    self.assertFalse(self.nm.exists(), "the network was changed first")
                    self.assertNotIn("the jig runs on", self.out)

    def test_another_program_with_the_name_of_ours(self):
        self.add_listener(8080, "jigd", OTHER_PID)
        self.fails("jigd", "8080")
        self.assertFalse(self.nm.exists())

    def test_the_brokers_of_the_jig_and_of_debian(self):
        self.installs()
        self.add_listener(1883, "mosquitto", BROKER_PID)
        self.add_listener(18830, "mosquitto", BROKER_PID, "127.0.0.1")
        self.installs()
        self.assertIn("nothing changed", self.out)

    def test_debians_broker_is_stopped_before_the_ports_are_checked(self):
        with open(self.s / "listeners", "a") as f:
            f.write(listener(1883, "mosquitto", OTHER_PID).strip() + " debian-mosquitto\n")
        self.installs()

    def test_a_port_that_only_resembles_ours(self):
        self.add_listener(18080, "squatter", OTHER_PID)
        self.add_listener(80, "squatter", OTHER_PID)
        self.installs()

    def test_a_jigd_that_did_not_get_8081_is_restarted_once(self):
        self.installs()
        self.state("listeners", listener(8080, "jigd", JIGD_PID))
        self.state("restarts", "")
        self.installs()
        self.assertEqual((self.s / "restarts").read_text().count("x"), 1)
        self.assertIn("restarted jigd", self.out)

    def test_a_jigd_that_never_listens_on_8081(self):
        self.state("ports-after-restart", "8080\n" * 5)
        self.fails("jigd does not listen on port 8081", "the log of jigd")
        self.assertEqual((self.s / "restarts").read_text().count("x"), 2)

    # --- R31

    def test_the_document_lists_every_package(self):
        setup = (ROOT / "deploy/pi-setup.sh").read_text()
        packages = re.search(r"^for p in (hostapd .*); do$", setup, re.M).group(1).split()
        self.assertEqual(sorted(packages), sorted(PACKAGES))  # the fake Pi knows the same ones
        pi = (ROOT / "docs/installed-software.md").read_text().split("## Raspberry Pi")[1]
        rows = re.findall(r"^\| ([^|]+?) \| ([^|]*?) \|", pi, re.M)
        listed = {name.strip(): version for names, version in rows for name in names.split(",")}
        for p in packages:
            self.assertTrue(listed.get(p), f"docs/installed-software.md has no row with a version for {p}")


if __name__ == "__main__":
    unittest.main()
