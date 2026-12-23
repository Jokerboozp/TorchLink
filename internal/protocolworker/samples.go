package protocolworker

import "encoding/json"

type SampleBundle struct {
	Cases      json.RawMessage `json:"cases"`
	Operations json.RawMessage `json:"operations,omitempty"`
}
