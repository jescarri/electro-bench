// Bluetooth LE, for the jig's two roles. As a client of the jig's device, the board connects, reads, writes and
// subscribes. As a server, it offers one of two sets of services, so that the jig can see the services change.
// The ESP8266 has no Bluetooth, so it has none of these commands.
#if defined(ESP32)
#include <BLE.h>

#include "command.h"

static bool begun = false;
static BLEClient client;

static bool begin() {
  if (begun) return true;
  BTStatus s = BLE.begin("testfw");
  if (!s) {
    Serial.printf("ble begin failed %s\n", s.toString());
    return false;
  }
  begun = true;
  return true;
}

static String hex(const uint8_t *data, size_t len) {
  String out;
  char b[3];
  for (size_t i = 0; i < len; i++) {
    snprintf(b, sizeof(b), "%02x", data[i]);
    out += b;
  }
  return out;
}

static size_t unhex(const String &text, uint8_t *out, size_t max) {
  size_t n = 0;
  for (unsigned i = 0; i + 1 < text.length() && n < max; i += 2) out[n++] = strtoul(text.substring(i, i + 2).c_str(), nullptr, 16);
  return n;
}

// words splits the arguments at spaces.
static int words(const String &args, String *out, int max) {
  int n = 0, from = 0;
  while (n < max && from < static_cast<int>(args.length())) {
    int space = args.indexOf(' ', from);
    if (space < 0) space = args.length();
    if (space > from) out[n++] = args.substring(from, space);
    from = space + 1;
  }
  return n;
}

static BLERemoteCharacteristic remote(const String &service, const String &chr) {
  if (!client || !client.isConnected()) {
    Serial.println("ble not connected");
    return BLERemoteCharacteristic();
  }
  BLERemoteService s = client.getService(BLEUUID(service.c_str()));
  if (!s) {
    Serial.printf("ble no service %s\n", service.c_str());
    return BLERemoteCharacteristic();
  }
  BLERemoteCharacteristic c = s.getCharacteristic(BLEUUID(chr.c_str()));
  if (!c) Serial.printf("ble no characteristic %s\n", chr.c_str());
  return c;
}

static Command bleConnect("ble-connect", "<name> [timeout_ms]: scan for a device with this name and connect to it, each within the time limit (default 10000)", [](const String &args) {
  String w[2];
  int n = words(args, w, 2);
  if (n < 1) {
    Serial.println("ble-connect needs <name>");
    return;
  }
  if (!begin()) return;
  uint32_t timeout = n > 1 ? w[1].toInt() : 10000;
  BLEScan scan = BLE.getScan();
  scan.setActiveScan(true);
  BTAddress found;
  bool have = false;
  for (uint32_t start = millis(); !have && millis() - start < timeout;) {
    BLEScan::Results results = scan.startBlocking(1000);
    for (const BLEAdvertisedDevice &d : results) {
      if (d.haveName() && d.getName() == w[0]) {
        found = d.getAddress();
        have = true;
        Serial.printf("ble found %s rssi %d\n", found.toString().c_str(), d.getRSSI());
        break;
      }
    }
    scan.clearResults();
  }
  if (!have) {
    Serial.printf("ble connect failed: no %s\n", w[0].c_str());
    return;
  }
  client = BLE.createClient();
  client.onDisconnect([](BLEClient &, const BLEConnInfo &, uint8_t reason) { Serial.printf("ble lost reason 0x%02x\n", reason); });
  // The connection gets the whole time limit too: from the Pi, setting it up has taken up to 10 s, past the library's 5 s.
  BTStatus s = client.connect(found, timeout);
  if (!s) {
    Serial.printf("ble connect failed: %s\n", s.toString());
    return;
  }
  if (!client.discoverServices()) {
    Serial.println("ble connect failed: no services");
    return;
  }
  Serial.printf("ble connected %s\n", found.toString().c_str());
});

static Command bleRead("ble-read", "<service> <characteristic>: read a characteristic of the connected device", [](const String &args) {
  String w[2];
  if (words(args, w, 2) < 2) {
    Serial.println("ble-read needs <service> <characteristic>");
    return;
  }
  BLERemoteCharacteristic c = remote(w[0], w[1]);
  if (!c) return;
  uint8_t buf[512];
  size_t n = c.readValue(buf, sizeof(buf));
  Serial.printf("ble read %s hex %s\n", w[1].c_str(), hex(buf, n).c_str());
});

static Command bleWrite("ble-write", "<service> <characteristic> <hex> [noresp]: write a characteristic", [](const String &args) {
  String w[4];
  int n = words(args, w, 4);
  if (n < 3) {
    Serial.println("ble-write needs <service> <characteristic> <hex>");
    return;
  }
  BLERemoteCharacteristic c = remote(w[0], w[1]);
  if (!c) return;
  uint8_t buf[512];
  size_t len = unhex(w[2], buf, sizeof(buf));
  BTStatus s = c.writeValue(buf, len, !(n > 3 && w[3] == "noresp"));
  if (s) Serial.printf("ble wrote %s\n", w[1].c_str());
  else Serial.printf("ble write failed %s\n", s.toString());
});

