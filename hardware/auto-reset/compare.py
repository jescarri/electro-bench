"""Compares the schematic's netlist with the simulated circuit. Called by check.sh.

    compare.py <KiCad XML netlist> <output of sim/run.sh --circuit>

Every part the add-on has in the simulation must be in the schematic, with the same value and connections, and the other way
round. A part's field "Simulated as" names its line in the simulation. The connectors and the two serial resistors are not in
that circuit, so their connections are compared with the tables below, which come from checks.md and the compute board's schematic.
"""
import re
import sys
import xml.etree.ElementTree as ET

# Lines of the simulation that stand for the adapter and the compute board, not for a part of the add-on.
NOT_THE_ADD_ON = {"Rdtr", "Rrts", "Vcc", "Vbat", "R7", "C5", "Rio", "Cio", "Ru3", "D5819"}

# Simulation model -> the schematic's value.
MODELS = {"si2301": "SI2301", "bss138_hi": "BSS138", "d1n4148": "1N4148"}

# The order in which the simulation lists a part's nodes, as the schematic's pin names.
PINS = {"X": ["D", "G", "S"], "D": ["A", "K"], "R": ["1", "2"], "C": ["1", "2"]}

# Connector pin -> its name and its net. None: not connected.
CONNECTORS = {
    "P1": {"1": ("DCD", None), "2": ("RSD", None), "3": ("GND", "GND"), "4": ("RI", None), "5": ("RXD", "RXD"),
           "6": ("VCC", None), "7": ("RTS", "RTS"), "8": ("DTR", "DTR"), "9": ("TXD", "TXD")},
    "P2": {"1": ("V_BAT", None), "2": ("RXD0", "RXD0"), "3": ("TXD0", "TXD0"), "4": ("GND", "GND")},
    "P3": {"1": ("EN", "EN")},
    "P4": {"1": ("IO0", "IO0")},
}
SERIAL = [{"TXD", "RXD0"}, {"RXD", "TXD0"}]  # one resistor each, and nothing else on these nets

# Simulation node -> net, for the nets that reach a connector. The nets inside the add-on only have to match one to one.
OUTSIDE = {"0": "GND", "dtr": "DTR", "rts": "RTS", "en": "EN", "io0": "IO0"}


def number(text):
    """'150k' and '100nF' as numbers."""
    m = re.fullmatch(r"([\d.]+)\s*([pnumkM]?)(F|Ω|ohm)?", text.strip())
    if not m:
        raise ValueError(f"cannot read the value {text!r}")
    return float(m[1]) * {"p": 1e-12, "n": 1e-9, "u": 1e-6, "m": 1e-3, "": 1, "k": 1e3, "M": 1e6}[m[2]]


def read_simulation(path):
    params, parts = {}, {}
    for line in open(path, encoding="utf-8").read().splitlines()[1:]:  # the first line is the title
        words = line.split()
        if line.startswith(".param"):
            params.update(w.split("=") for w in words[1:])
        elif words and words[0][0].upper() in "RCDXVB" and words[0] not in NOT_THE_ADD_ON:
            pins = PINS[words[0][0].upper()]
            parts[words[0]] = (words[1:1 + len(pins)], words[1 + len(pins)])

    def value(name, text):
        if name[0] in "XD":
            return MODELS[text]
        result = 1.0
        for factor in text.strip("{}").split("*"):
            result *= number(params.get(factor, factor))
        return result

    return {n: (nodes, value(n, v)) for n, (nodes, v) in parts.items()}, number(params["rser"])


def read_schematic(path):
    root = ET.parse(path).getroot()
    parts = {}
    for c in root.find("components"):
        fields = {f.get("name"): f.text or "" for f in c.iter("field")}
        parts[c.get("ref")] = {"value": c.findtext("value"), "package": fields.get("Package", ""),
                               "sim": fields.get("Simulated as", ""), "pins": {}, "names": {}}
    for net in root.find("nets"):
        name = net.get("name").removeprefix("/")
        for node in net:
            part = parts[node.get("ref")]
            alone = name.startswith("unconnected-")
            part["pins"][node.get("pin")] = None if alone else name
            function = re.sub(r"_%s$" % re.escape(node.get("pin")), "", node.get("pinfunction") or "")
            part["names"][function or node.get("pin")] = node.get("pin")
    return parts


