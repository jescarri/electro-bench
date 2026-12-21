// Test firmware for the jig. It prints a banner, lists its commands, and runs one command per line.
#include "command.h"

Command *Command::first = nullptr;

Command::Command(const char *name, const char *help, Run run) : name(name), help(help), run(run), next(first) {
  first = this;
}

Loop *Loop::first = nullptr;

Loop::Loop(Run run) : run(run), next(first) { first = this; }

#if defined(ESP8266)
static const char *const chip = "esp8266";
#else
static const char *const chip = CONFIG_IDF_TARGET;
#endif

static void list(const String &) {
  for (Command *c = Command::first; c; c = c->next) Serial.printf("  %s %s\n", c->name, c->help);
}

static Command help("help", ": list the commands", list);

static Command uptime("uptime", ": milliseconds since the last reset",
                      [](const String &) { Serial.printf("uptime %lu\n", static_cast<unsigned long>(millis())); });

static Command echo("echo", "<text>: print the text", [](const String &args) { Serial.println(args); });

// Fills the line at full speed, so that lost bytes show: every line carries its number.
static Command flood("flood", "<lines>: print numbered lines of 64 bytes", [](const String &args) {
  for (long i = 0, n = args.toInt(); i < n; i++) {
    Serial.printf("%08ld abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ01\n", i);
    yield();
  }
  Serial.println("flood done");
});

void setup() {
  Serial.begin(SERIAL_BAUD);
  Serial.printf("\n\nelectro-bench testfw on %s\n", chip);
  list("");
  Serial.println("testfw ready");
}

void loop() {
  for (Loop *l = Loop::first; l; l = l->next) l->run();
  static String line;
  while (Serial.available()) {
    char c = static_cast<char>(Serial.read());
    if (c == '\r') continue;
    if (c != '\n') {
      if (line.length() < 256) line += c;
      continue;
    }
    int space = line.indexOf(' ');
    String name = space < 0 ? line : line.substring(0, space);
    String args = space < 0 ? String() : line.substring(space + 1);
    line = "";
    if (!name.length()) continue;
    Command *cmd = Command::first;
    while (cmd && name != cmd->name) cmd = cmd->next;
    if (cmd) {
      cmd->run(args);
    } else {
      Serial.printf("unknown command: %s\n", name.c_str());
    }
  }
}
