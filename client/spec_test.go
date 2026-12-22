package client

import (
	"fmt"
	"strings"
	"testing"
)

func TestValidateCanonicalisesAndDedupes(t *testing.T) {
	s := Spec{IPs: []string{" 76.102.11.203 ", "76.102.11.203", "::ffff:1.1.1.1", "2001:DB8::1", "2001:db8:0:0:0:0:0:1"}, APIKey: "k"}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	want := []string{"76.102.11.203", "1.1.1.1", "2001:db8::1"}
	if strings.Join(s.IPs, ",") != strings.Join(want, ",") {
		t.Fatalf("ips = %v, want %v", s.IPs, want)
	}
	if s.Concurrency != 4 {
		t.Fatalf("default concurrency = %d", s.Concurrency)
	}
}

func TestValidateErrors(t *testing.T) {
	for name, s := range map[string]Spec{
		"no ips":         {APIKey: "k"},
		"bad ip":         {IPs: []string{"not-an-ip"}, APIKey: "k"},
		"zone":           {IPs: []string{"fe80::1%eth0"}, APIKey: "k"},
		"cidr":           {IPs: []string{"10.0.0.0/8"}, APIKey: "k"},
		"no key":         {IPs: []string{"1.1.1.1"}},
		"too concurrent": {IPs: []string{"1.1.1.1"}, APIKey: "k", Concurrency: 51},
		"negative":       {IPs: []string{"1.1.1.1"}, APIKey: "k", Concurrency: -1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(APIKeyEnvVar, "")
			s := s
			s.SetDefaults()
			if err := s.Validate(); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestErrorsDoNotEchoTheEntry(t *testing.T) {
	s := Spec{IPs: []string{"dummy-pasted-key-by-mistake"}, APIKey: "k"}
	err := s.Validate()
	if err == nil || strings.Contains(err.Error(), "dummy-pasted") {
		t.Fatalf("error = %v", err)
	}
}

func TestKeyFromEnvironment(t *testing.T) {
	t.Setenv(APIKeyEnvVar, "  env-key\n")
	s := Spec{IPs: []string{"1.1.1.1"}}
	s.SetDefaults()
	if s.APIKey != "env-key" {
		t.Fatalf("key = %q", s.APIKey)
	}
	// an explicit key wins
	s = Spec{IPs: []string{"1.1.1.1"}, APIKey: "spec-key"}
	s.SetDefaults()
	if s.APIKey != "spec-key" {
		t.Fatalf("key = %q", s.APIKey)
	}
}

func TestSpecNeverPrintsKey(t *testing.T) {
	s := Spec{IPs: []string{"1.1.1.1"}, APIKey: "dummy-secret-value"}
	for _, out := range []string{fmt.Sprint(s), fmt.Sprintf("%v", s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s), fmt.Sprintf("%v", &s)} {
		if strings.Contains(out, "secret") {
			t.Fatalf("key printed: %s", out)
		}
	}
}
