package awl

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func TestReadBatchBlob(t *testing.T) {
	oid := strings.Repeat("a", 40)
	var request bytes.Buffer
	response := bufio.NewReader(strings.NewReader(oid + " blob 5\nA\r\nB\n\n"))
	got, err := readBatchBlob(&request, response, oid, 5)
	if err != nil || string(got) != "A\r\nB\n" || request.String() != oid+"\n" {
		t.Fatalf("batch response: got=%q request=%q err=%v", got, request.String(), err)
	}
	for _, response := range []string{
		oid + " missing\n",
		oid + " tree 1\nx\n",
		oid + " blob -1\n",
		oid + " blob 6\n",
		oid + " blob 2\nx",
		oid + " blob 1\nx!",
		strings.Repeat("b", 40) + " blob 1\nx\n",
	} {
		if _, err := readBatchBlob(&bytes.Buffer{}, bufio.NewReader(strings.NewReader(response)), oid, 5); err == nil {
			t.Fatalf("accepted malformed or oversized response %q", response)
		}
	}
}
