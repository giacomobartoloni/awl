package awl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

type semanticGitNode struct {
	files map[string]string
	dirs  map[string]*semanticGitNode
}

func semanticProject(t *testing.T, files map[string]string) (project, string) {
	t.Helper()
	root := t.TempDir()
	p := project{Common: root, GitDir: filepath.Join(root, "store.git"), Slug: "synthetic"}
	if err := os.Mkdir(filepath.Join(root, "awl"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := git("", nil, nil, "init", "--bare", p.GitDir); err != nil {
		t.Fatal(err)
	}
	commit := commitSemanticFiles(t, p, "", files)
	return p, commit
}

func commitSemanticFiles(t *testing.T, p project, parent string, files map[string]string) string {
	t.Helper()
	root := &semanticGitNode{files: map[string]string{}, dirs: map[string]*semanticGitNode{}}
	for path, content := range files {
		parts := strings.Split(path, "/")
		node := root
		for _, part := range parts[:len(parts)-1] {
			child := node.dirs[part]
			if child == nil {
				child = &semanticGitNode{files: map[string]string{}, dirs: map[string]*semanticGitNode{}}
				node.dirs[part] = child
			}
			node = child
		}
		oid, err := gitText(p.GitDir, nil, []byte(content), "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		node.files[parts[len(parts)-1]] = oid
	}
	var buildTree func(*semanticGitNode) string
	buildTree = func(node *semanticGitNode) string {
		names := make([]string, 0, len(node.files)+len(node.dirs))
		for name := range node.files {
			names = append(names, name)
		}
		for name := range node.dirs {
			names = append(names, name)
		}
		sort.Strings(names)
		var entries strings.Builder
		for _, name := range names {
			if child := node.dirs[name]; child != nil {
				oid := buildTree(child)
				fmt.Fprintf(&entries, "040000 tree %s\t%s\x00", oid, name)
			} else {
				fmt.Fprintf(&entries, "100644 blob %s\t%s\x00", node.files[name], name)
			}
		}
		tree, err := gitText(p.GitDir, nil, []byte(entries.String()), "mktree", "-z")
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}
	tree := buildTree(root)
	args := []string{"-c", "user.name=Semantic Fixture", "-c", "user.email=semantic@example.invalid", "commit-tree"}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	args = append(args, tree)
	commit, err := gitText(p.GitDir, nil, []byte("semantic fixture\n"), args...)
	if err != nil {
		t.Fatal(err)
	}
	if parent == "" {
		_, err = gitText(p.GitDir, nil, nil, "update-ref", managedRef, commit)
	} else {
		_, err = gitText(p.GitDir, nil, nil, "update-ref", managedRef, commit, parent)
	}
	if err != nil {
		t.Fatal(err)
	}
	return commit
}

func syntheticProfile() semanticProfile {
	digest := sha256.Sum256([]byte("synthetic-v1"))
	return semanticProfile{
		Model: "synthetic/test-encoder", Revision: "fixture-v1", ArtifactDigest: "sha256:" + hex.EncodeToString(digest[:]),
		TokenizerImplementation: "fixture/tokenizer-v1",
		Preprocessing:           "raw-markdown-v1", Dimension: 2, Encoding: "float32-le",
		Pooling: "fixture", Normalized: true, Metric: "cosine",
	}
}

func semanticFixtureEmbedder(ctx context.Context, passages []string) ([][]float32, error) {
	vectors := make([][]float32, len(passages))
	for i, passage := range passages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.Contains(passage, "semantic-alpha") || strings.Contains(passage, "semantic-target") {
			vectors[i] = []float32{1, 0}
		} else if strings.Contains(passage, "semantic-beta") {
			vectors[i] = []float32{0, 1}
		} else {
			vectors[i] = []float32{float32(math.Sqrt(0.5)), float32(math.Sqrt(0.5))}
		}
	}
	return vectors, nil
}

func buildLexicalIndex(t *testing.T, p project) indexStatus {
	t.Helper()
	status, err := inspectSearchIndex(context.Background(), p, true, false)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func TestSemanticGitSQLiteSearchAndHybridEvidence(t *testing.T) {
	files := map[string]string{
		"Notes/a.md":        "# Alpha\n\nsemantic-alpha evidence\nSee [related](rel.md).\n",
		"Notes/z-tie.md":    "# Another Alpha\n\nsemantic-alpha tie\n",
		"Notes/b.md":        "# Beta\n\nsemantic-beta evidence\n",
		"Notes/rel.md":      "# Related\n\nrelated body\n",
		"NotesExtra/out.md": "# Outside\n\nsemantic-alpha outside\n",
	}
	p, initial := semanticProject(t, files)
	lexical := buildLexicalIndex(t, p)
	terms, err := compileSearchTerms([]string{"semantic-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	before, err := persistentFTSSearch(p, "Notes", []string{"semantic-alpha"}, terms, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	beforeContext := assembleSearchContext(before, 4096)

	profile := syntheticProfile()
	built, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false)
	if err != nil || built.Status != "current" || !built.Rebuilt || built.Fingerprint != lexical.Fingerprint {
		t.Fatalf("semantic refresh: %+v err=%v", built, err)
	}
	status, err := inspectSemanticIndex(context.Background(), p, profile)
	if err != nil || status.Status != "current" || status.Passages != 5 {
		t.Fatalf("semantic checkpoint: %+v err=%v", status, err)
	}
	got, err := searchSemantic(context.Background(), p, "Notes", profile, fixedQuery([]float32{1, 0}), 10)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != initial || got.Truncated || len(got.Matches) != 4 {
		t.Fatalf("unexpected scoped semantic result: %+v", got)
	}
	wantPaths := []string{"Notes/a.md", "Notes/z-tie.md", "Notes/rel.md", "Notes/b.md"}
	for i, want := range wantPaths {
		if got.Matches[i].Path != want {
			t.Fatalf("rank %d path=%q want=%q: %+v", i, got.Matches[i].Path, want, got.Matches)
		}
	}
	if got.Matches[0].SemanticDistance == nil || math.Abs(*got.Matches[0].SemanticDistance) > 1e-6 {
		t.Fatalf("exact cosine hit has wrong distance: %+v", got.Matches[0])
	}
	if math.Abs(*got.Matches[3].SemanticDistance-1) > 1e-6 {
		t.Fatalf("orthogonal vector distance=%v", *got.Matches[3].SemanticDistance)
	}
	for _, hit := range got.Matches {
		if hit.Path == "NotesExtra/out.md" {
			t.Fatal("directory boundary admitted NotesExtra")
		}
		if hit.Section == nil || len(hit.Section.Headings) == 0 || hit.Excerpt == "" {
			t.Fatalf("passage lost source heading or evidence: %+v", hit)
		}
	}

	// Each search opens the persistent database anew and rehydrates the same
	// original Git spans. Semantic tables do not alter FTS output or context.
	reopened, err := searchSemantic(context.Background(), p, "Notes", profile, fixedQuery([]float32{1, 0}), 10)
	if err != nil || !reflect.DeepEqual(got, reopened) {
		t.Fatalf("reopened semantic search differs: err=%v", err)
	}
	after, err := persistentFTSSearch(p, "Notes", []string{"semantic-alpha"}, terms, 10, false)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("semantic refresh changed lexical hits: before=%+v after=%+v err=%v", before, after, err)
	}
	if assembled := assembleSearchContext(after, 4096); !reflect.DeepEqual(beforeContext, assembled) {
		t.Fatalf("semantic refresh changed lexical context: before=%+v after=%+v", beforeContext, assembled)
	}

	hybrid, err := hybridSearch(context.Background(), p, "Notes", []string{"semantic-alpha"}, terms, profile, fixedQuery([]float32{1, 0}), 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if hybrid.RankingMode != "reciprocal-rank-fusion" || len(hybrid.Matches) != 2 || hybrid.Related == nil || len(hybrid.Related.Items) != 1 || hybrid.Related.Items[0].Path != "Notes/rel.md" {
		t.Fatalf("hybrid fusion/graph result: %+v", hybrid)
	}
	assembled := assembleSearchContext(hybrid, 4096)
	if assembled.Included == 0 || !strings.Contains(assembled.Context, "semantic-alpha evidence") || !strings.Contains(assembled.Context, "related body") {
		t.Fatalf("hybrid context did not reuse original evidence: %+v", assembled)
	}

	// An audit-only commit changes Git revision but not the document snapshot.
	audit := commitSemanticFiles(t, p, initial, files)
	current, err := inspectSemanticIndex(context.Background(), p, profile)
	if err != nil || current.Status != "current" || current.Fingerprint != built.Fingerprint || current.Revision != audit {
		t.Fatalf("audit-only revision invalidated semantic index: %+v err=%v", current, err)
	}
}

func TestHybridSemanticPassageDoesNotInheritLexicalExcerptProvenance(t *testing.T) {
	content := "# Shared\n\nlexical-needle appears only in the first passage.\n\n" +
		strings.Repeat("neutral filler keeps the later passage separate\n", 70) +
		"\nsemantic-target appears only in the later passage.\n"
	p, _ := semanticProject(t, map[string]string{"Notes/shared.md": content})
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	if _, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false); err != nil {
		t.Fatal(err)
	}
	terms, err := compileSearchTerms([]string{"lexical-needle"})
	if err != nil {
		t.Fatal(err)
	}
	lexical, err := persistentFTSSearch(p, "Notes", []string{"lexical-needle"}, terms, 10, false)
	if err != nil || len(lexical.Matches) != 1 {
		t.Fatalf("lexical fixture: %+v err=%v", lexical, err)
	}
	semantic, err := searchSemantic(context.Background(), p, "Notes", profile, fixedQuery([]float32{1, 0}), 10)
	if err != nil || len(semantic.Matches) != 1 {
		t.Fatalf("semantic fixture: %+v err=%v", semantic, err)
	}
	if lexical.Matches[0].Excerpt == semantic.Matches[0].Excerpt ||
		!strings.Contains(lexical.Matches[0].Excerpt, "lexical-needle") ||
		strings.Contains(semantic.Matches[0].Excerpt, "lexical-needle") ||
		!strings.Contains(semantic.Matches[0].Excerpt, "semantic-target") {
		t.Fatalf("fixture excerpts are not distinct source spans: lexical=%+v semantic=%+v", lexical.Matches[0], semantic.Matches[0])
	}
	lexicalStart := strings.Index(content, lexical.Matches[0].Excerpt)
	semanticStart, semanticEnd := semantic.Matches[0].passageStartByte, semantic.Matches[0].passageEndByte
	if lexicalStart < 0 || semanticEnd > len(content) ||
		lexicalStart+len(lexical.Matches[0].Excerpt) > semanticStart && semanticEnd > lexicalStart {
		t.Fatalf("fixture source ranges overlap: lexical start=%d semantic range=[%d,%d)", lexicalStart, semanticStart, semanticEnd)
	}

	hybrid, err := hybridSearch(context.Background(), p, "Notes", []string{"lexical-needle"}, terms, profile, fixedQuery([]float32{1, 0}), 10, false)
	if err != nil || len(hybrid.Matches) != 1 {
		t.Fatalf("hybrid search: %+v err=%v", hybrid, err)
	}
	got := hybrid.Matches[0]
	if got.Excerpt != semantic.Matches[0].Excerpt || got.FTSAnchor != "" || got.MatchedTerms != 0 || got.BM25 == nil {
		t.Fatalf("hybrid evidence inherited provenance from a different excerpt or lost its section score: %+v", got)
	}
}

func TestHybridTruncatedIncludesCandidatesDiscardedAfterFusion(t *testing.T) {
	files := map[string]string{
		"Notes/a-lexical.md":  "# Lexical\n\nlexical-needle only\n",
		"Notes/b-semantic.md": "# Semantic\n\nsemantic-target only\n",
	}
	p, _ := semanticProject(t, files)
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	if _, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false); err != nil {
		t.Fatal(err)
	}
	terms, err := compileSearchTerms([]string{"lexical-needle"})
	if err != nil {
		t.Fatal(err)
	}
	lexical, err := persistentFTSSearch(p, "Notes", []string{"lexical-needle"}, terms, 2, false)
	if err != nil || lexical.Truncated || len(lexical.Matches) != 1 {
		t.Fatalf("lexical arm should be complete: %+v err=%v", lexical, err)
	}
	semantic, err := searchSemantic(context.Background(), p, "Notes", profile, fixedQuery([]float32{1, 0}), 2)
	if err != nil || semantic.Truncated || len(semantic.Matches) != 2 {
		t.Fatalf("semantic arm should be complete: %+v err=%v", semantic, err)
	}
	if semantic.Matches[0].Path != "Notes/b-semantic.md" {
		t.Fatalf("semantic arm did not contribute the distinct section: %+v", semantic.Matches)
	}

	hybrid, err := hybridSearch(context.Background(), p, "Notes", []string{"lexical-needle"}, terms, profile, fixedQuery([]float32{1, 0}), 1, false)
	if err != nil || len(hybrid.Matches) != 1 {
		t.Fatalf("hybrid search: %+v err=%v", hybrid, err)
	}
	if !hybrid.Truncated || hybrid.Matches[0].Path != "Notes/a-lexical.md" {
		t.Fatalf("hybrid page discarded a fused candidate without reporting truncation: %+v", hybrid)
	}
}

func TestSemanticPassageSourceOffsetsAndBounds(t *testing.T) {
	var filler strings.Builder
	for i := 0; i < 240; i++ {
		fmt.Fprintf(&filler, "plain line %04d\n", i)
	}
	body := "# Unicode\n\n🧠 marker\n" + filler.String() + "\nsemantic-target α\n"
	p, _ := semanticProject(t, map[string]string{"Notes/unicode.md": body})
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	if _, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false); err != nil {
		t.Fatal(err)
	}
	got, err := searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{1, 0}), 1)
	if err != nil || len(got.Matches) != 1 {
		t.Fatalf("semantic Unicode query: %+v err=%v", got, err)
	}
	hit := got.Matches[0]
	if !strings.Contains(hit.Excerpt, "semantic-target α") || len(hit.Excerpt) > maxSemanticPassageBytes {
		t.Fatalf("query did not anchor the winning bounded passage: %+v", hit)
	}
	if got := strings.Index(body, hit.Excerpt); got != hit.passageStartByte {
		t.Fatalf("passage start byte=%d source substring=%d", hit.passageStartByte, got)
	}
	if hit.passageStartByte <= utf8.RuneCountInString(body[:hit.passageStartByte]) {
		t.Fatal("source passage offsets appear to count runes instead of original UTF-8 bytes")
	}
	if body[hit.passageStartByte:hit.passageEndByte] != hit.Excerpt || hit.sectionIdentity.startByte != 0 || hit.sectionIdentity.endByte != len(body) {
		t.Fatalf("rehydrated byte interval is not the original section/passage: %+v", hit)
	}

	longLine := "# Long line\n\n" + strings.Repeat("🧠é", 1410) + " semantic-target α\r\n"
	commit := headForSemanticTest(t, p)
	commitSemanticFiles(t, p, commit, map[string]string{"Notes/unicode.md": longLine})
	_, err = refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, true)
	if err != nil {
		t.Fatalf("overlong UTF-8 line could not be indexed: %v", err)
	}
	got, err = searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{1, 0}), 1)
	if err != nil || len(got.Matches) != 1 {
		t.Fatalf("long-line query: %+v err=%v", got, err)
	}
	hit = got.Matches[0]
	if !strings.Contains(hit.Excerpt, "semantic-target α") || !utf8.ValidString(hit.Excerpt) || len(hit.Excerpt) > maxSemanticPassageBytes ||
		longLine[hit.passageStartByte:hit.passageEndByte] != hit.Excerpt || hit.Line != 3 ||
		hit.ExcerptStartByte != hit.passageStartByte-strings.LastIndexByte(longLine[:hit.passageStartByte], '\n') {
		t.Fatalf("long-line excerpt lost exact source evidence: %+v", hit)
	}
}

