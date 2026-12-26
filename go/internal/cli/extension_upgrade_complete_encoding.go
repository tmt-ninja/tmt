package cli

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"maps"
	"slices"
)

// encodeCompleteExtensionUpgradePlan implements complete.rs::Plan::document.
// The caller owns framing. An oversized or invalid plan cannot carry approval.
func encodeCompleteExtensionUpgradePlan(plan *completeExtensionUpgradePlan) ([]byte, error) {
	missing, providers := plan.orderedOffers()
	doc := struct {
		Version   int                                `json:"version"`
		Installed completeExtensionInstalledDocument `json:"installed"`
		Missing   []orderedDocument                  `json:"missing"`
		Providers []orderedDocument                  `json:"providers"`
	}{
		Version: 2, Installed: plan.installedDocument(), Missing: missing, Providers: providers,
	}
	wire, err := jsonv2.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if decodeCompleteExtensionUpgradePlan(wire) == nil {
		return nil, errors.New("invalid or oversized complete extension upgrade plan")
	}
	return wire, nil
}

func (plan *completeExtensionUpgradePlan) withDefaults(extensionConsent bool) *completeExtensionUpgradePlan {
	result := *plan
	result.missing = make([]map[string]any, len(plan.missing))
	result.providers = make([]map[string]any, len(plan.providers))
	for i, row := range plan.missing {
		result.missing[i] = maps.Clone(row)
		result.missing[i]["selected"] = extensionConsent && row["status"] == "pending"
	}
	for i, row := range plan.providers {
		result.providers[i] = maps.Clone(row)
		result.providers[i]["selected"] = false
	}
	return &result
}

// toggleSelection applies the native chooser rule to an editable plan.
func (plan *completeExtensionUpgradePlan) toggleSelection(index int) string {
	if index < 0 || index >= len(plan.missing)+len(plan.providers) {
		return ""
	}
	var row map[string]any
	if index < len(plan.missing) {
		row = plan.missing[index]
	} else {
		row = plan.providers[index-len(plan.missing)]
	}
	if row["status"] != "pending" {
		return "This item needs the displayed recovery command."
	}
	row["selected"] = row["selected"] != true

	var remote, page map[string]any
	for _, offer := range plan.missing {
		switch offer["product"] {
		case "remote":
			remote = offer
		case "page":
			page = offer
		}
	}
	if remote == nil || page == nil || page["selected"] != true || remote["selected"] == true {
		return ""
	}
	switch row["product"] {
	case "remote":
		page["selected"] = false
		return "The page extension was unchecked because it needs Remote."
	case "page":
		if remote["status"] != "pending" {
			page["selected"] = false
			return "Remote needs attention before the page extension can be installed."
		}
		remote["selected"] = true
		return "Remote was checked because the page extension needs it."
	}
	return ""
}

type completeExtensionConsentResult struct {
	Products  []any             `json:"products"`
	Providers []orderedDocument `json:"providers"`
}

// withoutConsent implements complete.rs::Plan::without_consent. Missing offers
// replace any installed entries for the same product.
func (plan *completeExtensionUpgradePlan) withoutConsent() completeExtensionConsentResult {
	products, missing, providers := plan.orderedRows()
	for _, pending := range plan.installed.Pending {
		products = append(products, orderedDocument{
			{"product", pending.Product}, {"status", "consentRequired"}, {"version", pending.Version},
			{"availableVersion", pending.Selected}, {"hint", "tmt upgrade --yes"},
		})
	}
	products = plan.excludeMissingProducts(products)
	for _, row := range missing {
		row.requireConsent()
		products = append(products, row)
	}
	for _, row := range providers {
		row.requireConsent()
	}
	return completeExtensionConsentResult{Products: products, Providers: providers}
}

func (plan *completeExtensionUpgradePlan) excludeMissingProducts(products []any) []any {
	return slices.DeleteFunc(products, func(row any) bool {
		return slices.ContainsFunc(plan.missing, func(offer map[string]any) bool {
			return completeProductField(row, "product") == offer["product"]
		})
	})
}

func completeProductField(value any, field string) any {
	switch row := value.(type) {
	case extensionUpgradePlanRow:
		switch field {
		case "product":
			return row.Product
		case "status":
			return row.Status
		}
	case orderedDocument:
		return row.get(field)
	}
	return nil
}

