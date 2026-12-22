package client

import (
	"errors"
	"fmt"
	"sync"

	"github.com/cloudquery/plugin-sdk/v4/schema"
	"github.com/lavrox/ipwho-integration-cloudquery/internal/ipwho"
	"github.com/rs/zerolog"
)

// maxReported is how many individual failures the final error lists.
const maxReported = 10

type Client struct {
	Logger zerolog.Logger
	Spec   Spec
	IPWho  *ipwho.Client

	mu       sync.Mutex
	failures []error
	stop     string
}

func (*Client) ID() string { return "ipwho" }

func New(logger zerolog.Logger, spec Spec, api *ipwho.Client) *Client {
	return &Client{Logger: logger, Spec: spec, IPWho: api}
}

var _ schema.ClientMeta = (*Client)(nil)

// RecordFailure remembers a failed lookup so Sync can end with an error even
// though the scheduler only logs resolver errors.
func (c *Client) RecordFailure(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failures = append(c.failures, err)
}

// SetStopReason records why the run was stopped early. Only the first reason is kept.
func (c *Client) SetStopReason(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop == "" {
		c.stop = reason
	}
}

// FailedCount is the number of failed lookups.
func (c *Client) FailedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.failures)
}

// Err returns nil when every lookup worked, otherwise one error that lists the
// first few failures, how many more there were, and why the run stopped early.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.failures) == 0 && c.stop == "" {
		return nil
	}
	errs := append([]error(nil), c.failures...)
	if len(errs) > maxReported {
		errs = append(errs[:maxReported], fmt.Errorf("… and %d more", len(c.failures)-maxReported))
	}
	if c.stop != "" {
		errs = append(errs, errors.New(c.stop))
	}
	return errors.Join(errs...)
}
