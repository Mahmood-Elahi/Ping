package main

import (
	"strings"
	"testing"
)

func TestProjection(t *testing.T) {
	const rows = `{"type":"company","v":1,"name":"ACME","status":"failed","extra":"private"}
{"type":"company","v":1,"name":"private","status":"failed"}
{"type":"stage","v":1,"stage":"private","status":"started"}
{"type":"source_failure","v":1,"name":"ACME","evidence":{"adapter":"workday","stage":"listing","detail":"http_failure","http":"private"}}
`
	for _, suffix := range []string{"", "private\n", strings.Repeat("private", 1000)} {
		var b strings.Builder
		err := render(strings.NewReader(rows+suffix), &b, map[string]string{"ACME": "workday"})
		if (err == nil) != (suffix == "") || strings.Contains(b.String(), "private") || strings.Count(b.String(), "Ping report") != 2 {
			t.Fatal(err, b.String())
		}
	}
}
