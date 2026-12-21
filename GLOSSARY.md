# Glossary

Domain terms for electro-bench. One term per heading, a one-line definition, and the words to avoid.
Skills read this so specs, tickets, tests and code use the same language.

## Jig
The service on the Raspberry Pi that acts on the board over the network. Avoid: bench, harness, portal.

## Board
The ESP32 or similar being tested. Avoid: device, DUT, target.

## Bundle
One uploaded firmware build: images, their flash offsets and the target chip. Avoid: package, artifact, binary.

## Operation
One action the jig offers, defined once and used by HTTP, the command-line tool and later MCP. Avoid: command, tool, endpoint.

## Driver
Code that provides operations for one kind of instrument. Avoid: plugin, module.

## Bench config
The file on the Pi that describes the known boards and their wiring. Avoid: settings, inventory.

## Run
A period in which one client holds the jig, and its saved record. Avoid: session, lease, job.

## Timeline
The ordered events of a run, on one clock. Avoid: log (that is the serial log).

## Safe state
WiFi, broker and Bluetooth LE off, and every GPIO line at its configured idle state. Avoid: reset (that is for the board).
