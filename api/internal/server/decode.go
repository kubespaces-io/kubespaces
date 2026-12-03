package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

const maxRequestBody = 1 << 20 // 1 MiB

// decodeJSON accepts exactly one JSON value, with optional trailing whitespace.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength > maxRequestBody {
		respondError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		return invalidJSON(w, err)
	}
	// Check EOF so trailing whitespace also counts toward the size limit.
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return invalidJSON(w, err)
	}
	return true
}

func invalidJSON(w http.ResponseWriter, err error) bool {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		respondError(w, http.StatusRequestEntityTooLarge, "request body too large")
	} else {
		respondError(w, http.StatusBadRequest, "invalid JSON body")
	}
	return false
}
