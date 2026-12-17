package awl

import (
	"context"
	"encoding/binary"
	"math"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite/vec"
)

// This test-only spike does not register vector functions in the shipped CLI.
func TestSQLiteVectorCapability(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "vectors.sqlite")
	// The driver expects compact float32 vectors in its documented binary format.
	vector := func(x, y float32) []byte {
		b := make([]byte, 8)
		binary.LittleEndian.PutUint32(b, math.Float32bits(x))
		binary.LittleEndian.PutUint32(b[4:], math.Float32bits(y))
		return b
	}
	query := vector(1, 0)
	db, err := openSearchDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var version string
	if err := db.QueryRowContext(ctx, "SELECT vec_version()").Scan(&version); err != nil || version == "" {
		t.Fatalf("vec_version=%q err=%v", version, err)
	}
	t.Logf("bundled sqlite-vec: %s", version)
	var distance float64
	if err := db.QueryRowContext(ctx, "SELECT vec_distance_cosine(?,?)", query, vector(0, 1)).Scan(&distance); err != nil || math.Abs(distance-1) > 1e-6 {
		t.Fatalf("orthogonal distance=%v err=%v", distance, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT vec_distance_cosine(?,?)", query, []byte{0}).Scan(&distance); err == nil {
		t.Fatal("invalid vector unexpectedly accepted")
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE passages(id INTEGER PRIMARY KEY, path TEXT NOT NULL, embedding BLOB NOT NULL CHECK(length(embedding)=8))"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, item := range []struct {
		id        int
		path      string
		embedding []byte
	}{
		{1, "Other/exact.md", query},
		{2, "Specs/b.md", vector(1, 1)},
		{3, "Specs/a.md", vector(1, 1)},
		{4, "Specs/orthogonal.md", vector(0, 1)},
		{5, "SpecsExtra/exact.md", query},
	} {
		if _, err := tx.ExecContext(ctx, "INSERT INTO passages VALUES(?,?,?)", item.id, item.path, item.embedding); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Reopen to exercise persistence and extension registration per connection.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openSearchDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT id, vec_distance_cosine(embedding, ?) AS distance
FROM passages WHERE substr(path,1,length(?)) = ?
ORDER BY distance,path,id LIMIT ?`, query, "Specs/", "Specs/", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := []int{3, 2}
	count := 0
	for rows.Next() {
		var id int
		if err := rows.Scan(&id, &distance); err != nil {
			t.Fatal(err)
		}
		if count >= len(want) || id != want[count] || math.Abs(distance-(1-1/math.Sqrt2)) > 1e-6 {
			t.Fatalf("unexpected scoped hit %d distance=%v", id, distance)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if count != len(want) {
		t.Fatalf("got %d scoped hits, want %d", count, len(want))
	}
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM passages"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM passages").Scan(&count); err != nil || count != 5 {
		t.Fatalf("rollback count=%d err=%v", count, err)
	}
}

func TestSQLiteVectorVirtualTableCapability(t *testing.T) {
	ctx := context.Background()
	db, err := openSearchDatabase(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "CREATE VIRTUAL TABLE vectors USING vec0(embedding float[2] distance_metric=cosine)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO vectors(rowid,embedding) VALUES(1,'[0,1]'),(2,'[1,0]'),(3,'[-1,0]')"); err != nil {
		t.Fatal(err)
	}
	var id int
	var distance float64
	if err := db.QueryRowContext(ctx, "SELECT rowid,distance FROM vectors WHERE embedding MATCH ? AND k = 1", "[1,0]").Scan(&id, &distance); err != nil || id != 2 || math.Abs(distance) > 1e-6 {
		t.Fatalf("vec0 top hit=%d distance=%v err=%v", id, distance, err)
	}
}
