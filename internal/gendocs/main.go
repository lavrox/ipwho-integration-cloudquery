// Command gendocs writes docs/tables/ipwho_ips.md from the table definition, so the
// documentation cannot drift from the columns the plugin really syncs.
//
//	go run ./internal/gendocs docs/tables
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lavrox/ipwho-integration-cloudquery/resources/plugin"
)

func main() {
	dir := "docs/tables"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	for _, t := range plugin.GetTables() {
		var b strings.Builder
		fmt.Fprintf(&b, "# Table: %s\n\n%s\n\nThe primary key is `ip`. Every IPWho.org column except `ip` is NULL when the API has no value for the address (for example `region` and `city`). The `_cq_*` columns are added by CloudQuery.\n\n", t.Name, t.Description)
		b.WriteString("| Name | Type | Description |\n| --- | --- | --- |\n")
		for _, c := range t.Columns {
			name := "`" + c.Name + "`"
			if c.PrimaryKey {
				name += " (PK)"
			}
			fmt.Fprintf(&b, "| %s | `%s` | %s |\n", name, c.Type, c.Description)
		}
		if err := os.WriteFile(filepath.Join(dir, t.Name+".md"), []byte(b.String()), 0o644); err != nil {
			panic(err)
		}
	}
}
