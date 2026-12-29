#!/usr/bin/env python3
"""Check a full run's record: it must show every action of the intent, as the jig and the board saw it, and no jig error.

    recordcheck.py <record.tar.gz> [--without gpio,ble,samples]

--without names what the board or its wiring does not have; it is listed as skipped. Prints one JSON object; exit code 0 when
every action is there and no operation failed, 1 otherwise. Refusals that the full run asks for on purpose are no errors.
"""
import argparse
import json
import re
import sys
import tarfile

ASKED_FOR = {("ble.scan", "radio_in_use"), ("wifi.scan", "radio_in_use"), ("gpio.set", "line_is_input")}


# The line each firmware prints when it starts, in the order in which the full run flashes them.
BOOTS = [r"testfw ready", r"fullrun idf sample up", r"fullrun arduino sample up"]


class Record:
    def __init__(self, path):
        self.run, self.events = {}, []
        with tarfile.open(path, "r:gz") as tar:
            for m in tar:
                name = m.name.rsplit("/", 1)[-1]
                if name == "run.json":
                    self.run = json.load(tar.extractfile(m))
                elif name == "timeline.jsonl":
                    self.events = [json.loads(l) for l in tar.extractfile(m).read().splitlines()]

    def all(self, source, type_, **want):
        """The data of the events of this kind, whose fields have these values."""
        found = (e.get("data") or {} for e in self.events if e["source"] == source and e["type"] == type_)
        return [d for d in found if all(d.get(k) == v for k, v in want.items())]

    def observed(self, operation, **want):
        """What the successful calls of an operation observed."""
        found = (d.get("observed") or {} for d in self.all("core", "result", operation=operation, ok=True))
        return [o for o in found if all(o.get(k) == v for k, v in want.items())]

    def said(self, pattern):
        """The first line the board printed that matches from its start, or None."""
        # A board's serial line often sends a NUL when it starts, before the first text of the firmware.
        return next((d for d in self.all("serial", "line") if re.match(pattern, d["text"].lstrip("\0"))), None)

    def bundles_of(self, boot):
        """The bundles after whose flash, and before the next one, the board printed this line."""
        flashes = [d["result"] for d in self.all("core", "job_ended", operation="board.flash", state="succeeded")]
        ends = [f["position"] for f in flashes[1:]] + [float("inf")]
        lines = [d["position"] for d in self.all("serial", "line") if re.match(boot, d["text"].lstrip("\0"))]
        found = {f["bundle"] for f, end in zip(flashes, ends) if any(f["position"] <= at < end for at in lines)}
        return found & set(self.run.get("bundles") or [])

    def flashed(self, boot):
        """Whether this firmware was flashed and booted: its boot line follows a flash of a bundle that no earlier firmware had."""
        earlier = set().union(*(self.bundles_of(b) for b in BOOTS[: BOOTS.index(boot)]))
        return bool(self.bundles_of(boot) - earlier)

    def broker_restarted(self):
        """The broker was started again, and then the board connected and messages went both ways."""
        starts = [i for i, e in enumerate(self.events) if e["source"] == "mqtt" and e["type"] == "started"]
        if len(starts) < 2:
            return False
        later = Record.__new__(Record)
        later.run, later.events = self.run, self.events[starts[-1] :]
        return (
            later.all("mqtt", "client_connected", user="board")
            and later.all("mqtt", "message", topic="testfw/state")
            and later.said(r"mqtt message testfw/cmd ")
        )

    def errors(self):
        """What failed or was refused in this run, except what the full run asks for. Another client's mistakes are not the run's."""
        holder = next((d.get("holder", "") for d in self.all("core", "run_start")), "").split(" (")[0]
        clients = {e.get("seq"): (e.get("data") or {}).get("client") for e in self.events if e["type"] == "operation"}
        found = []
        for d in self.all("core", "result", ok=False):
            error = d.get("error") or {}
            ours = clients.get(d.get("operation_seq"), holder) == holder
            if ours and (d["operation"], error.get("code")) not in ASKED_FOR:
                found.append(f"{d['operation']}: {error.get('code')}: {error.get('reason')}")
        found += [f"{d['operation']}: refused: {d.get('code')}" for d in self.all("core", "refused", client=holder)]
        found += [f"{d['operation']}: the job ended {d['state']}" for d in self.all("core", "job_ended") if d["state"] != "succeeded"]
        found += [f"{d['driver']}: not in its safe state at {d.get('why')}" for d in self.all("core", "safe_state", safe=False)]
        return found

    def booted(self):
        """After a reset, the log holds the boot ROM's first line, its reset reason and the firmware's own start."""
        lines = self.all("serial", "line")
        for reset in self.observed("board.reset", mode="firmware"):
            after = [d["text"] for d in lines if d["position"] >= reset["position"]]
            if (
                any(re.search(r"ets [A-Z][a-z]{2} +\d", t) for t in after[:3])
                and any(re.search(r"rst:|rst cause:", t) for t in after[:4])
                and any("testfw ready" in t for t in after)
            ):
                return True
        return False


