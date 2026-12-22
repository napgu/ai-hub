package config

import (
	"reflect"
	"slices"
	"testing"
)

func TestManageableModelNamesExcludesInternalGovernanceModel(t *testing.T) {
	pricing := UsagePricing{Models: map[string]ModelPricing{
		"gpt-z":                 {},
		InternalGovernanceModel: {},
		"gpt-a":                 {},
	}}
	if got, want := pricing.ManageableModelNames(), []string{"gpt-a", "gpt-z"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ManageableModelNames() = %#v, want %#v", got, want)
	}
	if pricing.IsManageableModel(InternalGovernanceModel) {
		t.Fatal("internal governance model is manageable")
	}
	if !pricing.IsManageableModel("gpt-a") || pricing.IsManageableModel("gpt-missing") {
		t.Fatal("manageable model membership is incorrect")
	}
}

func TestImagesAccessSeparateFromTokenPricing(t *testing.T) {
	pricing, err := DefaultUsagePricing()
	if err != nil {
		t.Fatal(err)
	}
	models := pricing.ManageableModelNames()
	for _, model := range []string{DefaultImageModel, "gpt-image-1.5", "gpt-image-2.5", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst", "gpt-image-2.6", "gpt-image-2.6-flare", "gpt-image-2.6-sunburst"} {
		if !IsImageModel(model) || !pricing.IsManageableModel(model) || ModelFamilyOf(model) != ModelFamilyGPT || !slices.Contains(models, model) || slices.Contains(pricing.TokenModelNames(), model) {
			t.Errorf("incorrect catalog membership for %s", model)
		}
	}
	if !slices.IsSorted(models) || pricing.IsManageableModel("gpt-image-unknown") || IsImageModel("gpt-6-astra") {
		t.Fatal("unexpected image model scope")
	}
}
