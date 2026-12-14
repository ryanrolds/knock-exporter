package main

import "testing"

func TestParseEnvironments(t *testing.T) {
	env := map[string]string{
		"KNOCK_WEBHOOK_SECRET":  "single",
		"KNOCK_WEBHOOK_SECRETS": "development=dev-secret, production=prod=secret",
	}

	got, err := parseEnvironments(func(key string) string { return env[key] })
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"default": "single", "development": "dev-secret", "production": "prod=secret"}
	if len(got) != len(want) {
		t.Fatalf("got %d environments, want %d", len(got), len(want))
	}

	for _, environment := range got {
		if want[environment.Name] != environment.Secret {
			t.Errorf("%s: got secret %q, want %q", environment.Name, environment.Secret, want[environment.Name])
		}
	}

	if _, err := parseEnvironments(func(string) string { return "" }); err == nil {
		t.Error("no secrets: want an error")
	}

	if _, err := parseEnvironments(func(string) string { return "no-equals" }); err == nil {
		t.Error("malformed pair: want an error")
	}
}
