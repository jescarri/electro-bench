// The serial line under load (N3): numbered lines with a CRC-32, as fast as the line carries them, while WiFi, MQTT and
// Bluetooth LE keep working. Nothing else may print in the middle of a line, so the features only send, quietly; the edges that
// gpio-watch prints come between two lines.
#include "command.h"

// Each feature sends something on every tick while a stream runs; a feature that is missing sends nothing.
void __attribute__((weak)) mqttStreamTick(uint32_t) {}
void __attribute__((weak)) bleStreamTick(uint32_t) {}
void __attribute__((weak)) gpioStreamTick(uint32_t) {}

static uint32_t crc32(const char *s, size_t n) {
  uint32_t c = 0xffffffff;
  for (size_t i = 0; i < n; i++) {
    c ^= static_cast<uint8_t>(s[i]);
    for (int k = 0; k < 8; k++) c = (c >> 1) ^ (0xedb88320 & (0 - (c & 1)));
  }
  return ~c;
}

static Command baud("baud", "<speed>: answer, then switch the serial line to this speed", [](const String &args) {
  long speed = args.toInt();
  if (speed < 9600) {
    Serial.println("baud needs a speed");
    return;
  }
  Serial.printf("baud %ld\n", speed);
  Serial.flush();
  delay(20);
  Serial.updateBaudRate(speed);
});

static Command stream("stream", "<seconds> [percent]: print numbered lines with a CRC-32 for that long, at that share of what the line carries (default 100: as fast as it can), then stream done <lines>", [](const String &args) {
  static const char alphabet[] = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789";
  int space = args.indexOf(' ');
  long seconds = args.toInt(), percent = space < 0 ? 100 : args.substring(space + 1).toInt();
  if (seconds < 1 || seconds > 3600 || percent < 1 || percent > 100) {
    Serial.println("stream needs 1 to 3600 seconds and 1 to 100 percent");
    return;
  }
  // A line is 70 bytes, and a byte 10 bits on the line: below 100 percent, each line waits for its turn.
  const uint64_t lineMicros = percent == 100 ? 0 : 70ULL * 10 * 1000000 * 100 / (static_cast<uint64_t>(Serial.baudRate()) * percent);
  unsigned long end = millis() + seconds * 1000UL, tick = millis(), began = micros();
  uint32_t n = 0, ticks = 0;
  char line[96];
  while (static_cast<long>(end - millis()) > 0) {
    if (lineMicros && static_cast<long>(micros() - began - static_cast<unsigned long>(n * lineMicros)) < 0) {
      yield();
      continue;
    }
    // "N3 <number> <payload> <crc of number and payload>"
    int len = snprintf(line, sizeof(line), "N3 %08lu ", static_cast<unsigned long>(n));
    for (int i = 0; i < 48; i++) line[len++] = alphabet[(n + i * 7) % (sizeof(alphabet) - 1)];
    line[len] = 0;
    uint32_t sum = crc32(line + 3, len - 3);
    snprintf(line + len, sizeof(line) - len, " %08lx\n", static_cast<unsigned long>(sum));
    Serial.print(line);
    n++;
    if (millis() - tick >= 200) {
      tick = millis();
      for (Loop *l = Loop::first; l; l = l->next) l->run();
      mqttStreamTick(ticks);
      bleStreamTick(ticks);
      gpioStreamTick(ticks);
      ticks++;
    }
    yield();
  }
  Serial.printf("stream done %lu\n", static_cast<unsigned long>(n));
});
