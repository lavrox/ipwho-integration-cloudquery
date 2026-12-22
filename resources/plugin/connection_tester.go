package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudquery/plugin-sdk/v4/plugin"
	"github.com/lavrox/ipwho-integration-cloudquery/client"
	"github.com/lavrox/ipwho-integration-cloudquery/internal/ipwho"
	"github.com/rs/zerolog"
)

const (
	codeInvalidSpec        = "INVALID_SPEC"
	codeInvalidCredentials = "INVALID_CREDENTIALS"
	codeConnectionFailed   = "CONNECTION_FAILED"
)

func connectionTester(newClient func(key string) (*ipwho.Client, error)) plugin.ConnectionTester {
	return func(ctx context.Context, _ zerolog.Logger, specBytes []byte) error {
		var s client.Spec
		dec := json.NewDecoder(bytes.NewReader(specBytes))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return plugin.NewTestConnError(codeInvalidSpec, fmt.Errorf("failed to unmarshal spec: %w", err))
		}
		s.SetDefaults()
		if err := s.Validate(); err != nil {
			return plugin.NewTestConnError(codeInvalidSpec, fmt.Errorf("failed to validate spec: %w", err))
		}
		c, err := newClient(s.APIKey)
		if err != nil {
			return plugin.NewTestConnError(codeConnectionFailed, err)
		}
		// one real lookup of the first listed address proves key, network and address
		if _, err := c.Lookup(ctx, s.IPs[0]); err != nil {
			var apiErr *ipwho.APIError
			switch {
			case errors.As(err, &apiErr) && apiErr.IsNotFound():
				// the API checks the key before the address (a bad key with a reserved
				// address answers 401, checked 22 Dec 2026), so a documented 404 means the
				// key was accepted and there is just no data for this address. A sync skips
				// such an address with a warning, so the test passes too.
				return nil
			case errors.As(err, &apiErr) && apiErr.IsInvalidKey():
				return plugin.NewTestConnError(codeInvalidCredentials, err)
			default:
				return plugin.NewTestConnError(codeConnectionFailed, err)
			}
		}
		return nil
	}
}

func defaultClientFn(key string) (*ipwho.Client, error) { return ipwho.NewClient(key) }
