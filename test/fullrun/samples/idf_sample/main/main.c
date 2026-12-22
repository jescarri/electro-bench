// The ESP-IDF sample of the full run: it boots and says so, then counts.
#include <stdio.h>

#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

void app_main(void) {
  printf("fullrun idf sample up\n");
  for (int n = 1;; n++) {
    vTaskDelay(pdMS_TO_TICKS(2000));
    printf("fullrun idf sample %d\n", n);
  }
}