func (plan *completeExtensionUpgradePlan) orderedInstalledRows() []any {
	products := make([]any, 0, len(plan.installed.Products))
	if plan.wire == nil {
		for _, row := range plan.installed.Products {
			products = append(products, row)
		}
	} else {
		installed := readCompleteWireValue(plan.wire["installed"]).(orderedDocument)
		products = installed.get("products").([]any)
	}

	return products
}

type completeExtensionInstalledDocument struct {
	Products []any                         `json:"products"`
	Pending  []extensionUpgradePlanPending `json:"pending"`
}

func (plan *completeExtensionUpgradePlan) installedDocument() completeExtensionInstalledDocument {
	return completeExtensionInstalledDocument{Products: plan.orderedInstalledRows(), Pending: plan.installed.Pending}
}

func (plan *completeExtensionUpgradePlan) orderedRows() ([]any, []orderedDocument, []orderedDocument) {
	missing, providers := plan.orderedOffers()
	return plan.orderedInstalledRows(), missing, providers
}

func (plan *completeExtensionUpgradePlan) orderedOffers() ([]orderedDocument, []orderedDocument) {
	missing := orderedCompleteOffers(plan.missing, plan.wire["missing"], "product",
		"product", "action", "version", "channel", "previous", "status", "selected", "message", "hint")
	providers := orderedCompleteOffers(plan.providers, plan.wire["providers"], "provider",
		"provider", "status", "selected", "skills", "hooks", "message", "hint")
	return missing, providers
}

func orderedCompleteOffers(rows []map[string]any, raw jsontext.Value, identity string, keys ...string) []orderedDocument {
	original := make(map[any]orderedDocument)
	if raw != nil {
		for _, value := range readCompleteWireValue(raw).([]any) {
			row := value.(orderedDocument)
			original[row.get(identity)] = row
		}
	}
	result := make([]orderedDocument, 0, len(rows))
	for _, row := range rows {
		if prior, ok := original[row[identity]]; ok {
			for i := range prior {
				switch prior[i].name {
				case "status", "selected":
					prior[i].value = row[prior[i].name]
				}
			}
			result = append(result, prior)
			continue
		}
		ordered := orderCompleteFields(row, keys...)
		for i := range ordered {
			switch ordered[i].name {
			case "skills":
				ordered[i].value = orderedCompleteOffers(completeScopeObjects(ordered[i].value), nil, "", "name", "path")
			case "hooks":
				ordered[i].value = orderedCompleteOffers(completeScopeObjects(ordered[i].value), nil, "",
					"path", "launcher", "before", "after", "events", "usage")
			}
		}
		result = append(result, ordered)
	}
	return result
}

func completeScopeObjects(value any) []map[string]any {
	items := value.([]any)
	rows := make([]map[string]any, 0, len(items))
	for _, item := range items {
		rows = append(rows, item.(map[string]any))
	}
	return rows
}

func orderCompleteFields(row map[string]any, keys ...string) orderedDocument {
	result := make(orderedDocument, 0, len(row))
	for _, key := range keys {
		if value, ok := row[key]; ok {
			result = append(result, orderedField{key, value})
		}
	}
	return result
}

func (row orderedDocument) requireConsent() {
	for i, field := range row {
		if field.name == "status" && field.value == "pending" {
			row[i].value = "consentRequired"
			return
		}
	}
}

// The plan decoder already validated these values and their depth. Preserve
// native's first insertion order, last duplicate value and arbitrary numbers.
func readCompleteWireValue(raw jsontext.Value) any {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	return readOrderedCompleteValue(decoder)
}

func readOrderedCompleteValue(decoder *json.Decoder) any {
	token, _ := decoder.Token()
	switch token {
	case json.Delim('{'):
		row := orderedDocument{}
		positions := make(map[string]int)
		for decoder.More() {
			key, _ := decoder.Token()
			name := key.(string)
			value := readOrderedCompleteValue(decoder)
			if position, ok := positions[name]; ok {
				row[position].value = value
			} else {
				positions[name] = len(row)
				row = append(row, orderedField{name, value})
			}
		}
		_, _ = decoder.Token()
		return row
	case json.Delim('['):
		items := []any{}
		for decoder.More() {
			items = append(items, readOrderedCompleteValue(decoder))
		}
		_, _ = decoder.Token()
		return items
	default:
		return normalizeCompleteScopeValue(token)
	}
}
