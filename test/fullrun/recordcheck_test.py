#!/usr/bin/env python3
"""Tests of recordcheck.py: a complete record passes, and a record that lacks any one action fails and names it."""
import copy
import io
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
FW, IDF, INO = "f" * 64, "1" * 64, "a" * 64


def op(name, observed=None, given=None, error=None):
    """An operation with its result, as the jig writes them on the timeline."""
    result = {"operation": name, "ok": error is None}
    if error:
        result["error"] = {"code": error, "reason": "because", "retryable": error == "ble_connect_failed"}
    else:
        result["observed"] = observed or {}
    return [("core", "operation", {"operation": name, "input": given or {}}), ("core", "result", result)]


def line(text, position=0):
    return [("serial", "line", {"text": text, "position": position})]


def flash(bundle, position, boot, state="succeeded"):
    """A flash whose firmware boots with this line. The first byte the board's serial line sends after a boot is often a NUL."""
    result = {"bundle": bundle, "position": position}
    return [("core", "job_ended", {"operation": "board.flash", "state": state, "result": result})] + line("\0" + boot, position + 9)


# The timeline of a complete full run, in named parts: a test takes one out and expects the action's name.
PARTS = {
    "upload": op("bundle.upload", {"bundle": FW}),
    "flash": flash(FW, 0, "testfw ready"),
    "reset": op("board.reset", {"mode": "firmware", "position": 100}),
    "boot-log": line("ets Jun  8 2016 00:22:57", 100) + line("rst:0x1 (POWERON_RESET)", 128) + line("testfw ready", 900),
    "gpio-button": op("gpio.press", {"line": "button"}) + line("gpio edge 25 to 0 after 9 us") + line("gpio edge 25 to 1 after 100281 us"),
    "gpio-sensor": op("gpio.sequence") + line("gpio edge 26 to 1 after 9 us") + line("gpio edge 26 to 0 after 50201 us"),
    "gpio-output": [("gpio", "edge", {"line": "status", "state": "active"})]
    + op("gpio.wait", {"seen": True, "edge": {"line": "status"}})
    + op("gpio.set", error="line_is_input"),
    "access-point": [("wifi", "access_point_started", {}), ("wifi", "address", {"ip": "192.168.50.130"})]
    + line("wifi joined 192.168.50.130 gateway 192.168.50.1")
    + op("ble.scan", error="radio_in_use"),
    "no-internet": line("dns example.com failed") + line("tcp-try 1.1.1.1 80 failed after 1505 ms"),
    "internet": op("wifi.internet", {"internet": True})
    + line("dns example.com 172.66.147.243")
    + line("tcp-try 1.1.1.1 80 connected after 18 ms")
    + op("wifi.internet", {"internet": False}),
    "mqtt-from-board": [("mqtt", "message", {"topic": "testfw/state", "payload": "before"})],
    "mqtt-to-board": line("mqtt message testfw/cmd text before-cmd"),
    "mqtt-broker-restart": [
        ("mqtt", "started", {}),
        ("mqtt", "client_connected", {"user": "board"}),
        ("mqtt", "stopped", {}),
        ("mqtt", "started", {}),
        ("mqtt", "client_connected", {"user": "board"}),
        ("mqtt", "message", {"topic": "testfw/state", "payload": "after"}),
    ]
    + line("mqtt message testfw/cmd text after-cmd"),
    "client-mode": [("wifi", "joined_network", {"address": "192.168.4.2"})],
    "http": op("wifi.http", {"status": 200}, {"url": "http://192.168.4.1/"}) + op("wifi.http", {"status": 303}) + line("web setting blue"),
    "web-proxy": [("wifi", "proxy_request", {"status": 200})],
    "ble-jig-as-device": [
        ("ble", "connected", {"role": "device"}),
        ("ble", "read", {}),
        ("ble", "write", {}),
        ("ble", "notified", {"sent": True}),
    ]
    + line("ble read 2a37 hex 0048")
    + line("ble notify 2a37 hex 0070")
    + op("wifi.scan", error="radio_in_use"),
    "ble-jig-as-client": op("ble.connect", {"services": []})
    + op("ble.read", {"value": "counter 1"})
    + op("ble.write", {"bytes": 2})
    + line("ble server write hex 0102")
    + op("ble.wait", {"received": True}),
    "sample-esp-idf": flash(IDF, 2000, "fullrun idf sample up"),
    "sample-arduino": flash(INO, 3000, "fullrun arduino sample up"),
    "run-end": [("core", "run_end", {"reason": "released"})],
}


def check(parts, *args):
    """Runs recordcheck.py on a record with these parts; returns its exit code and its report."""
    run = {"run": "r", "bundles": [FW, IDF, INO]}
    events = [e for part in parts.values() for e in part]
    timeline = "".join(
        json.dumps({"seq": i + 1, "at": "2026-12-23T00:00:00Z", "source": s, "type": t, "data": d}) + "\n" for i, (s, t, d) in enumerate(events)
    )
    with tempfile.TemporaryDirectory() as folder:
        path = os.path.join(folder, "record.tar.gz")
        with tarfile.open(path, "w:gz") as tar:
            for name, text in (("r/run.json", json.dumps(run)), ("r/timeline.jsonl", timeline)):
                info = tarfile.TarInfo(name)
                info.size = len(text.encode())
                tar.addfile(info, io.BytesIO(text.encode()))
        done = subprocess.run([sys.executable, os.path.join(HERE, "recordcheck.py"), path, *args], capture_output=True, text=True)
    return done.returncode, json.loads(done.stdout) if done.stdout else done.stderr


