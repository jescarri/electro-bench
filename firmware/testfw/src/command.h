// Commands on the serial line. A feature adds its commands with one Command object per command, at the top
// level of its own source file:
//
//   static Command hello("hello", "<name>: greet", [](const String &args) { Serial.println("hello " + args); });
#pragma once
#include <Arduino.h>

struct Command {
  using Run = void (*)(const String &args);
  Command(const char *name, const char *help, Run run);
  const char *name;
  const char *help;
  Run run;
  Command *next;
  static Command *first;
};

// Work a feature does in every turn of the main loop, such as serving web requests:
//
//   static Loop web([] { server.handleClient(); });
struct Loop {
  using Run = void (*)();
  explicit Loop(Run run);
  Run run;
  Loop *next;
  static Loop *first;
};
