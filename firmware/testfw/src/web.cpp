// The board's own access point with a web server, as many products have for their setup: the jig joins it and
// uses the pages.
#include <WebSocketsServer.h>

#include "command.h"
#include "net.h"
#if defined(ESP8266)
#include <ESP8266WebServer.h>
using WebServerT = ESP8266WebServer;
#else
#include <WebServer.h>
using WebServerT = WebServer;
#endif

static WebServerT server(80);
static WebSocketsServer sockets(81);
static bool serving = false;
static String setting = "blue";

static String page() {
  return String("<!DOCTYPE html><html><head><title>testfw</title></head><body>"
                "<h1>testfw</h1><p>setting: <span id=\"setting\">") +
         setting +
         "</span></p>"
         "<form method=\"post\" action=\"/setting\"><input name=\"value\" id=\"value\"><button id=\"save\">Save</button></form>"
         "</body></html>";
}

// A page that talks to the board over a WebSocket on port 81: what is typed comes back as "echo <text>".
static const char wsPage[] PROGMEM = R"(<!DOCTYPE html><html><head><title>testfw ws</title></head><body>
<p>socket: <span id="state">connecting</span></p>
<input id="text"><button id="send">Send</button>
<ul id="log"></ul>
<script>
const ws = new WebSocket('ws://' + location.hostname + ':81/');
ws.onopen = () => document.getElementById('state').textContent = 'open';
ws.onclose = () => document.getElementById('state').textContent = 'closed';
ws.onmessage = e => { const li = document.createElement('li'); li.textContent = e.data; document.getElementById('log').appendChild(li); };
document.getElementById('send').onclick = () => ws.send(document.getElementById('text').value);
</script></body></html>)";

static void onSocket(uint8_t client, WStype_t type, uint8_t *payload, size_t length) {
  if (type == WStype_CONNECTED) {
    Serial.printf("ws connected %u\n", client);
  } else if (type == WStype_DISCONNECTED) {
    Serial.printf("ws disconnected %u\n", client);
  } else if (type == WStype_TEXT) {
    String text;
    text.reserve(length);
    for (size_t i = 0; i < length; i++) text += static_cast<char>(payload[i]);
    Serial.printf("ws message %s\n", text.c_str());
    String reply = "echo " + text;
    sockets.sendTXT(client, reply);
  }
}

static void routes() {
  server.on("/ws", HTTP_GET, [] { server.send_P(200, "text/html", wsPage); });
  server.on("/", HTTP_GET, [] { server.send(200, "text/html", page()); });
  server.on("/api/setting", HTTP_GET, [] { server.send(200, "application/json", "{\"value\":\"" + setting + "\"}"); });
  server.on("/setting", HTTP_POST, [] {
    if (!server.hasArg("value")) {
      server.send(400, "text/plain", "value is missing");
      return;
    }
    setting = server.arg("value");
    Serial.printf("web setting %s\n", setting.c_str());
    server.sendHeader("Location", "/");
    server.send(303, "text/plain", "saved");
  });
  server.onNotFound([] { server.send(404, "text/plain", "not found"); });
}

static Command apStart("ap-start", "<ssid> <password> [ip]: start an own access point with a web server", [](const String &args) {
  int a = args.indexOf(' ');
  int b = args.indexOf(' ', a + 1);
  String ssid = args.substring(0, a);
  String pass = b < 0 ? args.substring(a + 1) : args.substring(a + 1, b);
  WiFi.persistent(false);
  WiFi.disconnect();
  WiFi.mode(WIFI_AP);
  IPAddress ip;
  if (b > 0 && ip.fromString(args.substring(b + 1))) WiFi.softAPConfig(ip, ip, IPAddress(255, 255, 255, 0));
  if (!WiFi.softAP(ssid.c_str(), pass.c_str())) {
    Serial.println("ap failed");
    return;
  }
  if (!serving) {
    routes();
    server.begin();
    sockets.begin();
    sockets.onEvent(onSocket);
    serving = true;
  }
  Serial.printf("ap started %s\n", WiFi.softAPIP().toString().c_str());
});

static Command apStop("ap-stop", ": stop the own access point", [](const String &) {
  // softAPdisconnect(true) turns the WiFi off itself. A WiFi.mode(WIFI_OFF) right after it raced with the events of a
  // device leaving and aborted in esp_netif (run 20261222T182302-d87acaea).
  WiFi.softAPdisconnect(true);
  Serial.println("ap stopped");
});

static Command apClients("ap-clients", ": print how many devices are on the own access point", [](const String &) {
  Serial.printf("ap clients %d\n", static_cast<int>(WiFi.softAPgetStationNum()));
});

static Loop web([] {
  if (!serving) return;
  server.handleClient();
  sockets.loop();
});