class RecordCheck(unittest.TestCase):
    def test_a_complete_record_passes(self):
        code, report = check(PARTS)
        self.assertEqual((code, report["missing"], report["errors"], report["skipped"]), (0, [], [], []), report)
        self.assertEqual(set(report["shown"]), set(PARTS))

    def test_each_missing_action_is_named(self):
        for name in PARTS:
            with self.subTest(name):
                parts = {k: v for k, v in PARTS.items() if k != name}
                code, report = check(parts)
                self.assertEqual(code, 1, report)
                self.assertIn(name, report["missing"])

    def test_the_boards_own_line_is_needed(self):
        for name, start in (
            ("access-point", "wifi joined"),
            ("internet", "tcp-try"),
            ("http", "web setting"),
            ("mqtt-broker-restart", "mqtt message"),
            ("ble-jig-as-device", "ble read"),
        ):
            with self.subTest(name):
                part = [e for e in PARTS[name] if not (e[1] == "line" and e[2]["text"].startswith(start))]
                code, report = check({**PARTS, name: part})
                self.assertEqual((code, report["missing"]), (1, [name]))

    def test_a_failed_flash_is_no_flash(self):
        code, report = check({**PARTS, "sample-arduino": flash(INO, 3000, "fullrun arduino sample up", "failed")})
        self.assertEqual((code, report["missing"]), (1, ["sample-arduino"]))

    def test_a_sample_that_boots_from_an_earlier_flash_does_not_count(self):
        code, report = check({**PARTS, "sample-arduino": flash(IDF, 3000, "fullrun arduino sample up")})
        self.assertEqual((code, report["missing"]), (1, ["sample-arduino"]))

    def test_a_boot_before_the_first_flash_does_not_disturb(self):
        code, report = check({"old": line("fullrun arduino sample up", -9) + line("testfw ready", -5), **PARTS})
        self.assertEqual(code, 0, report)

    def test_what_went_wrong_beside_the_actions_fails_the_run(self):
        start = [("core", "run_start", {"holder": "dev (fullrun b)"})]
        for wrong, text in (
            ([("core", "job_ended", {"operation": "board.flash", "state": "failed"})], "board.flash"),
            ([("core", "refused", {"operation": "gpio.set", "client": "dev", "code": "bad_input"})], "gpio.set"),
            ([("core", "safe_state", {"driver": "wifi", "safe": False, "why": "run_end"})], "wifi"),
        ):
            with self.subTest(text):
                code, report = check({"start": start, **PARTS, "wrong": wrong})
                self.assertEqual(code, 1, report)
                self.assertIn(text, report["errors"][0])

    def test_another_clients_mistake_is_not_the_runs(self):
        start = [("core", "run_start", {"holder": "dev (fullrun b)"})]
        # The two events after run_start have the numbers 2 and 3.
        for client, want in (("other", 0), ("dev", 1)):
            theirs = [
                ("core", "operation", {"operation": "gpio.read", "client": client}),
                ("core", "result", {"operation": "gpio.read", "operation_seq": 2, "ok": False, "error": {"code": "unknown_line"}}),
            ]
            code, report = check({"start": start, "theirs": theirs, **PARTS})
            self.assertEqual(code, want, report)

    def test_a_boot_log_without_its_first_line_does_not_count(self):
        code, report = check({**PARTS, "boot-log": PARTS["boot-log"][1:]})
        self.assertEqual((code, report["missing"]), (1, ["boot-log"]))

    def test_a_jig_error_that_was_retried_does_not_pass(self):
        parts = copy.deepcopy(PARTS)
        parts["ble-jig-as-client"] = op("ble.connect", error="ble_connect_failed") + parts["ble-jig-as-client"]
        code, report = check(parts)
        self.assertEqual((code, report["missing"]), (1, []))
        self.assertIn("ble_connect_failed", report["errors"][0])

    def test_links_that_dropped_while_connecting_are_shown(self):
        drops = [("ble", "link_dropped", {"attempt": n, "reason": "Failed: le-connection-abort-by-local"}) for n in (1, 2)]
        code, report = check({"drops": drops, **PARTS})
        self.assertEqual((code, report["ble_links_dropped_connecting"]), (0, 2))

    def test_parts_a_board_does_not_have_are_skipped_and_listed(self):
        parts = {k: v for k, v in PARTS.items() if not k.startswith(("gpio", "ble", "sample"))}
        code, report = check(parts, "--without", "gpio,ble,samples")
        self.assertEqual((code, report["missing"], report["skipped"]), (0, [], ["gpio", "ble", "samples"]))


if __name__ == "__main__":
    unittest.main()
