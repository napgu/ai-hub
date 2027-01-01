package server

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/wsw/codex-gateway/internal/config"
	"github.com/wsw/codex-gateway/internal/egress"
	"github.com/wsw/codex-gateway/internal/feature"
	"github.com/wsw/codex-gateway/internal/store"
)

// Store a single validated base, retaining a vendor's deployment prefix.
// The version suffix and credentials are chosen independently per attempt.
func supplierBase(raw, provider string) (*url.URL, bool) {
	if provider == store.UpstreamProviderAntigravity && strings.HasSuffix(strings.TrimSuffix(raw, "/"), "/v1") {
		base, ok := egress.SupplierBaseURL(raw, "v1")
		if !ok {
			return nil, false
		}
		base.Path = strings.TrimSuffix(base.Path, "/v1") + "/v1beta"
		return base, true
	}
	return egress.SupplierBaseURL(raw, supplierVersion(provider))
}

func geminiResponsesBase(base *url.URL) {
	base.Path = strings.TrimSuffix(base.Path, "/v1beta") + "/v1"
}

func supplierGeminiFormats(rule feature.Rule) []string {
	// Discover each enabled interface once. Per-model eligibility is still
	// checked against one complete route in the catalog and at dispatch.
	var formats []string
	for _, route := range rule.Rules() {
		enabled := route.GeminiFormats
		if enabled == nil {
			enabled = []string{feature.GeminiNative}
		}
		for _, format := range enabled {
			if !slices.Contains(formats, format) {
				formats = append(formats, format)
			}
		}
	}
	return formats
}

func geminiAliasOptions(allowed []string) map[string][]string {
	options := make(map[string][]string)
	for _, model := range allowed {
		if aliases := config.GeminiAliases(model); len(aliases) > 0 {
			options[model] = aliases
		}
	}
	return options
}

// Resolve after reading all pages. Exact IDs win even when an alias appeared
// on an earlier page. A supplier's two endpoints may advertise different IDs.
func discoverSupplierCatalog(ctx context.Context, client *http.Client, base *url.URL, value *store.ModelSupplier, local bool, key string, allowed []string) (bool, error) {
	if value.Provider != store.UpstreamProviderAntigravity {
		provider := value.Provider
		if local {
			provider = store.UpstreamProviderCodex
		}
		models, manual, err := discoverSupplierModels(ctx, client, base, provider, key, allowed)
		value.Models = models
		return manual, err
	}
	formats := supplierGeminiFormats(value.Rule)
	names := slices.Clone(allowed)
	for _, model := range allowed {
		names = append(names, config.GeminiAliases(model)...)
	}
	catalog := make(store.GeminiModels)
	all := make(map[string]bool)
	manual := false
	for _, format := range formats {
		target := *base
		provider := value.Provider
		if local {
			// The gateway exposes one authenticated catalog for both formats.
			target.Path = "/v1"
			provider = store.UpstreamProviderCodex
		} else if format == feature.GeminiResponses {
			geminiResponsesBase(&target)
			provider = store.UpstreamProviderCodex
		}
		listed, missing, err := discoverSupplierModels(ctx, client, &target, provider, key, names)
		if err != nil {
			return false, err
		}
		// Check every enabled endpoint for auth and network failures even
		// when an earlier endpoint could not enumerate its models.
		manual = manual || missing
		actual := make(map[string]string)
		for _, id := range allowed {
			for _, name := range append([]string{id}, config.GeminiAliases(id)...) {
				if slices.Contains(listed, name) {
					actual[id] = name
					all[id] = true
					break
				}
			}
		}
		catalog[format] = actual
	}
	value.Models = slices.Sorted(maps.Keys(all))
	value.GeminiModels = catalog
	return manual || len(all) == 0, nil
}

// prepareGeminiSupplier rewrites only the selected attempt. Every retry
// starts with the canonical request, including retries through CPA.
func prepareGeminiSupplier(base *url.URL, incoming *http.Request, p preparedAPIRequest, value store.ModelSupplier) (string, bool) {
	format := p.geminiRequestFormat()
	name, ok := value.GeminiModel(format, p.model)
	p.features.GeminiFormat = format
	if !ok || !value.Rule.AllowsRequest(p.model, p.features, false) || config.ResolveGeminiModel(name) != p.model {
		return "", false
	}
	switch format {
	case feature.GeminiNative:
		prefix := "/v1beta/models/" + p.model
		action := strings.TrimPrefix(p.upstreamPath, prefix)
		if action != ":generateContent" && action != ":streamGenerateContent" {
			return "", false
		}
		base.Path += "/models/" + name + action
	case feature.GeminiResponses:
		if p.upstreamPath != "/v1/responses" {
			return "", false
		}
		geminiResponsesBase(base)
		base.Path += "/responses"
		if name != p.model {
			data, err := io.ReadAll(io.LimitReader(incoming.Body, (1<<20)+1))
			if err != nil || len(data) > 1<<20 {
				return "", false
			}
			routing, err := extractTopLevelRouting(data)
			if err != nil || routing.Model != p.model {
				return "", false
			}
			incoming.Body = io.NopCloser(io.MultiReader(bytes.NewReader(data[:routing.modelStart]), strings.NewReader(name), bytes.NewReader(data[routing.modelEnd:])))
			incoming.ContentLength = int64(len(data) + len(name) - len(p.model))
		}
	default:
		return "", false
	}
	return name, true
}
