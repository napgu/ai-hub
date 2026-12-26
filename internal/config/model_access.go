package config

import (
	"slices"
	"sort"
)

const InternalGovernanceModel = "codex-auto-review"
const DefaultImageModel = "gpt-image-2"

// These are the built-in Codex Images models in the pinned CPA registry.
// Their per-request price is separate from the token price matrix.
var imageModels = []string{
	"gpt-image-1.5", DefaultImageModel,
	"gpt-image-2.5", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst",
	"gpt-image-2.6", "gpt-image-2.6-flare", "gpt-image-2.6-sunburst",
}

func IsImageModel(model string) bool { return slices.Contains(imageModels, model) }

// ManageableModelNames is the access catalog shared by users, keys, funding
// scopes and suppliers. Per-request billing requires pricing schema v2.
func (p UsagePricing) ManageableModelNames() []string {
	models := p.TokenModelNames()
	if p.SchemaVersion == PricingSchemaV2 {
		models = append(models, imageModels...)
		sort.Strings(models)
	}
	return models
}

// TokenModelNames excludes fixed-price endpoints and internal governance.
func (p UsagePricing) TokenModelNames() []string {
	models := make([]string, 0, len(p.Models))
	for model := range p.Models {
		if model != InternalGovernanceModel && !IsImageModel(model) {
			models = append(models, model)
		}
	}
	sort.Strings(models)
	return models
}

func (p UsagePricing) IsManageableModel(model string) bool {
	if model == InternalGovernanceModel {
		return false
	}
	if IsImageModel(model) {
		return p.SchemaVersion == PricingSchemaV2
	}
	_, ok := p.Models[model]
	return ok
}

// IsCodexTextModel reports whether a model has a Codex token price and
// belongs to the user-facing catalog.
func (p UsagePricing) IsCodexTextModel(model string) bool {
	return ModelFamilyOf(model) == ModelFamilyGPT && !IsImageModel(model) && p.IsManageableModel(model)
}
