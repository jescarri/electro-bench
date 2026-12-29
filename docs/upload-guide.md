# Upload guide: from a build to a bundle

The jig flashes **bundles**: the images of one build, their flash offsets and the target chip. `jig bundle upload` makes the bundle from
the build output on your machine and uploads it. Take the jig first with `jig hold take`; without the hold, the upload is refused (`no_hold`):

    jig bundle upload <project folder> [--env <name>] [--build-dir <folder>]

It prints the bundle's ID (`bundle`), its chip and its images. Flash it with `jig board flash --bundle <id> --wait`.

The offsets come from what the build tool wrote, never from guesses: the bootloader is at 0x1000 on an ESP32 but at 0x0 on an ESP32-S3
or C3, and a wrong offset bricks nothing but boots nothing either. So the CLI needs the build tool's own description of its output,
which each tool writes somewhere else. When it is missing or older than the project's configuration, the CLI says what to run.

Build for the chip on the bench: `jig board status` names it. The jig refuses a bundle for another chip before it writes anything.

## PlatformIO

Build, then ask PlatformIO to describe the build (`pio run` alone does not write that file):

    pio run -e <env>
    pio run -e <env> -t idedata
    jig bundle upload . --env <env>

- `--env` is needed when `platformio.ini` has more than one environment.
- The CLI reads `.pio/build/<env>/idedata.json`, which names the bootloader, the partition table and the app with their offsets.
- Run `-t idedata` again after `pio run` for another environment of the same project only when you build that one again: a build of
  an environment rewrites its folder.
- PlatformIO does not report flash mode, speed or size, so the bundle keeps what is in the images.
- ESP8266: PlatformIO reports no offset; the CLI uses 0x0, the only address that chip starts from.

## ESP-IDF

    . $IDF_PATH/export.sh        # once per shell
    idf.py set-target esp32      # once per project, for the chip on the bench
    idf.py build
    jig bundle upload .

If `export.sh` stops because a Python environment is missing (ESP-IDF looks for one made for the Python it finds first), run
`$IDF_PATH/install.sh esp32` again, or point `IDF_PYTHON_ENV_PATH` at the environment in `~/.espressif/python_env/`.
`idf.py set-target` deletes `sdkconfig` and starts it again from the defaults.

The CLI reads `build/flasher_args.json`, which `idf.py build` writes, with the chip, flash settings and every image's offset. If the
project builds elsewhere (`idf.py -B out build`), add `--build-dir out`.

## Arduino (arduino-cli)

    arduino-cli compile --fqbn esp32:esp32:<board> --export-binaries .
    jig bundle upload .

`--export-binaries` writes `build/<fqbn with dots>/flash_args` next to the sketch: the flash options and each image's offset. With builds
for several boards in `build/`, choose one with `--build-dir build/esp32.esp32.<board>`. A build elsewhere (`--build-path dir`) is found
with `--build-dir dir`, as long as `flash_args` is in it.

The Arduino IDE keeps its build in a temporary folder; use arduino-cli, or the IDE's *Export Compiled Binary*, which writes the same
`build/` folder.

## What the jig checks

- The chip in the images matches the chip the build tool named, and the connected chip (`chip_mismatch`).
- No two images overlap (`images_overlap`) and they fit in the board's flash (`image_too_big`).
- Uploads above 64 MB are refused. The same build uploaded twice has the same ID, and is stored once.

## When the build is not one of these three

Make a folder that looks like an Arduino build: the images, and a `flash_args` file whose first line has the flash options and whose
other lines are `<offset> <file>`:

    --flash_mode dio --flash_freq 80m --flash_size 4MB
    0x1000 bootloader.bin
    0x8000 partitions.bin
    0x10000 app.bin

Then `jig bundle upload <folder> --build-dir <folder>`. Take the offsets from your build system's own output.