func TestSemanticFragmentsCoverOriginalUTF8(t *testing.T) {
	body := "first\r\n" + strings.Repeat("🧠é", 1410) + "\r\nlast\n"
	ranges, err := semanticPassageRanges(context.Background(), body, 0, len(body))
	if err != nil {
		t.Fatal(err)
	}
	end := 0
	for _, span := range ranges {
		if span[0] != end || span[1] <= span[0] || span[1]-span[0] > maxSemanticPassageBytes || !utf8.ValidString(body[span[0]:span[1]]) {
			t.Fatalf("invalid or discontinuous UTF-8 span %v after %d", span, end)
		}
		end = span[1]
	}
	if end != len(body) {
		t.Fatalf("covered %d of %d bytes", end, len(body))
	}
	var passages []semanticPassage
	err = walkSemanticPassages(context.Background(), "a.md", "oid", body, func(p semanticPassage) error {
		passages = append(passages, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range passages {
		startLine := strings.Count(body[:p.passageStartByte], "\n") + 1
		endLine := strings.Count(body[:p.passageEndByte-1], "\n") + 1
		if p.passageStartLine != startLine || p.passageEndLine != endLine || p.text != body[p.passageStartByte:p.passageEndByte] {
			t.Fatalf("invalid source evidence: %+v", p)
		}
	}
	if _, err := semanticPassageRanges(context.Background(), "bad\xff", 0, 4); err == nil {
		t.Fatal("accepted invalid UTF-8")
	}
}

func TestSemanticProfileFreshnessAndProvenanceGuards(t *testing.T) {
	files := map[string]string{"Notes/a.md": "# A\n\nsemantic-alpha\n"}
	p, _ := semanticProject(t, files)
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	if _, err := searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{1, 0}), 10); err == nil || coded(err).Code != "INDEX_MISSING" {
		t.Fatalf("missing semantic checkpoint accepted: %v", err)
	}
	if _, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false); err != nil {
		t.Fatal(err)
	}
	otherProfile := profile
	otherProfile.Preprocessing = "different-v2"
	if got, err := inspectSemanticIndex(context.Background(), p, otherProfile); err != nil || got.Status != "profile_mismatch" {
		t.Fatalf("wrong profile status: %+v err=%v", got, err)
	}
	if _, err := searchSemantic(context.Background(), p, "", otherProfile, fixedQuery([]float32{1, 0}), 10); err == nil || coded(err).Code != "SEMANTIC_PROFILE_MISMATCH" {
		t.Fatalf("wrong query profile accepted: %v", err)
	}

	head := headForSemanticTest(t, p)
	changed := map[string]string{"Notes/a.md": "# A\n\nsemantic-beta\n"}
	commitSemanticFiles(t, p, head, changed)
	if _, err := searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{1, 0}), 10); err == nil || coded(err).Code != "INDEX_STALE" {
		t.Fatalf("stale semantic checkpoint accepted: %v", err)
	}
	stale, err := inspectSemanticIndex(context.Background(), p, profile)
	if err != nil || stale.Status != "stale" {
		t.Fatalf("stale status not observable: %+v err=%v", stale, err)
	}
	if rebuilt, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false); err != nil || rebuilt.Status != "current" {
		t.Fatalf("semantic refresh against a stale FTS checkpoint failed: %+v err=%v", rebuilt, err)
	}
	ftsStatus, err := inspectSearchIndex(context.Background(), p, false, false)
	if err != nil || ftsStatus.Status != "stale" {
		t.Fatalf("semantic refresh unexpectedly changed FTS freshness: %+v err=%v", ftsStatus, err)
	}
	current, err := searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{0, 1}), 10)
	if err != nil || len(current.Matches) != 1 || current.Matches[0].Path != "Notes/a.md" {
		t.Fatalf("fresh semantic checkpoint depended on stale FTS: %+v err=%v", current, err)
	}
}

