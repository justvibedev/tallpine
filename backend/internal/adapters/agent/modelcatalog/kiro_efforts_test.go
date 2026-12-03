package modelcatalog

import (
	"slices"
	"testing"
)

// B872: Kiro's model list (kiro-cli 3.1 shape below) names no effort levels,
// so Settings role pickers hid effort for Kiro. Every model carries Kiro's set.
func TestParseKiroModelsCarriesEffortLevels(t *testing.T) {
	t.Parallel()
	output := []byte(`{"models":[` +
		`{"model_name":"auto","description":"Models chosen by task","model_id":"auto","context_window_tokens":1000000,"rate_multiplier":1.0,"rate_unit":"Credit"},` +
		`{"model_name":"claude-sonnet-5.5","description":"Claude Sonnet 5.5","model_id":"claude-sonnet-5.5","context_window_tokens":1000000,"rate_multiplier":1.3,"rate_unit":"Credit"}` +
		`],"default_model":"auto"}`)
	models, err := commandSpecs["kiro"].parser(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %+v, want 2", models)
	}
	// default_model marks the default (normalize sorts it first), so a role
	// with no model override still gets an effort picker.
	if !models[0].IsDefault || models[0].ID != "auto" || models[1].IsDefault {
		t.Fatalf("models = %+v, want auto as the only default", models)
	}
	want := []string{"low", "medium", "high", "xhigh", "max"}
	for _, model := range models {
		if !slices.Equal(model.Efforts, want) {
			t.Fatalf("%s efforts = %v, want %v", model.ID, model.Efforts, want)
		}
	}
	// Each model owns its slice: editing one must not change the shared set.
	models[0].Efforts[0] = "changed"
	if models[1].Efforts[0] != "low" {
		t.Fatal("models share one efforts slice")
	}
}
