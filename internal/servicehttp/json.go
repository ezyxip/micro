package servicehttp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"
)

// DecodeJSON reads one size-bounded JSON value without replacing malformed UTF-8.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	return ReadJSON(http.MaxBytesReader(w, r.Body, maxBytes), dst, maxBytes)
}

// ReadJSON decodes exactly one JSON value with a bounded reader.
func ReadJSON(body io.Reader, dst any, maxBytes int64) error {
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > maxBytes {
		return &http.MaxBytesError{Limit: maxBytes}
	}
	if !utf8.Valid(data) {
		return errors.New("invalid UTF-8 in JSON body")
	}
	return json.Unmarshal(data, dst)
}