func TestSemanticTokenizerIdentityPreventsLegacyVectorReuse(t *testing.T) {
	files := map[string]string{"Notes/a.md": "# A\n\nsemantic-alpha\n"}
	p, _ := semanticProject(t, files)
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	indexed, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false)
	if err != nil {
		t.Fatal(err)
	}
	profileID, _, err := profile.identity()
	if err != nil {
		t.Fatal(err)
	}
	incompatible := profile
	incompatible.TokenizerImplementation = "fixture/other-tokenizer-v1"
	incompatibleID, _, err := incompatible.identity()
	if err != nil || incompatibleID == profileID {
		t.Fatalf("tokenizer implementation did not change the semantic profile identity: id=%q err=%v", incompatibleID, err)
	}
	if got, err := inspectSemanticIndex(context.Background(), p, incompatible); err != nil || got.Status != "profile_mismatch" {
		t.Fatalf("vectors were reusable with another tokenizer implementation: %+v err=%v", got, err)
	}
	if _, err := searchSemantic(context.Background(), p, "", incompatible, fixedQuery([]float32{1, 0}), 10); err == nil || coded(err).Code != "SEMANTIC_PROFILE_MISMATCH" {
		t.Fatalf("query reused vectors from another tokenizer implementation: %v", err)
	}
	legacy := semanticProfileV1{
		Model: profile.Model, Revision: profile.Revision, ArtifactDigest: profile.ArtifactDigest,
		Preprocessing: profile.Preprocessing, Dimension: profile.Dimension,
		Encoding: profile.Encoding, Pooling: profile.Pooling, Normalized: profile.Normalized,
		Metric: profile.Metric,
	}
	legacyID, legacyJSON, err := legacy.identity()
	if err != nil {
		t.Fatal(err)
	}
	if legacyID == profileID {
		t.Fatal("an unpinned legacy tokenizer identity reused the current profile ID")
	}

	db, err := openSearchIndex(p, true)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(context.Background(), "UPDATE semantic_state SET profile_id=?,profile_json=? WHERE singleton=1", legacyID, legacyJSON); err != nil {
		tx.Rollback()
		db.Close()
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(context.Background(), "UPDATE semantic_passages SET profile_id=?", legacyID); err != nil {
		tx.Rollback()
		db.Close()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if got, err := inspectSemanticIndex(context.Background(), p, profile); err != nil || got.Status != "profile_mismatch" {
		t.Fatalf("legacy tokenizer index was not identified as incompatible: %+v err=%v", got, err)
	}
	if _, err := searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{1, 0}), 10); err == nil || coded(err).Code != "SEMANTIC_PROFILE_MISMATCH" {
		t.Fatalf("legacy vectors were silently reused: %v", err)
	}

	rebuilt, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false)
	if err != nil || rebuilt.Status != "current" || rebuilt.ProfileID != profileID || rebuilt.ProfileID == legacyID {
		t.Fatalf("explicit refresh did not replace legacy tokenizer vectors: %+v err=%v (prior=%+v)", rebuilt, err, indexed)
	}
	if got, err := searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{1, 0}), 10); err != nil || len(got.Matches) != 1 {
		t.Fatalf("rebuilt tokenizer profile is not searchable: %+v err=%v", got, err)
	}
}

