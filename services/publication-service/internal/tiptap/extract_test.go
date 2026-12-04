package tiptap

import (
	"strings"
	"testing"
)

func TestValidateAndExtractPlainText(t *testing.T) {
	raw := []byte(`{"type":"doc","content":[{"type":"heading","content":[{"type":"text","text":"Привет"}]},{"type":"paragraph","content":[{"type":"text","text":"Мир "},{"type":"text","text":"Notely"}]}]}`)
	norm, plain, err := ValidateAndExtractPlainText(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(norm) == 0 {
		t.Fatal("expected normalized JSON")
	}
	if plain != "Привет\nМир Notely" {
		t.Fatalf("plain = %q, want %q", plain, "Привет\nМир Notely")
	}

	// пустой ввод -> дефолтный пустой документ
	def, plain2, err := ValidateAndExtractPlainText(nil)
	if err != nil || string(def) != string(DefaultEmptyDoc) || plain2 != "" {
		t.Fatalf("unexpected empty doc result: %q %q %v", def, plain2, err)
	}

	// невалидный JSON или неверный root type
	if _, _, err := ValidateAndExtractPlainText([]byte(`not-json`)); err == nil {
		t.Fatal("expected error on invalid JSON")
	}
	if _, _, err := ValidateAndExtractPlainText([]byte(`{"type":"paragraph"}`)); err == nil {
		t.Fatal("expected error when root type != doc")
	}

	// защита от чрезмерной вложенности
	deep := strings.Repeat(`{"type":"doc","content":[`, 40) + `{"type":"text","text":"x"}` + strings.Repeat(`]}`, 40)
	if _, _, err := ValidateAndExtractPlainText([]byte(deep)); err == nil {
		t.Fatal("expected error on excessive nesting depth")
	}
}
