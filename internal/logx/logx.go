package logx

import (
	"encoding/json"
	"log"
)

// Event writes one JSON object per line so experiment traces can be processed
// without relying on human-readable log parsing.
func Event(name string, fields map[string]any) {
	fields["event"] = name
	payload, err := json.Marshal(fields)
	if err != nil {
		log.Printf("log encoding error: %v", err)
		return
	}
	log.Print(string(payload))
}
