package vault

import (
	"errors"
	"strings"
	"testing"
)

func catalogSpec(t *testing.T, templateID, key string) FieldSpec {
	t.Helper()
	for _, template := range BuiltinTemplates() {
		if template.ID != templateID {
			continue
		}
		for _, spec := range template.Fields {
			if spec.Key == key {
				return spec
			}
		}
	}
	t.Fatalf("missing %s.%s", templateID, key)
	return FieldSpec{}
}

func TestBuiltinPresetCatalogIsCompleteAndLocalized(t *testing.T) {
	want := map[string][2]string{
		"document.doc_type":                   {"居民身份证", "Passport"},
		"bank_card.bank":                      {"招商银行", "HSBC"},
		"invoice.bank":                        {"中国邮政储蓄银行", "Citibank"},
		"bank_card.card_type":                 {"储蓄卡", "Credit Card"},
		"bank_card.card_network":              {"银联 UnionPay", "American Express"},
		"address.address_type":                {"驿站/代收点", "Pickup Station / Collection Point"},
		"contact.purpose":                     {"注册专用", "Registration Only"},
		"utility_account.service_type":        {"公积金", "Heating"},
		"emergency_health.blood_type":         {"Rh 阴性", "Rh-negative"},
		"emergency_health.emergency_relation": {"配偶", "Colleague"},
		"key_contact.relation":                {"房东", "Doctor"},
		"insurance.policy_type":               {"惠民保", "Travel Insurance"},
		"insurance.insurer":                   {"友邦 AIA", "PICC"},
		"vehicle.insurer":                     {"众安保险", "AIA"},
		"membership.program":                  {"淘宝 88VIP", "Marriott Bonvoy"},
		"membership.tier":                     {"黑卡 / VIP", "Platinum"},
	}
	for path, pair := range want {
		templateID, key, _ := strings.Cut(path, ".")
		spec := catalogSpec(t, templateID, key)
		if spec.Widget != WidgetSelect || !spec.AllowCustom || len(spec.Options) == 0 {
			t.Errorf("%s is not a preset-with-custom select: %+v", path, spec)
			continue
		}
		if !contains(spec.Options, pair[0]) {
			t.Errorf("%s Chinese options missing %q: %v", path, pair[0], spec.Options)
		}
		en := spec.LocalizedOptions("en")
		if !contains(en, pair[1]) {
			t.Errorf("%s English options missing %q: %v", path, pair[1], en)
		}
		ja := spec.LocalizedOptions("ja")
		if len(ja) != len(spec.Options) || len(en) != len(spec.Options) {
			t.Errorf("%s option counts differ: zh=%d en=%d ja=%d", path, len(spec.Options), len(en), len(ja))
		}
		if spec.LocalizedPlaceholder("zh-Hans") == "" || spec.LocalizedPlaceholder("en") == "" || spec.LocalizedPlaceholder("ja") == "" {
			t.Errorf("%s missing a localized placeholder", path)
		}
	}

	for _, template := range BuiltinTemplates() {
		for _, spec := range template.Fields {
			if spec.Key == "gender" {
				continue
			}
			if spec.LocalizedPlaceholder("en") == "" {
				t.Errorf("%s.%s has no English placeholder", template.ID, spec.Key)
			}
			if spec.AllowCustom {
				record := Record{TemplateID: template.ID, Fields: map[string]string{spec.Key: "小众自定义值"}}
				if _, err := record.fields(nil); err != nil {
					t.Errorf("%s.%s rejected a custom value: %v", template.ID, spec.Key, err)
				}
			}
		}
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestStrictSelectStillRejectsUnknownValues(t *testing.T) {
	custom := CustomType{
		ID:   "ct_choice",
		Name: "Choice",
		Fields: []CustomFieldSpec{{
			Key: "choice", Label: "Choice", Widget: WidgetSelect, Options: []string{"a", "b"},
		}},
	}
	types := map[string]CustomType{custom.ID: custom}
	for _, tc := range []struct {
		value string
		want  error
	}{
		{"a", nil},
		{"b", nil},
		{"c", ErrInvalid},
		{" ", ErrInvalid},
	} {
		record := Record{TemplateID: custom.ID, Fields: map[string]string{"choice": tc.value}}
		_, err := record.fields(types)
		if tc.want == nil && err != nil {
			t.Errorf("strict select accepted %q: %v", tc.value, err)
		}
		if tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("strict select %q: got %v, want ErrInvalid", tc.value, err)
		}
	}
}

func TestPresetDraftAcceptsLegacyCustomValue(t *testing.T) {
	service, _, _ := populated(t)
	state, _, err := service.load()
	if err != nil {
		t.Fatal(err)
	}
	for id, record := range state.Records {
		if record.TemplateID != "contact" {
			continue
		}
		if _, err := service.PrepareDraft(Record{ID: id, Fields: map[string]string{"purpose": "小众用途"}}); err != nil {
			t.Fatalf("draft rejected custom preset value: %v", err)
		}
		return
	}
	t.Fatal("no contact record in fixture")
}

func TestCardNetworkSummaryShowsL1Value(t *testing.T) {
	service, _, version := populated(t)
	save(t, service, version, Change{Record: &Record{
		ID: "network-card", SubjectID: "self", TemplateID: "bank_card", Title: "Network card",
		Fields: map[string]string{
			"bank": "招商银行", "card_network": "Visa", "card_type": "信用卡",
			"card_number": "6225880100004321",
		},
	}})
	hit, err := service.Search("Network card", ChannelOwnerUI)
	if err != nil || len(hit.Hits) != 1 {
		t.Fatalf("search: %+v, %v", hit, err)
	}
	if summary := hit.Hits[0].Summary; !strings.Contains(summary, "Visa") || !strings.Contains(summary, "招商银行") {
		t.Fatalf("card network missing from L1 summary: %q", summary)
	}
}
