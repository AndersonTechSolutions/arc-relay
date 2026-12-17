package parser

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFlattenContentOmitsToolResultImages(t *testing.T) {
	b64 := strings.Repeat("iVBORw0KGgoAAAANSUhEUg", 500)
	raw := json.RawMessage(`[{"type":"tool_result","tool_use_id":"x","content":[` +
		`{"type":"text","text":"Successfully captured screenshot"},` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + b64 + `"}}]}]`)

	got, err := flattenContent(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "iVBORw0KGgo") || strings.Contains(got, `"base64"`) {
		t.Fatalf("image payload kept in flattened content (%d bytes)", len(got))
	}
	for _, want := range []string{"[TOOL_RESULT]", "Successfully captured screenshot", imageOmitted} {
		if !strings.Contains(got, want) {
			t.Errorf("flattened content missing %q: %s", want, got)
		}
	}
}

func TestOmitImagesLeavesOtherContentUnchanged(t *testing.T) {
	for _, raw := range []string{
		`"plain string result"`,
		`[{"type":"text","text":"no images here"}]`,
		`{"unexpected":"shape"}`,
	} {
		if got := string(omitImages(json.RawMessage(raw))); got != raw {
			t.Errorf("omitImages(%s) = %s; want unchanged", raw, got)
		}
	}
}
