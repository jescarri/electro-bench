// MQTT on the jig's broker: connect with the board's credentials, keep reconnecting, publish, and print what arrives.
#include <PubSubClient.h>

#include "command.h"
#include "net.h"

static WiFiClient net;
static PubSubClient mqtt(net);
static String host, user, pass;
static bool wanted = false, connected = false, toldFailure = false;
static unsigned long lastTry = 0;

static void received(char *topic, uint8_t *payload, unsigned int length) {
  bool text = true;
  for (unsigned int i = 0; i < length; i++) text = text && payload[i] >= 0x20 && payload[i] < 0x7f;
  Serial.printf("mqtt message %s %s ", topic, text ? "text" : "hex");
  for (unsigned int i = 0; i < length; i++) {
    if (text) Serial.print(static_cast<char>(payload[i]));
    else Serial.printf("%02x", payload[i]);
  }
  Serial.println();
}

static Command mqttStart("mqtt-start", "<host> <port> <user> <password>: connect, and reconnect whenever the connection is lost",
                         [](const String &args) {
                           int a = args.indexOf(' '), b = args.indexOf(' ', a + 1), c = args.indexOf(' ', b + 1);
                           if (a < 0 || b < 0 || c < 0) {
                             Serial.println("mqtt-start needs <host> <port> <user> <password>");
                             return;
                           }
                           host = args.substring(0, a);
                           int port = args.substring(a + 1, b).toInt();
                           user = args.substring(b + 1, c);
                           pass = args.substring(c + 1);
                           mqtt.setServer(host.c_str(), port);
                           mqtt.setCallback(received);
                           mqtt.setSocketTimeout(3);
                           wanted = true;
                           toldFailure = false;
                           lastTry = millis() - 1000;
                           Serial.println("mqtt starting");
                         });

static Command mqttPub("mqtt-pub", "<topic> <payload>: publish a message", [](const String &args) {
  int a = args.indexOf(' ');
  String topic = args.substring(0, a), payload = a < 0 ? String() : args.substring(a + 1);
  Serial.println(mqtt.publish(topic.c_str(), payload.c_str()) ? "mqtt published" : "mqtt publish failed");
});

static Command mqttStop("mqtt-stop", ": disconnect and stop reconnecting", [](const String &) {
  wanted = false;
  mqtt.disconnect();
  connected = false;
  Serial.println("mqtt stopped");
});

static Loop keep([] {
  if (!wanted) return;
  if (mqtt.connected()) {
    mqtt.loop();
    return;
  }
  if (connected) {
    connected = false;
    toldFailure = false;
    Serial.printf("mqtt disconnected state %d\n", mqtt.state());
  }
  if (millis() - lastTry < 1000) return;
  lastTry = millis();
  String id = "testfw-" + WiFi.macAddress();
  id.replace(":", "");
  if (mqtt.connect(id.c_str(), user.c_str(), pass.c_str())) {
    connected = true;
    mqtt.subscribe("testfw/cmd");
    Serial.println("mqtt connected");
  } else if (!toldFailure) {
    toldFailure = true;
    Serial.printf("mqtt connect failed state %d\n", mqtt.state());
  }
});

// While a stream runs, publish its progress once a second, without printing.
void mqttStreamTick(uint32_t tick) {
  if (tick % 5 == 0 && mqtt.connected()) mqtt.publish("testfw/stream", String(tick).c_str());
}
