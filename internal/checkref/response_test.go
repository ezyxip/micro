package checkref

import (
	"errors"
	"strings"
	"testing"
)

func TestEncodeResponseLimit(t *testing.T) {
	r := Response{TaskCodes: []string{"<"}}
	base, err := r.Encode()
	if err != nil {
		t.Fatal(err)
	}
	// A literal "<" occupies six bytes in the actual JSON response.
	r.TaskCodes[0] += strings.Repeat("x", MaxResponseBytes-len(base))
	body, err := r.Encode()
	if err != nil || len(body) != MaxResponseBytes {
		t.Fatalf("exact limit: %d bytes, %v", len(body), err)
	}
	r.TaskCodes[0] += "x"
	if _, err := r.Encode(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("above limit: %v", err)
	}
}
