package tiptap

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const (
	MaxContentBytes = 512 * 1024
	maxNestingDepth = 32
)

var DefaultEmptyDoc = []byte(`{"type":"doc","content":[]}`)

// ValidateAndExtractPlainText проверяет структуру TipTap JSON, глубину вложенности,
// отсутствие NUL-байтов и безопасность URL-схем, а затем извлекает плоский текст для поиска.
func ValidateAndExtractPlainText(raw []byte) ([]byte, string, error) {
	if len(raw) > MaxContentBytes {
		return nil, "", errors.New("content_json exceeds maximum allowed size")
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return nil, "", errors.New("content_json must not contain NUL bytes")
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return DefaultEmptyDoc, "", nil
	}
	if !json.Valid(trimmed) {
		return nil, "", errors.New("content_json must be valid JSON")
	}

	var parsed any
	if err := json.Unmarshal(trimmed, &parsed); err != nil {
		return nil, "", errors.New("content_json must be valid JSON")
	}

	root, ok := parsed.(map[string]any)
	if !ok {
		return nil, "", errors.New("content_json must be a JSON object")
	}
	if rootType, _ := root["type"].(string); rootType != "doc" {
		return nil, "", errors.New("content_json root node must have type \"doc\"")
	}

	if err := validateTree(root, 0, false); err != nil {
		return nil, "", err
	}

	var b strings.Builder
	extractPlainText(root, &b)
	return trimmed, strings.TrimSpace(b.String()), nil
}

func validateTree(v any, depth int, inAttrs bool) error {
	if depth > maxNestingDepth {
		return errors.New("content_json nesting depth exceeded")
	}
	switch val := v.(type) {
	case string:
		if strings.ContainsRune(val, 0) {
			return errors.New("content_json strings must not contain NUL bytes")
		}
	case map[string]any:
		for k, child := range val {
			if strings.ContainsRune(k, 0) {
				return errors.New("content_json keys must not contain NUL bytes")
			}
			if inAttrs && (strings.EqualFold(k, "href") || strings.EqualFold(k, "src")) {
				if s, ok := child.(string); ok {
					if !isSafeURL(s) {
						return errors.New("content_json contains disallowed URL scheme")
					}
				}
			}
			childInAttrs := inAttrs || k == "attrs"
			if err := validateTree(child, depth+1, childInAttrs); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range val {
			if err := validateTree(item, depth+1, inAttrs); err != nil {
				return err
			}
		}
	}
	return nil
}

func isSafeURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	// запрещаем protocol-relative URL (//evil.example), разрешаем только явные схемы или относительные пути
	if strings.HasPrefix(s, "//") {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "?") {
		return true
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto":
		return true
	default:
		return false
	}
}

func extractPlainText(node map[string]any, b *strings.Builder) {
	if text, ok := node["text"].(string); ok && text != "" {
		b.WriteString(text)
	}
	content, ok := node["content"].([]any)
	if !ok {
		return
	}
	for _, rawChild := range content {
		child, ok := rawChild.(map[string]any)
		if !ok {
			continue
		}
		extractPlainText(child, b)
		if t, _ := child["type"].(string); isBlockNode(t) && b.Len() > 0 {
			b.WriteByte('\n')
		}
	}
}

func isBlockNode(t string) bool {
	switch t {
	case "paragraph", "heading", "blockquote", "codeBlock", "listItem", "horizontalRule":
		return true
	default:
		return false
	}
}
