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

	// чрезмерная вложенность внутри attrs тоже должна отклоняться
	deepAttrs := `{"type":"doc","content":[{"type":"paragraph","attrs":` + strings.Repeat(`{"a":`, 40) + `1` + strings.Repeat(`}`, 40) + `}]}`
	if _, _, err := ValidateAndExtractPlainText([]byte(deepAttrs)); err == nil {
		t.Fatal("expected error on excessive nesting depth inside attrs")
	}

	// NUL-байт (\u0000) не допускается (иначе Postgres jsonb вернёт 500)
	if _, _, err := ValidateAndExtractPlainText([]byte(`{"type":"doc","content":[{"type":"text","text":"a\u0000b"}]}`)); err == nil {
		t.Fatal("expected error on NUL byte in text")
	}

	// опасные URL-схемы в href/src должны отклоняться
	xssLink := []byte(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"click","marks":[{"type":"link","attrs":{"href":"javascript:alert(1)"}}]}]}]}`)
	if _, _, err := ValidateAndExtractPlainText(xssLink); err == nil {
		t.Fatal("expected error on javascript: href")
	}
	xssImg := []byte(`{"type":"doc","content":[{"type":"image","attrs":{"src":"data:text/html,<script>alert(1)</script>"}}]}`)
	if _, _, err := ValidateAndExtractPlainText(xssImg); err == nil {
		t.Fatal("expected error on data: image src")
	}

	// безопасные https и относительные ссылки разрешены
	safeLink := []byte(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"site","marks":[{"type":"link","attrs":{"href":"https://notely.dev/post"}}]}]},{"type":"image","attrs":{"src":"/media/abc.webp"}}]}`)
	if _, plainSafe, err := ValidateAndExtractPlainText(safeLink); err != nil || plainSafe != "site" {
		t.Fatalf("expected safe URLs to pass, got plain=%q err=%v", plainSafe, err)
	}
}