func TestSemanticRefreshRequiresExistingFTSDatabase(t *testing.T) {
	p, _ := semanticProject(t, map[string]string{"Notes/a.md": "# A\n\nsemantic-alpha\n"})
	_, err := refreshSemanticIndex(context.Background(), p, syntheticProfile(), semanticFixtureEmbedder, false)
	if err == nil || coded(err).Code != "INDEX_MISSING" {
		t.Fatalf("semantic refresh initialized its own base database: %v", err)
	}
	if _, err := searchIndexPath(p, false); !os.IsNotExist(err) {
		t.Fatalf("failed semantic refresh created an empty FTS database: %v", err)
	}
}

func TestSemanticRefreshCancellationRollbackAndConcurrentRevision(t *testing.T) {
	files := map[string]string{"Notes/a.md": "# A\n\nsemantic-alpha\n"}
	p, first := semanticProject(t, files)
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	old, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	_, err = refreshSemanticIndex(ctx, p, profile, func(ctx context.Context, passages []string) ([][]float32, error) {
		cancel()
		return semanticFixtureEmbedder(ctx, passages)
	}, true)
	if err == nil || coded(err).Code != "SEARCH_LIMIT" {
		t.Fatalf("cancelled embedding did not fail: %v", err)
	}
	if got, err := inspectSemanticIndex(context.Background(), p, profile); err != nil || got.Status != "current" || got.Indexed != old.Indexed {
		t.Fatalf("cancellation damaged prior checkpoint: %+v err=%v", got, err)
	}

	db, err := openSearchIndex(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), `CREATE TRIGGER abort_semantic_insert BEFORE INSERT ON semantic_passages
BEGIN SELECT RAISE(ABORT,'forced semantic publication failure'); END`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, true); err == nil {
		db.Close()
		t.Fatal("forced SQLite publication failure unexpectedly committed")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := inspectSemanticIndex(context.Background(), p, profile); err != nil || got.Status != "current" || got.Indexed != old.Indexed || got.Passages != old.Passages {
		t.Fatalf("SQLite rollback damaged prior checkpoint: %+v err=%v", got, err)
	}

	// Change the Git ref from inside the embedding callback. The refresh must
	// reject its stale candidate before deleting or replacing published rows.
	newFiles := map[string]string{"Notes/a.md": "# A\n\nsemantic-beta\n"}
	_, err = refreshSemanticIndex(context.Background(), p, profile, func(ctx context.Context, passages []string) ([][]float32, error) {
		commitSemanticFiles(t, p, first, newFiles)
		return semanticFixtureEmbedder(ctx, passages)
	}, true)
	if err == nil || coded(err).Code != "INDEX_STALE" {
		t.Fatalf("concurrent Git revision change was not rejected: %v", err)
	}
	if got, err := inspectSemanticIndex(context.Background(), p, profile); err != nil || got.Status != "stale" || got.Indexed != old.Indexed {
		t.Fatalf("concurrent revision replaced prior semantic checkpoint: %+v err=%v", got, err)
	}
}

