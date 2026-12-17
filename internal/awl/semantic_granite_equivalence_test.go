package awl

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

// Use fresh sessions for each size. Hugot prepares the first input before its
// automatic fallback enables padding, so later batches alone miss regressions.
func TestGraniteConcreteEquivalence(t *testing.T) {
	source := os.Getenv("AWL_TEST_SEMANTIC_MODEL_DIR")
	if source == "" {
		t.Skip("set AWL_TEST_SEMANTIC_MODEL_DIR to compare native Granite executors")
	}
	setSemanticModelUserDirectories(t, t.TempDir(), t.TempDir())
	t.Setenv("HF_HUB_OFFLINE", "1")
	root, err := semanticModelCacheRoot()
	if err != nil {
		t.Fatal(err)
	}
	seedSemanticModelCache(t, source, root)
	snapshot, err := downloadGraniteModel(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	texts := []string{
		"restore journal",
		"Come ripristino l’indice dopo un’interruzione?",
		"## Recovery\n\nRun `git status` before editing the journal.",
		"検索インデックスを更新する",
		"Ein lokales Backup der Notizen erstellen.",
		"Αναζήτηση εγγράφων",
		"Comprobar el historial de cambios.",
		strings.Repeat("A longer passage with varying sequence lengths. ", 12),
		"次のバッチ",
		"Local cache",
		strings.Repeat("Controllo dei documenti. ", 6),
	}
	for _, n := range []int{1, 3, 8, 11} {
		t.Run(fmt.Sprintf("passages_%d", n), func(t *testing.T) {
			reference, err := loadGraniteSemanticModel(t.Context(), snapshot)
			if err != nil {
				t.Fatal(err)
			}
			want, err := reference.embed(t.Context(), texts[:n])
			closeErr := reference.close()
			if err != nil {
				t.Fatal(err)
			}
			if closeErr != nil {
				t.Fatal(closeErr)
			}
			concrete, err := openGraniteSemanticModel(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer concrete.close()
			backend := concrete.model.GoMLXModel
			if backend.DynamicAxesEnabled || !backend.PaddingEnabled {
				t.Fatal("expected concrete shapes and padding before the first inference")
			}
			got, err := concrete.embed(t.Context(), texts[:n])
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != n || len(want) != n {
				t.Fatal("unexpected batch length")
			}
			maxDelta, minCos := 0.0, 1.0
			for i, row := range got {
				if len(row) != graniteEmbeddingSize || len(want[i]) != graniteEmbeddingSize {
					t.Fatalf("invalid vector size at %d", i)
				}
				var dot, a, b float64
				for j, v := range row {
					x, y := float64(v), float64(want[i][j])
					maxDelta = max(maxDelta, math.Abs(x-y))
					dot += x * y
					a += x * x
					b += y * y
				}
				minCos = min(minCos, dot/math.Sqrt(a*b))
			}
			t.Logf("max absolute difference %.9g, minimum cosine %.15f", maxDelta, minCos)
			// Allow float32 rounding but reject non-finite or degenerate vectors.
			if !(maxDelta <= 1e-5 && minCos >= 0.999999) {
				t.Fatal("concrete embeddings differ from the default Hugot executor")
			}
		})
	}
}
