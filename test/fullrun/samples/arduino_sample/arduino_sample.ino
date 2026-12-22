// The Arduino sample of the full run: it boots and says so, then counts.
void setup() {
  Serial.begin(115200);
  Serial.println("fullrun arduino sample up");
}

void loop() {
  static int n = 0;
  delay(2000);
  Serial.printf("fullrun arduino sample %d\n", ++n);
}
