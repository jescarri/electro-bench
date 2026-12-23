// The lines wired to the Pi (ticket 15): IO25 is a button and IO26 a sensor, which the jig drives, and IO27 is an output
// of the board. Only IO27 is ever driven here, so a wrong wire cannot make two outputs fight on the other two.
#include "command.h"
#if defined(ESP32)
#include <driver/gpio.h>

static const uint8_t button = 25, sensor = 26, status = 27;

struct Edge {
  uint8_t pin;
  uint8_t level;
  uint32_t us;
};
static QueueHandle_t edges;
static volatile uint32_t lost = 0;
static uint32_t last[40];
static bool watching = false;

static void IRAM_ATTR onEdge(void *arg) {
  uint8_t pin = static_cast<uint8_t>(reinterpret_cast<uintptr_t>(arg));
  Edge e = {pin, static_cast<uint8_t>(digitalRead(pin)), static_cast<uint32_t>(micros())};
  BaseType_t woken = pdFALSE;
  if (xQueueSendFromISR(edges, &e, &woken) != pdTRUE) lost = lost + 1;
  if (woken) portYIELD_FROM_ISR();
}

// After a reset the inputs of IO25 and IO26 are off, and a pin whose input is off reads low whatever is on the wire. This
// turns them on and leaves the pulls and an output as they are.
static Command read_("gpio-read", ": print the level of IO25, IO26 and IO27", [](const String &) {
  for (uint8_t pin : {button, sensor, status}) gpio_input_enable(static_cast<gpio_num_t>(pin));
  Serial.printf("gpio 25=%d 26=%d 27=%d\n", digitalRead(button), digitalRead(sensor), digitalRead(status));
});

static Command pull("gpio-pull", "<25|26|27> <up|down|none>: make the pin an input with that pull", [](const String &args) {
  int pin = args.substring(0, 2).toInt();
  String how = args.substring(3);
  if (pin < button || pin > status || (how != "up" && how != "down" && how != "none")) {
    Serial.println("gpio-pull failed: wrong arguments");
    return;
  }
  pinMode(pin, how == "up" ? INPUT_PULLUP : how == "down" ? INPUT_PULLDOWN : INPUT);
  Serial.printf("gpio pull %d %s\n", pin, how.c_str());
});

static Command drive("gpio-drive", "<high|low>: drive IO27", [](const String &args) {
  if (args != "high" && args != "low") {
    Serial.println("gpio-drive failed: wrong arguments");
    return;
  }
  digitalWrite(status, args == "high");
  pinMode(status, OUTPUT);
  digitalWrite(status, args == "high");
  Serial.printf("gpio drive %s\n", args.c_str());
});

// Prints each edge with the time since the last one on the same pin, so that the board measures how long a press was.
static Command watch("gpio-watch", "<on|off>: print each edge on IO25 and IO26", [](const String &args) {
  if (!edges) edges = xQueueCreate(256, sizeof(Edge));
  for (uint8_t pin : {button, sensor}) {
    detachInterrupt(pin);
    if (args == "on") {
      last[pin] = micros();
      attachInterruptArg(pin, onEdge, reinterpret_cast<void *>(static_cast<uintptr_t>(pin)), CHANGE);
    }
  }
  xQueueReset(edges);
  lost = 0;
  watching = args == "on";
  Serial.printf("gpio watch %s\n", args == "on" ? "on" : "off");
});

// During a stream, IO27 changes on every tick, if gpio-drive made it an output before and the edges are watched.
void gpioStreamTick(uint32_t tick) {
  if (watching) digitalWrite(status, tick & 1);
}

static Loop report([] {
  Edge e;
  while (edges && xQueueReceive(edges, &e, 0) == pdTRUE) {
    Serial.printf("gpio edge %d to %d after %lu us\n", e.pin, e.level, static_cast<unsigned long>(e.us - last[e.pin]));
    last[e.pin] = e.us;
  }
  if (lost) {
    Serial.printf("gpio edges lost %lu\n", static_cast<unsigned long>(lost));
    lost = 0;
  }
});

#endif
