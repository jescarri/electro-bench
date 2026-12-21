Output of real builds of a small project, saved on 2026-12-21: PlatformIO 6.2.0 (espressif32 9.0.0 and espressif8266 4.2.1), ESP-IDF 5.5.7 and
arduino-cli 1.6.1 (esp32 4.0.0).

Changed: images are cut to their first 4096 bytes; `idedata.json` keeps only the fields the converter could use, with `@ROOT@` for the project's
folder; the name of the home folder inside the images is blanked; `.pio/build` is called `pio-build` here. The tests put both back.