func headForSemanticTest(t *testing.T, p project) string {
	t.Helper()
	head, err := headCommit(p)
	if err != nil {
		t.Fatal(err)
	}
	return head
}

func TestSemanticVectorValidationAndRRF(t *testing.T) {
	profile := syntheticProfile()
	for name, vector := range map[string][]float32{
		"dimension":      {1},
		"zero":           {0, 0},
		"nan":            {float32(math.NaN()), 1},
		"infinity":       {float32(math.Inf(1)), 0},
		"not-normalized": {1, 1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := encodeSemanticVector(profile, vector); err == nil || coded(err).Code != "INVALID_VECTOR" {
				t.Fatalf("invalid vector accepted: %v", err)
			}
		})
	}
	if _, _, err := (semanticProfile{}).identity(); err == nil || coded(err).Code != "INVALID_PROFILE" {
		t.Fatalf("empty semantic profile accepted: %v", err)
	}
	badDigest := profile
	badDigest.ArtifactDigest = "sha256:not-a-digest"
	if _, _, err := badDigest.identity(); err == nil || coded(err).Code != "INVALID_PROFILE" {
		t.Fatalf("profile without stable artifact digest accepted: %v", err)
	}

	identity := func(path string, start int) semanticSectionIdentity {
		return semanticSectionIdentity{path: path, oid: "blob-" + path, startByte: start, endByte: start + 10}
	}
	lexicalScore := -0.5
	lexical := []searchMatch{
		{Path: "b.md", BM25: &lexicalScore, FTSAnchor: "literal-anchor", sectionIdentity: identity("b.md", 0)},
		{Path: "a.md", sectionIdentity: identity("a.md", 0)},
		{Path: "a.md", sectionIdentity: identity("a.md", 0)},
	}
	distance := 0.1
	semantic := []searchMatch{
		{Path: "b.md", Excerpt: "best semantic passage", SemanticDistance: &distance, sectionIdentity: identity("b.md", 0), passageStartByte: 5},
		{Path: "c.md", sectionIdentity: identity("c.md", 0)},
	}
	got, truncated, err := reciprocalRankFusion(lexical, semantic, 10)
	if err != nil || truncated {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Path != "b.md" || got[0].Excerpt != "best semantic passage" ||
		got[0].BM25 != &lexicalScore || got[0].FTSAnchor != "" || got[0].MatchedTerms != 0 ||
		got[1].Path != "a.md" || got[2].Path != "c.md" {
		t.Fatalf("RRF merge, deduplication, or evidence provenance differs: %+v", got)
	}

	tiedLexical := []searchMatch{
		{Path: "z.md", sectionIdentity: identity("z.md", 0)},
		{Path: "a.md", sectionIdentity: identity("a.md", 0)},
	}
	tiedSemantic := []searchMatch{{Path: "a.md", sectionIdentity: identity("a.md", 0)}}
	tied, truncated, err := reciprocalRankFusion(tiedLexical[:1], tiedSemantic, 2)
	if err != nil || truncated || len(tied) != 2 || tied[0].Path != "a.md" || tied[1].Path != "z.md" {
		t.Fatalf("RRF tie ordering is nondeterministic: %+v err=%v", tied, err)
	}
	if _, _, err := reciprocalRankFusion([]searchMatch{{Path: "invalid"}}, nil, 2); err == nil || coded(err).Code != "INTERNAL_ERROR" {
		t.Fatalf("RRF accepted a candidate without stable source identity: %v", err)
	}
}