# What proves each action. Where the board can see the action, its own line counts too, not only what the jig says it did.
ACTIONS = {
    "upload": lambda r: r.observed("bundle.upload"),
    "flash": lambda r: r.flashed(BOOTS[0]),
    "reset": lambda r: r.observed("board.reset", mode="firmware"),
    "boot-log": Record.booted,
    "gpio-button": lambda r: r.observed("gpio.press") and r.said(r"gpio edge 25 to 0 ") and r.said(r"gpio edge 25 to 1 "),
    "gpio-sensor": lambda r: r.observed("gpio.sequence") and r.said(r"gpio edge 26 to 1 ") and r.said(r"gpio edge 26 to 0 "),
    "gpio-output": lambda r: r.all("gpio", "edge", line="status") and r.observed("gpio.wait", seen=True),
    "access-point": lambda r: r.all("wifi", "access_point_started") and r.all("wifi", "address") and r.said(r"wifi joined "),
    "no-internet": lambda r: r.said(r"dns \S+ failed") and r.said(r"tcp-try \S+ \d+ failed"),
    "internet": lambda r: r.observed("wifi.internet", internet=True)
    and r.said(r"dns \S+ \d+\.\d+\.\d+\.\d+")
    and r.said(r"tcp-try \S+ \d+ connected"),
    "mqtt-from-board": lambda r: r.all("mqtt", "message", topic="testfw/state", payload="before"),
    "mqtt-to-board": lambda r: r.said(r"mqtt message testfw/cmd text before-cmd"),
    "mqtt-broker-restart": Record.broker_restarted,
    "client-mode": lambda r: r.all("wifi", "joined_network"),
    "http": lambda r: r.observed("wifi.http", status=200) and r.observed("wifi.http", status=303) and r.said(r"web setting "),
    "web-proxy": lambda r: r.all("wifi", "proxy_request", status=200),
    "ble-jig-as-device": lambda r: r.all("ble", "connected", role="device")
    and r.all("ble", "read")
    and r.all("ble", "write")
    and r.all("ble", "notified", sent=True)
    and r.said(r"ble read ")
    and r.said(r"ble notify "),
    "ble-jig-as-client": lambda r: r.observed("ble.connect")
    and r.observed("ble.read")
    and r.observed("ble.write")
    and r.said(r"ble server write ")
    and r.observed("ble.wait", received=True),
    "sample-esp-idf": lambda r: r.flashed(BOOTS[1]),
    "sample-arduino": lambda r: r.flashed(BOOTS[2]),
    "run-end": lambda r: r.all("core", "run_end", reason="released"),
}
PARTS = {"gpio": "gpio-", "ble": "ble-", "samples": "sample-"}


def main():
    args = argparse.ArgumentParser()
    args.add_argument("record")
    args.add_argument("--without", default="")
    args = args.parse_args()
    skipped = [p for p in args.without.split(",") if p]
    if unknown := set(skipped) - set(PARTS):
        sys.exit(f"recordcheck: unknown part {', '.join(sorted(unknown))}; the parts are {', '.join(PARTS)}")
    prefixes = tuple(PARTS[p] for p in skipped)
    record = Record(args.record)
    wanted = {name: proof for name, proof in ACTIONS.items() if not name.startswith(prefixes)} if prefixes else ACTIONS
    shown = [name for name, proof in wanted.items() if proof(record)]
    missing = [name for name in wanted if name not in shown]
    errors = record.errors()
    # More than one means that the link dropped and the board connected again by itself.
    links = len(record.all("ble", "connected", role="device"))
    # Links of the jig to the board that dropped while ble.connect was setting them up. It tried again, within its time limit.
    dropped = len(record.all("ble", "link_dropped"))
    print(json.dumps({"run": record.run.get("run"), "shown": shown, "missing": missing, "errors": errors, "skipped": skipped, "ble_links_of_the_board": links, "ble_links_dropped_connecting": dropped}, indent=1))
    return 1 if missing or errors else 0


if __name__ == "__main__":
    sys.exit(main())
