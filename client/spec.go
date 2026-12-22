package client

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
)

// APIKeyEnvVar is read when the spec has no api_key.
const APIKeyEnvVar = "IPWHO_API_KEY"

type Spec struct {
	// IPs is the list of IPv4 / IPv6 addresses to look up. One row per address.
	IPs []string `json:"ips"`
	// APIKey is the IPWho.org API key. Normally written as "${IPWHO_API_KEY}",
	// which the CloudQuery CLI fills in from the environment.
	APIKey string `json:"api_key,omitempty"`
	// Concurrency is the number of lookups in flight at once.
	Concurrency int `json:"concurrency,omitempty"`
}

// String redacts the key so a spec that is printed by mistake does not leak it.
func (s Spec) String() string {
	key := ""
	if s.APIKey != "" {
		key = "***"
	}
	return fmt.Sprintf("Spec{IPs: %d, APIKey: %q, Concurrency: %d}", len(s.IPs), key, s.Concurrency)
}

func (s Spec) GoString() string { return s.String() }

func (s *Spec) SetDefaults() {
	if s.Concurrency == 0 {
		s.Concurrency = 4
	}
	if strings.TrimSpace(s.APIKey) == "" {
		s.APIKey = os.Getenv(APIKeyEnvVar)
	}
	s.APIKey = strings.TrimSpace(s.APIKey)
}

// Validate checks the spec and rewrites IPs to their canonical, de-duplicated form.
func (s *Spec) Validate() error {
	if len(s.IPs) == 0 {
		return errors.New("ips: list at least one IP address")
	}
	if s.APIKey == "" {
		return fmt.Errorf("api_key: set api_key (for example \"${%s}\") or the %s environment variable", APIKeyEnvVar, APIKeyEnvVar)
	}
	if s.Concurrency < 1 || s.Concurrency > 50 {
		return errors.New("concurrency: must be between 1 and 50")
	}
	seen := make(map[string]struct{}, len(s.IPs))
	out := make([]string, 0, len(s.IPs))
	for i, raw := range s.IPs {
		a, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("ips[%d] is not a valid IPv4 or IPv6 address", i)
		}
		if a.Zone() != "" {
			return fmt.Errorf("ips[%d] must not have an IPv6 zone", i)
		}
		a = a.Unmap()
		key := a.String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	s.IPs = out
	return nil
}
