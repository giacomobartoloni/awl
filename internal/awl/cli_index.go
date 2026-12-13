package awl

import (
	"flag"
	"fmt"
)

func (c *cli) commandIndex(fs *flag.FlagSet, args []string) int {
	fs.BoolVar(&c.jsonOut, "json", false, "machine-readable response")
	refresh := fs.Bool("refresh", false, "refresh derived index from local Git")
	rebuild := fs.Bool("rebuild", false, "force full rebuild of a recognized index")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *rebuild && !*refresh {
		return c.emitError(fail("USAGE", "index accepts --refresh, optional --rebuild with --refresh, and --json"))
	}
	p, err := resolve(c.explicit)
	if err != nil {
		return c.emitError(err)
	}
	status, err := inspectSearchIndex(p, *refresh, *rebuild)
	if err != nil {
		return c.emitError(err)
	}
	if c.jsonOut {
		return c.encode(status)
	}
	if _, err := fmt.Fprintf(c.stdout, "project: %q\nstatus: %s\nrevision: %s\ndocument_fingerprint: %s\nindexed_fingerprint: %s\nindexed_revision: %s\nsections: %d\nrebuilt: %t\ngraph_truncated: %t\nunresolved_links: %d\n", status.Project, status.Status, status.Revision, status.Fingerprint, status.Indexed, status.BuiltAt, status.Sections, status.Rebuilt, status.GraphTruncated, status.UnresolvedLinks); err != nil {
		return 4
	}
	return 0
}
