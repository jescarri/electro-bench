#!/usr/bin/env python3
"""Check the serial log of a soak run (N3) in a run's record: every numbered line of the test firmware's stream must be there,
in order, whole, with a matching CRC-32. Also counts what WiFi, MQTT, Bluetooth and GPIO did meanwhile, from the timeline.

    n3check.py [--gpio] <record.tar.gz>

Prints one JSON object; exit code 0 when no line is missing or damaged, 1 otherwise. With --gpio, the board must also have seen
every change the jig made on a line during the stream, and the jig the board's output changing about five times a second.
"""
import json
import re
import sys
import tarfile
import zlib
from datetime import datetime

LINE = re.compile(rb"^N3 (\d{8}) ([0-9A-Za-z]{48}) ([0-9a-f]{8})$")
DONE = re.compile(rb"^stream done (\d+)$")
GPIO_EDGE = re.compile(rb"^gpio edge (25|26) to [01] after \d+ us$")
ALPHABET = b"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"


def payload(n):
    return bytes(ALPHABET[(n + i * 7) % len(ALPHABET)] for i in range(48))


def main(path, need_gpio):
    serial, timeline = b"", []
    with tarfile.open(path, "r:gz") as tar:
        for m in tar:
            name = m.name.rsplit("/", 1)[-1]
            if name.startswith("serial-") and name.endswith(".log"):
                serial = tar.extractfile(m).read()
            elif name == "timeline.jsonl":
                timeline = tar.extractfile(m).read().splitlines()

    lines = [l.rstrip(b"\r") for l in serial.split(b"\n")]
    first = next((i for i, l in enumerate(lines) if l.startswith(b"N3 ")), None)
    done = None if first is None else next((i for i in range(first, len(lines)) if DONE.match(lines[i])), None)
    report = {"stream_found": first is not None and done is not None}
    if not report["stream_found"]:
        print(json.dumps(report))
        return 1
    sent = int(DONE.match(lines[done]).group(1))
    # Lost bytes always break at least one numbered line, so every loss shows as a missing number. A numbered line that does not
    # check out is damaged. Other lines, such as a log line of the firmware, are listed but are no loss by themselves.
    seen, damaged, other, out_of_order, last = set(), [], [], 0, -1
    for l in lines[first:done]:
        m = LINE.match(l)
        if not m:
            if GPIO_EDGE.match(l):
                continue
            (damaged if l.startswith(b"N3 ") else other).append(l[:100].decode("latin-1"))
            continue
        n = int(m.group(1))
        if m.group(2) != payload(n) or int(m.group(3), 16) != zlib.crc32(m.group(1) + b" " + m.group(2)):
            damaged.append(l[:100].decode("latin-1"))
            continue
        if n <= last:
            out_of_order += 1
        last = n
        seen.add(n)
    good = len(seen & set(range(sent)))
    stream_bytes = sum(len(l) + 1 for l in lines[first:done])

    # What the other features did while the stream ran, between its first line and its end.
    begin_at = end_at = None
    mqtt = ble = gpio_set = gpio_status = gpio_lost = 0
    # The board prints its edges between the numbered lines, so they are in the serial log between the first line and the end.
    gpio_seen = sum(1 for l in lines[first:done] if GPIO_EDGE.match(l))
    for raw in timeline:
        e = json.loads(raw)
        d = e.get("data") or {}
        if e["type"] == "line" and e["source"] == "serial":
            text = d.get("text", "")
            if begin_at is None and text.startswith("N3 00000000 "):
                begin_at = e["at"]
            elif text.startswith("stream done"):
                end_at = e["at"]
        elif begin_at and not end_at:
            if e["source"] == "mqtt" and e["type"] == "message" and d.get("topic") == "testfw/stream":
                mqtt += 1
            elif e["source"] == "ble" and e["type"] == "notification":
                ble += 1
            elif e["source"] == "gpio" and e["type"] == "set":
                gpio_set += 1
            elif e["source"] == "gpio" and e["type"] == "edge" and d.get("line") == "status":
                gpio_status += 1
            elif e["source"] == "gpio" and e["type"] in ("edges_lost", "edges_skipped"):
                gpio_lost += d.get("count", 1)

    # The firmware switches IO27 every 200 ms, or a little later when a line is being sent. One in ten may be missing for that.
    expected = 0
    if begin_at and end_at:
        expected = round((datetime.fromisoformat(end_at) - datetime.fromisoformat(begin_at)).total_seconds() * 5)

    report.update(
        lines_sent=sent,
        lines_good=good,
        lines_missing=sent - good,
        lines_damaged=len(damaged),
        out_of_order=out_of_order,
        first_damaged=damaged[:5],
        other_lines=len(other),
        first_other=other[:5],
        stream_bytes=stream_bytes,
        stream_started=begin_at,
        stream_ended=end_at,
        mqtt_messages_meanwhile=mqtt,
        ble_notifications_meanwhile=ble,
        gpio_changes_by_the_jig=gpio_set,
        gpio_changes_the_board_saw=gpio_seen,
        gpio_edges_of_the_board=gpio_status,
        gpio_edges_expected_of_the_board=expected,
        gpio_edges_lost_by_the_jig=gpio_lost,
    )
    print(json.dumps(report, indent=1))
    whole = good == sent and not damaged and out_of_order == 0
    gpio_ok = gpio_set > 0 and gpio_seen == gpio_set and gpio_status > 0 and gpio_status >= 0.9 * expected and gpio_lost == 0
    return 0 if whole and (gpio_ok or not need_gpio) else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[-1], "--gpio" in sys.argv[1:-1]))
