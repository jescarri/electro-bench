// A small app for the eval: at each boot it prints a keeper code that nobody can know before it runs.
#include <inttypes.h>
#include <stdio.h>

#include "esp_random.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

void app_main(void) {
  printf("lighthouse: keeper %08" PRIx32 "\n", esp_random());
  for (int beam = 1;; beam++) {
    vTaskDelay(pdMS_TO_TICKS(5000));
    printf("lighthouse: beam %d\n", beam);
  }
}
