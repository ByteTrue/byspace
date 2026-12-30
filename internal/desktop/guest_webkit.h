#pragma once
#include <stdint.h>
#include <stdlib.h>

// All calls and callbacks are on the Wails UI thread. Handles, never Go
// pointers, cross the native boundary.
void *bs_open(void *parent, const char *directory, uintptr_t tab);
void bs_close(void *page);
void bs_bounds(void *page, int left, int top, int width, int height);
void bs_navigate(void *page, const char *url);
int bs_action(void *page, const char *action);
const char *bs_current(void *page);
int bs_idle(void);
void bs_evaluate(void *page, const char *script, uintptr_t request);
void bs_capture(void *page, uintptr_t request);

extern int bsAllowed(uintptr_t tab, char *url);
extern void bsEvent(uintptr_t tab, char *name, char *detail, int back, int forward);
extern void bsResult(uintptr_t request, char *value);
