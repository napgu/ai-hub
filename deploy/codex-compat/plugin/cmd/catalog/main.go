// Command catalog supplements the locked CPA catalog for offline deployment.
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"slices"
)

// Only the two new Claude entries from router-for-me/models at
// ebd556c97c03db3d6090f6b75b9124db3e0b6165. Remove once CPA ships both.
//
//go:embed claude-5-6.json
var additions []byte

func main() {
	var catalog map[string][]json.RawMessage
	if err := json.NewDecoder(os.Stdin).Decode(&catalog); err != nil {
		log.Fatal(err)
	}
	models, err := supplementClaude(catalog["claude"])
	if err != nil {
		log.Fatal(err)
	}
	catalog["claude"] = models
	if err := json.NewEncoder(os.Stdout).Encode(catalog); err != nil {
		log.Fatal(err)
	}
}

func supplementClaude(models []json.RawMessage) ([]json.RawMessage, error) {
	if len(models) == 0 {
		return nil, fmt.Errorf("missing Claude catalog")
	}
	var extra []json.RawMessage
	if err := json.Unmarshal(additions, &extra); err != nil {
		return nil, err
	}
	// Keep the release's own metadata as soon as a model is embedded.
	seen := make(map[string]bool, len(models))
	result := models
	for i, raw := range slices.Concat(models, extra) {
		var model struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &model); err != nil || model.ID == "" {
			return nil, fmt.Errorf("invalid Claude catalog entry: %s", raw)
		}
		if i >= len(models) && !seen[model.ID] {
			result = append(result, raw)
		}
		seen[model.ID] = true
	}
	return result, nil
}
