package frontdesk

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/browser-use/factory/jobs/frontdesk-service/lib/issues"
)

func runIssuesImport(ctx context.Context, home string, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("issues import", flag.ContinueOnError)
	flags.SetOutput(out)
	from := flags.String("from", "", "dashboard export origin")
	tokenFile := flags.String("token-file", filepath.Join(home, ".config", "factory", "token"), "export bearer token file")
	dryRun := flags.Bool("dry-run", false, "validate every row but roll back all changes")
	replace := flags.Bool("replace", false, "replace all eight issue and deploy tables atomically")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *from == "" {
		return errors.New("issues import requires --from and accepts no positional arguments")
	}
	token, err := readKey(*tokenFile)
	if err != nil {
		return fmt.Errorf("read export token file: %w", err)
	}
	db, err := openTasksWriter(tasksDB(home))
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := issues.EnsureSchema(ctx, db); err != nil {
		return err
	}
	counts, err := issues.New(db, db).Import(ctx, &http.Client{Timeout: 15 * time.Minute}, *from, token, *replace, *dryRun)
	for _, count := range counts {
		_, _ = fmt.Fprintf(out, "%s: read=%d written=%d\n", count.Table, count.Read, count.Written)
	}
	if err == nil && *dryRun {
		_, _ = fmt.Fprintln(out, "Dry run: all rows validated and rolled back.")
	}
	return err
}
