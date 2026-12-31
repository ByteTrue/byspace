//go:build headless

package main

import "testing"

func TestHeadlessEntryPoint(t *testing.T) {
	if runDesktop != nil {
		t.Fatal("headless binary would launch a desktop without desktop assets")
	}
}
