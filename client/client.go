package client

import (
	"sync"

	"github.com/cloudquery/plugin-sdk/v4/schema"
	"github.com/lavrox/ipwho-integration-cloudquery/internal/ipwho"
	"github.com/rs/zerolog"
)

type Client struct {
	Logger zerolog.Logger
	Spec   Spec
	IPWho  *ipwho.Client

	mu     sync.Mutex
	errors []error
}

func (*Client) ID() string { return "ipwho" }

func New(logger zerolog.Logger, spec Spec, api *ipwho.Client) *Client {
	return &Client{Logger: logger, Spec: spec, IPWho: api}
}

var _ schema.ClientMeta = (*Client)(nil)

// RecordError remembers a lookup failure so Sync can end with an error even
// though the scheduler only logs resolver errors.
func (c *Client) RecordError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.errors = append(c.errors, err)
}

// Errors returns every recorded lookup failure.
func (c *Client) Errors() []error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]error(nil), c.errors...)
}
