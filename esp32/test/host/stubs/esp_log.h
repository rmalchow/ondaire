// Host-test stub for the firmware's logging macros.
//
// The message is discarded (a passing test should be quiet) but the TAG is
// consumed, so every source's `static const char *TAG` stays "used" and the tests
// can build with -Werror — which is the point of compiling the firmware sources
// here rather than a copy of them.
#pragma once
#define ESP_LOGE(tag, ...) ((void)(tag))
#define ESP_LOGW(tag, ...) ((void)(tag))
#define ESP_LOGI(tag, ...) ((void)(tag))
#define ESP_LOGD(tag, ...) ((void)(tag))
