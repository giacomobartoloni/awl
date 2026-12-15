package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"webtyp.com/tokenizer"
)

const modelRevision = "d0638e6c9b1f30388df3fd3187951b547c422883"

type testCase struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type expectedCase struct {
	ID      string   `json:"id"`
	InputID []uint32 `json:"input_ids"`
}

type addedToken struct {
	ID      int    `json:"id"`
	Content string `json:"content"`
}

type tokenizerJSON struct {
	Model struct {
		IgnoreMerges bool           `json:"ignore_merges"`
		Vocab        map[string]int `json:"vocab"`
		Merges       [][]string     `json:"merges"`
	} `json:"model"`
	AddedTokens []addedToken `json:"added_tokens"`
}

type caseResult struct {
	ID                string   `json:"id"`
	Text              string   `json:"text"`
	OfficialTokenIDs  []uint32 `json:"official_token_ids"`
	CandidateTokenIDs []int32  `json:"candidate_token_ids"`
	TokenIDsEqual     bool     `json:"token_ids_equal"`
	Pretokens         []string `json:"candidate_pre_token_boundaries"`
}

type report struct {
	Library                        string       `json:"library"`
	LibraryVersion                 string       `json:"library_version"`
	ModelRevision                  string       `json:"model_revision"`
	TokenizerSHA256                string       `json:"tokenizer_sha256"`
	ModelIgnoreMerges              bool         `json:"model_ignore_merges"`
	SupportsAddedTokenAPI          bool         `json:"supports_added_token_matching_api"`
	UnknownSymbolTest              caseResult   `json:"unknown_symbol_case"`
	UnknownSymbolMissingVocabRunes []string     `json:"unknown_symbol_missing_vocab_runes"`
	Cases                          []caseResult `json:"cases"`
	CasesEqual                     int          `json:"cases_with_exact_token_ids"`
	CasesTotal                     int          `json:"case_count"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	tokenizerPath := flag.String("tokenizer-json", "", "path to the pinned local tokenizer.json")
	casesPath := flag.String("cases", "", "path to text fixtures")
	referencePath := flag.String("reference", "", "path to the official ONNX reference JSON")
	outputPath := flag.String("output", "", "path for the comparison report")
	flag.Parse()
	if *tokenizerPath == "" || *casesPath == "" || *referencePath == "" || *outputPath == "" {
		return errors.New("-tokenizer-json, -cases, -reference, and -output are required")
	}

	var source tokenizerJSON
	if err := readJSON(*tokenizerPath, &source); err != nil {
		return fmt.Errorf("read pinned tokenizer: %w", err)
	}
	if !source.Model.IgnoreMerges {
		return errors.New("pinned tokenizer model does not set ignore_merges=true")
	}
	vocab, err := buildVocab(source)
	if err != nil {
		return err
	}
	merges, err := buildMerges(source.Model.Merges)
	if err != nil {
		return err
	}
	bpe, err := tokenizer.New(tokenizer.Config{
		Scheme:     tokenizer.ByteLevelScheme{},
		Vocab:      vocab,
		Merges:     merges,
		BosTokenID: 179934,
		EosTokenID: 179938,
		PadTokenID: 179935,
	})
	if err != nil {
		return fmt.Errorf("create webtyp tokenizer: %w", err)
	}

	var cases []testCase
	if err := readJSON(*casesPath, &cases); err != nil {
		return fmt.Errorf("read cases: %w", err)
	}
	var reference struct {
		Cases []expectedCase `json:"cases"`
	}
	if err := readJSON(*referencePath, &reference); err != nil {
		return fmt.Errorf("read official reference: %w", err)
	}
	expected := make(map[string][]uint32, len(reference.Cases))
	for _, item := range reference.Cases {
		expected[item.ID] = item.InputID
	}

	result := report{
		Library:               "webtyp.com/tokenizer",
		LibraryVersion:        "v0.4.4",
		ModelRevision:         modelRevision,
		ModelIgnoreMerges:     source.Model.IgnoreMerges,
		SupportsAddedTokenAPI: false,
		CasesTotal:            len(cases),
		Cases:                 make([]caseResult, 0, len(cases)),
	}
	tokenizerBytes, err := os.ReadFile(*tokenizerPath)
	if err != nil {
		return fmt.Errorf("read tokenizer bytes: %w", err)
	}
	digest := sha256.Sum256(tokenizerBytes)
	result.TokenizerSHA256 = hex.EncodeToString(digest[:])
	for _, input := range cases {
		want, ok := expected[input.ID]
		if !ok {
			return fmt.Errorf("official reference has no case %q", input.ID)
		}
		ids := bpe.Encode(nil, input.Text)
		boundaries := readablePretokens(input.Text)
		caseOutput := caseResult{
			ID:                input.ID,
			Text:              input.Text,
			OfficialTokenIDs:  want,
			CandidateTokenIDs: ids,
			TokenIDsEqual:     equalIDs(want, ids),
			Pretokens:         boundaries,
		}
		if caseOutput.TokenIDsEqual {
			result.CasesEqual++
		}
		result.Cases = append(result.Cases, caseOutput)
	}
	unknownIDs := bpe.Encode(nil, "A\U0010ffffB")
	unknownExpected, ok := expected["unicode-unassigned-noncharacter"]
	if !ok {
		return errors.New("official reference has no unicode-unassigned-noncharacter case")
	}
	result.UnknownSymbolTest = caseResult{
		ID:                "unicode-unassigned-noncharacter",
		Text:              "A\U0010ffffB",
		OfficialTokenIDs:  unknownExpected,
		CandidateTokenIDs: unknownIDs,
		TokenIDsEqual:     equalIDs(unknownExpected, unknownIDs),
		Pretokens:         readablePretokens("A\U0010ffffB"),
	}
	result.UnknownSymbolMissingVocabRunes = missingMappedRunes("A\U0010ffffB", source.Model.Vocab)

	if err := writeJSON(*outputPath, result); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func buildVocab(source tokenizerJSON) ([]string, error) {
	maxID := -1
	for _, id := range source.Model.Vocab {
		if id > maxID {
			maxID = id
		}
	}
	for _, token := range source.AddedTokens {
		if token.ID > maxID {
			maxID = token.ID
		}
	}
	vocab := make([]string, maxID+1)
	occupied := make([]bool, len(vocab))
	for token, id := range source.Model.Vocab {
		if err := putToken(vocab, occupied, token, id); err != nil {
			return nil, err
		}
	}
	for _, token := range source.AddedTokens {
		if err := putToken(vocab, occupied, token.Content, token.ID); err != nil {
			return nil, err
		}
	}
	for id, present := range occupied {
		if !present {
			return nil, fmt.Errorf("pinned tokenizer vocabulary has a gap at id %d", id)
		}
	}
	return vocab, nil
}

func putToken(vocab []string, occupied []bool, token string, id int) error {
	if id < 0 || id >= len(vocab) {
		return fmt.Errorf("token %q has invalid id %d", token, id)
	}
	if occupied[id] {
		return fmt.Errorf("multiple tokenizer entries have id %d", id)
	}
	vocab[id] = token
	occupied[id] = true
	return nil
}

func buildMerges(pairs [][]string) ([]string, error) {
	merges := make([]string, 0, len(pairs))
	for rank, pair := range pairs {
		if len(pair) != 2 {
			return nil, fmt.Errorf("merge %d has %d components, expected 2", rank, len(pair))
		}
		merges = append(merges, pair[0]+" "+pair[1])
	}
	return merges, nil
}

func readablePretokens(text string) []string {
	scheme := tokenizer.ByteLevelScheme{}
	mapped := scheme.Pretokenize(text)
	out := make([]string, 0, len(mapped))
	for _, token := range mapped {
		out = append(out, string(scheme.DecodeToken(nil, token)))
	}
	return out
}

func missingMappedRunes(text string, vocab map[string]int) []string {
	scheme := tokenizer.ByteLevelScheme{}
	missing := map[string]struct{}{}
	for _, pretoken := range scheme.Pretokenize(text) {
		for _, symbol := range pretoken {
			if _, ok := vocab[string(symbol)]; !ok {
				missing[fmt.Sprintf("U+%04X", symbol)] = struct{}{}
			}
		}
	}
	return sortedKeys(missing)
}

func sortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func equalIDs(expected []uint32, actual []int32) bool {
	if len(expected) != len(actual) {
		return false
	}
	for i, id := range expected {
		if int64(id) != int64(actual[i]) {
			return false
		}
	}
	return true
}

func readJSON(path string, value any) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(content, value)
}

func writeJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return os.WriteFile(path, encoded, 0o644)
}
