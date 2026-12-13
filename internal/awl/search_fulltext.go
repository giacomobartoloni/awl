package awl

import (
	"context"
	"math"
	"regexp"
)

const maxLiteralFrequency = 255

type literalDocument struct {
	bytes int
	freq  []int
}

// literalCorpus is ephemeral query-specific corpus statistics, not an
// index of every term. It uses document-level literal occurrence counts and
// byte-length normalization (BM25-style), preserving the existing query
// language rather than silently switching to tokenized matching.
type literalCorpus struct {
	docs  map[string]literalDocument
	df    []int
	bytes int
}

func newLiteralCorpus(termCount int) *literalCorpus {
	return &literalCorpus{docs: map[string]literalDocument{}, df: make([]int, termCount)}
}

func (c *literalCorpus) add(ctx context.Context, path, body string, terms []*regexp.Regexp) error {
	doc := literalDocument{bytes: len(body), freq: make([]int, len(terms))}
	for i, term := range terms {
		rest := body
		for doc.freq[i] < maxLiteralFrequency {
			if err := ctx.Err(); err != nil {
				return searchScanError(ctx, err)
			}
			loc := term.FindStringIndex(rest)
			if loc == nil {
				break
			}
			doc.freq[i]++
			rest = rest[loc[1]:]
		}
		if doc.freq[i] > 0 {
			c.df[i]++
		}
	}
	c.docs[path] = doc
	c.bytes += len(body)
	return nil
}

func (c *literalCorpus) score(path string) float64 {
	doc, ok := c.docs[path]
	if !ok || c.bytes == 0 {
		return 0
	}
	n := float64(len(c.docs))
	avg := float64(c.bytes) / n
	const k1, b = 1.2, 0.75
	norm := k1 * (1 - b + b*float64(doc.bytes)/avg)
	var score float64
	for i, count := range doc.freq {
		if count == 0 {
			continue
		}
		df := float64(c.df[i])
		idf := math.Log1p((n - df + 0.5) / (df + 0.5))
		tf := float64(count)
		score += idf * tf * (k1 + 1) / (tf + norm)
	}
	return score
}
