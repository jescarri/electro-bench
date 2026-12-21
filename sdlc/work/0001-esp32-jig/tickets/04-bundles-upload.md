# 04: Bundles and upload

Status: todo
Blocked by: 02
Type: feature

## What to build

`jig bundle upload <project>` turns the build output of a PlatformIO, ESP-IDF or Arduino project into a bundle, uploads it and prints its
ID. This ticket also starts the test firmware: it boots, prints a known banner and answers serial commands.

Offsets come from the files each tool writes: PlatformIO `idedata.json`, ESP-IDF `build/flasher_args.json`, Arduino `flash_args`. Confirm
the names and contents against real builds, then save that output as test data. The chip ID in the app image is a second check on the
target chip.

Install the three build tools on the development machine and add them to `docs/installed-software.md`.

## Acceptance criteria

- [ ] The CLI recognises each project type and builds a bundle from its real output, with no built-in offsets (R1).
- [ ] If the build output is missing or unclear, the CLI says which file it looked for and exits with a usage error (R1).
- [ ] The jig accepts one format only and checks every length and SHA-256 (R1).
- [ ] The same build uploaded twice returns the same ID, and is stored once (R2).
- [ ] An archive with absolute paths, `..`, links or extra files is refused, and writes nothing outside its folder (N10).
- [ ] Uploads above the limit, default 64 MB, are refused while reading, not after (N10).
- [ ] Old bundles are deleted oldest first above the disk limit, never one in use (N7).
- [ ] `firmware/testfw` builds for the D1 Mini, prints its banner and lists its commands.

## Proof

CLI seam with saved build output from all three tools; HTTP API seam with hostile archives. First red test: a PlatformIO build becomes a bundle with the offsets PlatformIO reported.
