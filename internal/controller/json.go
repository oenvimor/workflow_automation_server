package controller

import (
	"encoding/json"
	"io"
)

func jsonNewDecoder(r io.Reader) *json.Decoder { return json.NewDecoder(r) }
func encodeJSON(w io.Writer, v any) error      { return json.NewEncoder(w).Encode(v) }
