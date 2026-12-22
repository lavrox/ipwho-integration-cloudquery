// Package plugin holds the identity of the plugin. Version is set at build time
// (the CloudQuery "package" command passes it with -ldflags).
package plugin

var (
	Name = "ipwho"
	Kind = "source"
	// Team is the CloudQuery Hub team that will own the plugin. It must match the
	// team created on the Hub before publishing.
	Team    = "lavrox"
	Version = "development"
)