func TestSemanticSourceMismatchDoesNotLeakCachedEvidence(t *testing.T) {
	p, _ := semanticProject(t, map[string]string{"Notes/a.md": "# A\n\nsemantic-alpha\n"})
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	if _, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false); err != nil {
		t.Fatal(err)
	}
	db, err := openSearchIndex(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), "UPDATE semantic_passages SET blob_oid='wrong-oid' WHERE path='Notes/a.md'"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := searchSemantic(context.Background(), p, "", profile, fixedQuery([]float32{1, 0}), 10); err == nil || coded(err).Code != "INDEX_INVALID" {
		t.Fatalf("mismatched Git provenance was served: %v", err)
	}
	terms, _ := compileSearchTerms([]string{"semantic-alpha"})
	lexical, err := persistentFTSSearch(p, "", []string{"semantic-alpha"}, terms, 10, false)
	if err != nil || len(lexical.Matches) != 1 {
		t.Fatalf("invalid semantic rows affected lexical search: %+v err=%v", lexical, err)
	}
}

func TestSemanticRefreshRejectsEmbedderFailureWithoutReplacingCheckpoint(t *testing.T) {
	p, _ := semanticProject(t, map[string]string{"Notes/a.md": "# A\n\nsemantic-alpha\n"})
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	old, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = refreshSemanticIndex(context.Background(), p, profile, func(context.Context, []string) ([][]float32, error) {
		return nil, errors.New("synthetic embedder failed")
	}, true)
	if err == nil || !strings.Contains(err.Error(), "synthetic embedder failed") {
		t.Fatalf("embedder failure was swallowed: %v", err)
	}
	_, err = refreshSemanticIndex(context.Background(), p, profile, func(context.Context, []string) ([][]float32, error) {
		return nil, nil
	}, true)
	if err == nil || coded(err).Code != "INVALID_VECTOR" {
		t.Fatalf("missing embedder vectors were accepted: %v", err)
	}
	status, err := inspectSemanticIndex(context.Background(), p, profile)
	if err != nil || status.Status != "current" || status.Indexed != old.Indexed || status.Passages != old.Passages {
		t.Fatalf("embedder failure changed checkpoint: %+v err=%v", status, err)
	}
}

func fixedQuery(vector []float32) semanticQuery {
	return func(context.Context) ([]float32, error) { return vector, nil }
}

func TestSemanticQueryUsesProvisioningDeadline(t *testing.T) {
	p, _ := semanticProject(t, map[string]string{"Notes/example.md": "# Example\n\nsemantic-alpha\n"})
	buildLexicalIndex(t, p)
	profile := syntheticProfile()
	if _, err := refreshSemanticIndex(context.Background(), p, profile, semanticFixtureEmbedder, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*localGitTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	query := func(queryCtx context.Context) ([]float32, error) {
		got, ok := queryCtx.Deadline()
		if !ok || !got.Equal(deadline) {
			t.Errorf("query deadline = %v, want provisioning deadline %v", got, deadline)
		}
		return []float32{1, 0}, nil
	}
	if _, err := searchSemantic(ctx, p, "", profile, query, 1); err != nil {
		t.Fatal(err)
	}
	terms, err := compileSearchTerms([]string{"semantic-alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hybridSearch(ctx, p, "", []string{"semantic-alpha"}, terms, profile, query, 1, false); err != nil {
		t.Fatal(err)
	}
}