static Command bleSub("ble-sub", "<service> <characteristic>: subscribe, and print each notification", [](const String &args) {
  String w[2];
  if (words(args, w, 2) < 2) {
    Serial.println("ble-sub needs <service> <characteristic>");
    return;
  }
  BLERemoteCharacteristic c = remote(w[0], w[1]);
  if (!c) return;
  String name = w[1];
  BLESubscription mode = c.canNotify() ? BLESubscription::Notify : BLESubscription::Indicate;
  BTStatus s = c.subscribe(mode, [name](BLERemoteCharacteristic &, const uint8_t *data, size_t len, BLESubscription) {
    Serial.printf("ble notify %s hex %s\n", name.c_str(), hex(data, len).c_str());
  });
  if (s) Serial.printf("ble subscribed %s\n", w[1].c_str());
  else Serial.printf("ble subscribe failed %s\n", s.toString());
});

// The server's services. Set b stands for other firmware: the jig must not report set a from its cache.
#define TESTFW_UUID(n) "e1ec7b00-0000-4000-8000-0000000000" n
static BLEServer server;
static BLECharacteristic counter, notifier;
static bool serving = false;

static Command bleServe("ble-serve", "<a|b>: offer a set of services and advertise as testfw", [](const String &args) {
  if (serving) {
    Serial.println("ble serve failed: serving already");
    return;
  }
  if (args != "a" && args != "b") {
    Serial.println("ble-serve needs a or b");
    return;
  }
  if (!begin()) return;
  server = BLE.createServer();
  server.onConnect([](BLEServer &, const BLEConnInfo &conn) { Serial.printf("ble server connected %s\n", conn.getAddress().toString().c_str()); });
  server.onDisconnect([](BLEServer &s, const BLEConnInfo &, uint8_t reason) {
    Serial.printf("ble server disconnected reason 0x%02x\n", reason);
    s.startAdvertising();
  });
  BLEUUID service(args == "a" ? TESTFW_UUID("01") : TESTFW_UUID("b1"));
  BLEService svc = server.createService(service);
  if (args == "a") {
    // The library refuses a characteristic whose permissions do not match its properties, and says so only in its log.
    counter = svc.createCharacteristic(BLEUUID(TESTFW_UUID("02")), BLEProperty::Read, BLEPermission::ReadOpen);
    BLECharacteristic input =
      svc.createCharacteristic(BLEUUID(TESTFW_UUID("03")), BLEProperty::Write | BLEProperty::WriteNR, BLEPermission::WriteOpen);
    input.onWrite([](BLECharacteristic &c, const BLEConnInfo &) {
      size_t len = 0;
      const uint8_t *v = c.getValue(&len);
      Serial.printf("ble server write hex %s\n", hex(v, len).c_str());
    });
    notifier = svc.createCharacteristic(BLEUUID(TESTFW_UUID("04")), BLEProperty::Read | BLEProperty::Notify, BLEPermission::ReadOpen);
  } else {
    counter = svc.createCharacteristic(BLEUUID(TESTFW_UUID("b2")), BLEProperty::Read, BLEPermission::ReadOpen);
  }
  if (!counter) {
    Serial.println("ble serve failed: a characteristic was refused");
    return;
  }
  BTStatus s = server.start();
  if (!s) {
    Serial.printf("ble serve failed %s\n", s.toString());
    return;
  }
  // A value set before the server starts is not kept.
  counter.setValue(String(args == "a" ? "counter 1" : "b"));  // a plain char pointer would pick the template that copies the pointer
  BLEAdvertising adv = BLE.getAdvertising();
  adv.setName("testfw");
  adv.addServiceUUID(service);
  s = adv.start();
  if (!s) {
    Serial.printf("ble serve failed %s\n", s.toString());
    return;
  }
  serving = true;
  Serial.printf("ble serving %s as %s\n", args.c_str(), BLE.getAddress().toString().c_str());
});

static Command bleNotify("ble-notify", "<hex>: send a notification from the server", [](const String &args) {
  if (!notifier) {
    Serial.println("ble notify failed: not serving a");
    return;
  }
  uint8_t buf[512];
  notifier.setValue(buf, unhex(args, buf, sizeof(buf)));
  notifier.notify();
  Serial.printf("ble server notified %d\n", static_cast<int>(notifier.getSubscribedCount()));
});

static Command bleInfo("ble-info", ": print the server's attribute handles", [](const String &) {
  Serial.printf("ble info started %d counter 0x%04x notifier 0x%04x\n", server.isStarted(), counter.getHandle(), notifier.getHandle());
});

static Command bleDrop("ble-drop", ": disconnect every client of the server", [](const String &) {
  for (const BLEConnInfo &c : server.getConnections()) server.disconnect(c.getHandle());
  Serial.println("ble dropped");
});

// While a stream runs, notify the subscribed client, without printing.
void bleStreamTick(uint32_t tick) {
  if (notifier && notifier.getSubscribedCount() > 0) {
    notifier.setValue(tick);
    notifier.notify();
  }
}

static Command bleDisconnect("ble-disconnect", ": disconnect from the device", [](const String &) {
  if (client && client.isConnected()) client.disconnect();
  Serial.println("ble disconnected");
});
#endif
