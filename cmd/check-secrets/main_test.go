package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestNoValues(t *testing.T) {
	var w bytes.Buffer
	for name, re := range patterns {
		example := map[string]string{"google_api_key": "AIza", "github_token": "ghp_", "aws_access_key": "AKIA", "slack_token": "xoxb-", "openai_key": "sk-", "tavily_key": "tvly-", "oauth_access_token": "ya29."}[name] + strings.Repeat("A", 25)
		switch name {
		case "private_key":
			example = "-----BEGIN " + "PRIVATE KEY-----"
		case "jwt":
			example = "eyJ" + example + "." + example + "." + example
		case "credentialed_url":
			example = "https://" + "user:" + example + "@example.invalid"
		}
		if !re.MatchString(example) || !inspect(&w, "::x\n", []byte(example)) || strings.Contains(w.String(), example) || strings.Contains(w.String(), "::") {
			t.Fatal(name)
		}
		if inspect(&w, "binary", []byte("\x00"+example)) {
			t.Fatal("binary")
		}
	}
}
