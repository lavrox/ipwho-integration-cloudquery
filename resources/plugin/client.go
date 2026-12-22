package plugin

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudquery/plugin-sdk/v4/message"
	"github.com/cloudquery/plugin-sdk/v4/plugin"
	"github.com/cloudquery/plugin-sdk/v4/scheduler"
	"github.com/cloudquery/plugin-sdk/v4/schema"
	"github.com/lavrox/ipwho-integration-cloudquery/client"
	"github.com/lavrox/ipwho-integration-cloudquery/internal/ipwho"
	"github.com/lavrox/ipwho-integration-cloudquery/resources/services"
	"github.com/rs/zerolog"
)

//go:embed schema.json
var specSchema string

type Client struct {
	logger    zerolog.Logger
	config    client.Spec
	tables    schema.Tables
	scheduler *scheduler.Scheduler
	api       *ipwho.Client

	plugin.UnimplementedDestination
}

func (c *Client) Logger() *zerolog.Logger { return &c.logger }

// String and GoString keep the API key out of anything that prints the client.
func (c *Client) String() string   { return "ipwho source client" }
func (c *Client) GoString() string { return c.String() }

func (c *Client) Sync(ctx context.Context, options plugin.SyncOptions, res chan<- message.SyncMessage) error {
	tt, err := c.tables.FilterDfs(options.Tables, options.SkipTables, options.SkipDependentTables)
	if err != nil {
		return err
	}
	schedulerClient := client.New(c.logger, c.config, c.api)
	opts := []scheduler.SyncOption{scheduler.WithSyncDeterministicCQID(options.DeterministicCQID)}
	if options.Shard != nil {
		opts = append(opts, scheduler.WithShard(options.Shard.Num, options.Shard.Total))
	}
	if err := c.scheduler.Sync(ctx, schedulerClient, tt, res, opts...); err != nil {
		return fmt.Errorf("failed to sync: %w", err)
	}
	// the scheduler only logs resolver errors; surface failed lookups here so the run exits with an error
	if errs := schedulerClient.Errors(); len(errs) > 0 {
		return fmt.Errorf("sync finished with %d failed lookup(s): %w", len(errs), errors.Join(errs...))
	}
	return nil
}

func (c *Client) Tables(_ context.Context, options plugin.TableOptions) (schema.Tables, error) {
	return c.tables.FilterDfs(options.Tables, options.SkipTables, options.SkipDependentTables)
}

func (*Client) Close(_ context.Context) error { return nil }

func Configure(_ context.Context, logger zerolog.Logger, specBytes []byte, opts plugin.NewClientOptions) (plugin.Client, error) {
	logger = logger.With().Str("module", "ipwho").Logger()
	if opts.NoConnection {
		return &Client{logger: logger, tables: GetTables()}, nil
	}

	var config client.Spec
	dec := json.NewDecoder(bytes.NewReader(specBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal spec: %w", err)
	}
	config.SetDefaults()
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("failed to validate spec: %w", err)
	}
	api, err := ipwho.NewClient(config.APIKey)
	if err != nil {
		return nil, err
	}
	return &Client{
		logger: logger,
		config: config,
		api:    api,
		scheduler: scheduler.NewScheduler(
			scheduler.WithLogger(logger),
			scheduler.WithConcurrency(config.Concurrency),
			scheduler.WithInvocationID(opts.InvocationID),
		),
		tables: GetTables(),
	}, nil
}

// GetTables returns the plugin's tables with the internal _cq_* columns added.
func GetTables() schema.Tables {
	tables := schema.Tables{services.IPsTable()}
	for _, t := range tables {
		schema.AddCqIDs(t)
	}
	return tables
}
