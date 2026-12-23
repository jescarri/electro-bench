#!/usr/bin/env python3
"""Tests of n3check.py: a whole stream passes, a lost or damaged line fails, and --gpio needs every change seen on both sides."""
import io
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zlib

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
from n3check import payload  # noqa: E402


def numbered(n):
    text = b"%08d " % n + payload(n)
    return (b"N3 " + text + b" %08x" % zlib.crc32(text)).decode()


def event(source, type_, **data):
    return {"at": "2026-12-23T00:00:00Z", "source": source, "type": type_, "data": data}


SERIAL = [numbered(0), "gpio edge 25 to 0 after 9 us", numbered(1), "gpio edge 26 to 1 after 99 us", numbered(2), "stream done 3"]
TIMELINE = [
    event("serial", "line", text=numbered(0)),
    event("gpio", "set", line="button"),
    event("gpio", "set", line="sensor"),
    event("gpio", "edge", line="status"),
    event("serial", "line", text="stream done 3"),
]


def check(serial, timeline, *args):
    """Runs n3check.py on a record with this serial log and timeline; returns its exit code."""
    files = {"r/serial-b.log": "\r\n".join(serial) + "\r\n", "r/timeline.jsonl": "".join(json.dumps(e) + "\n" for e in timeline)}
    with tempfile.TemporaryDirectory() as folder:
        path = os.path.join(folder, "record.tar.gz")
        with tarfile.open(path, "w:gz") as tar:
            for name, text in files.items():
                info = tarfile.TarInfo(name)
                info.size = len(text)
                tar.addfile(info, io.BytesIO(text.encode()))
        return subprocess.run([sys.executable, os.path.join(HERE, "n3check.py"), *args, path], capture_output=True).returncode


class N3Check(unittest.TestCase):
    def test_a_whole_stream_passes(self):
        self.assertEqual(check(SERIAL, TIMELINE), 0)
        self.assertEqual(check(SERIAL, TIMELINE, "--gpio"), 0)

    def test_a_lost_or_damaged_line_fails(self):
        self.assertEqual(check([l for l in SERIAL if l != numbered(1)], TIMELINE), 1)
        self.assertEqual(check([l.replace(numbered(1), numbered(1)[:-1] + "x") for l in SERIAL], TIMELINE), 1)

    def test_gpio_needs_every_change_seen_by_the_board(self):
        serial = [l for l in SERIAL if not l.startswith("gpio edge 26")]
        self.assertEqual(check(serial, TIMELINE, "--gpio"), 1)
        self.assertEqual(check(serial, TIMELINE), 0)

    def test_gpio_needs_the_boards_own_edges(self):
        self.assertEqual(check(SERIAL, [e for e in TIMELINE if e["type"] != "edge"], "--gpio"), 1)

    def test_gpio_needs_most_of_the_boards_switches(self):
        late = [dict(e, at="2026-12-23T00:00:10Z") if e["data"].get("text") == "stream done 3" else e for e in TIMELINE]
        self.assertEqual(check(SERIAL, late, "--gpio"), 1)
        self.assertEqual(check(SERIAL, late), 0)

    def test_gpio_fails_when_the_jig_lost_edges(self):
        lost = TIMELINE[:-1] + [event("gpio", "edges_lost", line="status", count=4)] + TIMELINE[-1:]
        self.assertEqual(check(SERIAL, lost, "--gpio"), 1)

    def test_gpio_needs_activity(self):
        serial = [l for l in SERIAL if not l.startswith("gpio")]
        self.assertEqual(check(serial, [e for e in TIMELINE if e["type"] != "set"], "--gpio"), 1)


if __name__ == "__main__":
    unittest.main()
