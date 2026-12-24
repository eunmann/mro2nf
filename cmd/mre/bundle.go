package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/eunmann/mro2nf/internal/types"
)

// errNotObject is returned when a payload that should be a JSON object isn't.
var errNotObject = errors.New("expected a JSON object")

// rawToMap decodes a JSON object into a map of its values, each decoded by
// types.DecodeJSON, so a number keeps its token (42.0 stays 42.0) and a nested
// object its key order across the bundle round-trip; the top level is written
// back with its keys sorted, as mrp writes every _args and _outs. JSON null
// yields a nil map; any other payload, an empty one included, is an error.
func rawToMap(raw json.RawMessage) (map[string]any, error) {
	var out map[string]any

	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return out, nil
	}

	if !bytes.HasPrefix(trimmed, []byte("{")) {
		return nil, fmt.Errorf("decode payload: %w, got %.32q", errNotObject, trimmed)
	}

	out = map[string]any{}

	v, err := types.DecodeJSON(trimmed)
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}

	obj, _ := types.AsObject(v)
	for _, m := range obj {
		out[m.Key] = m.Value
	}

	return out, nil
}
