package awl

import (
	"context"
	"flag"
	"fmt"
)

type semanticRefreshResponse struct {
	Status   string              `json:"status"`
	Project  string              `json:"project"`
	Revision string              `json:"revision"`
	Lexical  indexStatus         `json:"lexical"`
	Semantic semanticIndexStatus `json:"semantic"`
}

func (c *cli) commandIndex(fs *flag.FlagSet, args []string) int {
	fs.BoolVar(&c.jsonOut, "json", false, "machine-readable response")
	refresh := fs.Bool("refresh", false, "refresh derived index from local Git")
	rebuild := fs.Bool("rebuild", false, "force full rebuild of a recognized index")
	semantic := fs.Bool("semantic", false, "also build the explicitly opted-in semantic index")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *rebuild && !*refresh || *semantic && !*refresh {
		return c.emitError(fail("USAGE", "index accepts --refresh, optional --rebuild with --refresh, and --semantic with --refresh"))
	}
	p, err := resolve(c.explicit)
	if err != nil {
		return c.emitError(err)
	}
	if *semantic {
		ctx, cancel := semanticOperationContext(semanticModelProvisionTimeout)
		defer cancel()
		ctx = withProgress(ctx, c.stderr)
		model, err := openGraniteSemanticModel(ctx)
		if err != nil {
			return c.emitError(semanticRefreshError(ctx, err))
		}
		defer func() {
			if err := model.close(); err != nil {
				fmt.Fprintf(c.stderr, "close Granite model: %v\n", err)
			}
		}()
		lexical, err := inspectSearchIndex(ctx, p, true, *rebuild)
		if err != nil {
			return c.emitError(semanticRefreshError(ctx, err))
		}
		semantic, err := refreshSemanticIndex(ctx, p, model.profile, model.embed, *rebuild)
		if err != nil {
			return c.emitError(semanticRefreshError(ctx, err))
		}
		response := semanticRefreshResponse{
			Status: semantic.Status, Project: p.Slug, Revision: semantic.Revision,
			Lexical: lexical, Semantic: semantic,
		}
		if c.jsonOut {
			return c.encode(response)
		}
		if _, err := fmt.Fprintf(c.stdout, "project: %q\nstatus: %s\nrevision: %s\nlexical_status: %s\nlexical_sections: %d\nsemantic_status: %s\nsemantic_profile: %s\nsemantic_passages: %d\nsemantic_rebuilt: %t\n", response.Project, response.Status, response.Revision, lexical.Status, lexical.Sections, semantic.Status, semantic.ProfileID, semantic.Passages, semantic.Rebuilt); err != nil {
			return 4
		}
		return 0
	}
	status, err := inspectSearchIndex(withProgress(context.Background(), c.stderr), p, *refresh, *rebuild)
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
