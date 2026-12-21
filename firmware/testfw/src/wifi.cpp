// WiFi as a client of the jig's access point: join it, and try what the board may and may not reach.
#include "command.h"
#include "net.h"

static Command wifiJoin("wifi-join", "<ssid> [password]: join a network, as a client", [](const String &args) {
  int space = args.indexOf(' ');
  String ssid = space < 0 ? args : args.substring(0, space);
  String pass = space < 0 ? String() : args.substring(space + 1);
  WiFi.persistent(false);
  WiFi.disconnect();  // from an earlier network, which may be gone
  WiFi.mode(WIFI_STA);
  delay(100);
  WiFi.begin(ssid.c_str(), pass.length() ? pass.c_str() : nullptr);
  unsigned long start = millis();
  while (WiFi.status() != WL_CONNECTED && millis() - start < 20000) delay(100);
  if (WiFi.status() == WL_CONNECTED) {
    Serial.printf("wifi joined %s gateway %s dns %s\n", WiFi.localIP().toString().c_str(), WiFi.gatewayIP().toString().c_str(),
                  WiFi.dnsIP().toString().c_str());
  } else {
    Serial.printf("wifi join failed status %d\n", static_cast<int>(WiFi.status()));
  }
});

static Command wifiOff("wifi-off", ": leave the network and turn WiFi off", [](const String &) {
  WiFi.disconnect(true);
  WiFi.mode(WIFI_OFF);
  Serial.println("wifi off");
});

static Command wifiStatus("wifi-status", ": print the connection state and address", [](const String &) {
  Serial.printf("wifi status %s ip %s\n", WiFi.status() == WL_CONNECTED ? "connected" : "disconnected",
                WiFi.localIP().toString().c_str());
});

// A dropped connection fails after the time limit, a refused one at once: the time tells them apart.
static Command tcpTry("tcp-try", "<host> <port>: try a TCP connection and say how it ended", [](const String &args) {
  int space = args.indexOf(' ');
  String host = args.substring(0, space);
  int port = args.substring(space + 1).toInt();
  WiFiClient client;
  unsigned long start = millis();
#if defined(ESP8266)
  client.setTimeout(1500);
  bool ok = client.connect(host.c_str(), port);
#else
  bool ok = client.connect(host.c_str(), port, 1500);
#endif
  Serial.printf("tcp-try %s %d %s after %lu ms\n", host.c_str(), port, ok ? "connected" : "failed", millis() - start);
  client.stop();
});

static Command dns("dns", "<name>: look a name up", [](const String &name) {
  IPAddress ip;
  if (WiFi.hostByName(name.c_str(), ip) == 1 && ip != IPAddress(0, 0, 0, 0)) {
    Serial.printf("dns %s %s\n", name.c_str(), ip.toString().c_str());
  } else {
    Serial.printf("dns %s failed\n", name.c_str());
  }
});
