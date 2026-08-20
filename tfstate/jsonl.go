package tfstate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
)

// WriteJSONL writes the records of s to w, one JSON object per line, in the
// order produced by Records. Output is buffered and flushed before return.
func WriteJSONL(w io.Writer, s *State, opts Options) error {
	bw := bufio.NewWriter(w)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	for rec, err := range s.Records(opts) {
		if err != nil {
			return err
		}
		// Encoder appends a newline after each value, which gives JSONL.
		if err := enc.Encode(rec); err != nil {
			return fmt.Errorf("encoding record: %w", err)
		}
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("writing records: %w", err)
	}
	return nil
}
