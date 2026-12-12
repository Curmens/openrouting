package main

import "testing"

func TestPathFromOutput(t *testing.T) {
	if got := pathFromOutput("junk__OR_PATH__/a:/b__OR_PATH__more"); got != "/a:/b" {
		t.Fatalf("pathFromOutput with markers = %q, want /a:/b", got)
	}
	if got := pathFromOutput("no markers"); got != "" {
		t.Fatalf("pathFromOutput without markers = %q, want empty", got)
	}
}