def value_problem(ref, drawn, simulated):
    if isinstance(simulated, str):
        same = drawn == simulated
    else:
        try:
            same = abs(number(drawn) - simulated) <= 1e-6 * simulated
        except ValueError as e:
            return [f"{ref}: {e}"]
        simulated = f"{simulated:g}"
    return [] if same else [f"{ref} is {drawn}, the simulation has {simulated}"]


def main():
    schematic = read_schematic(sys.argv[1])
    simulation, rser = read_simulation(sys.argv[2])
    problems = []

    for ref, part in sorted(schematic.items()):
        if not part["package"]:
            problems.append(f"{ref} has no package")

    for ref, expected in CONNECTORS.items():
        part = schematic.pop(ref, None)
        if part is None:
            problems.append(f"connector {ref} is not in the schematic")
            continue
        names = {pin: name for name, pin in part["names"].items()}
        found = {pin: (names[pin], net) for pin, net in part["pins"].items()}
        for pin in sorted(expected.keys() | found.keys()):
            if expected.get(pin) != found.get(pin):
                problems.append(f"{ref} pin {pin}: (name, net) is {found.get(pin)}, should be {expected.get(pin)}")

    serial = {r: p for r, p in schematic.items() if p["sim"] == "Rser"}
    for ref, part in serial.items():
        del schematic[ref]
        problems += value_problem(ref, part["value"], rser)
    if sorted(sorted(map(str, p["pins"].values())) for p in serial.values()) != sorted(map(sorted, SERIAL)):
        problems.append("the serial resistors must be one from TXD to RXD0 and one from RXD to TXD0")

    serial_nets = set().union(*SERIAL)
    for ref, part in schematic.items():
        for pin, net in part["pins"].items():
            if net in serial_nets:
                problems.append(f"{ref} pin {pin} is on the serial net {net}")

    drawn = {}
    for ref, part in schematic.items():
        if part["sim"] not in simulation:
            problems.append(f"{ref} is not in the simulation (Simulated as: {part['sim'] or 'empty'})")
        elif part["sim"] in drawn:
            problems.append(f"{ref} and {drawn[part['sim']]} are both simulated as {part['sim']}")
        else:
            drawn[part["sim"]] = ref

    net_of, node_of = dict(OUTSIDE), {net: node for node, net in OUTSIDE.items()}
    # Parts with named pins first: they settle the nets, so that a resistor's two ends can be told apart.
    for name in sorted(simulation, key=lambda n: n[0] in "RC"):
        nodes, value = simulation[name]
        if name not in drawn:
            problems.append(f"{name} of the simulation is not in the schematic")
            continue
        ref = drawn[name]
        part = schematic[ref]
        problems += value_problem(ref, part["value"], value)
        nets = [part["pins"].get(part["names"].get(p)) for p in PINS[name[0]]]
        if name[0] in "RC" and any(net_of.get(n, w) != w or node_of.get(w, n) != n for n, w in zip(nodes, nets)):
            nets.reverse()  # a resistor or this capacitor may be either way round
        for pin, node, net in zip(PINS[name[0]], nodes, nets):
            if net_of.setdefault(node, net) != net or node_of.setdefault(net, node) != node:
                problems.append(f"{ref} pin {pin} is on net {net}, the simulation has it on node {node} ({net_of[node]})")

    for p in problems:
        print("  " + p)
    print("same circuit as the simulation: " + ("FAILED" if problems else f"ok, {len(drawn)} parts and {len(serial)} serial resistors"))
    return 1 if problems else 0


sys.exit(main())
