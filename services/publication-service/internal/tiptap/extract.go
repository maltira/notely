package tiptap

import (
	"encoding/json"
	"errors"
	"strings"
)

const (
	MaxContentBytes = 512 * 1024
	maxNestingDepth = 32
)

var DefaultEmptyDoc = []byte(`{"type":"doc","content":[]}`)

type node struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Content []node `json:"content"`
}

// ValidateAndExtractPlainText проверяет структуру TipTap JSON и извлекает плоский текст для поиска.
func ValidateAndExtractPlainText(raw []byte) ([]byte, string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return DefaultEmptyDoc, "", nil
	}
	if len(raw) > MaxContentBytes {
		return nil, "", errors.New("content_json exceeds maximum allowed size")
	}
	if !json.Valid(raw) {
		return nil, "", errors.New("content_json must be valid JSON")
	}

	var root node
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, "", errors.New("content_json must be a JSON object")
	}
	if root.Type != "doc" {
		return nil, "", errors.New("content_json root node must have type \"doc\"")
	}

	var b strings.Builder
	if err := walkNode(&root, 0, &b); err != nil {
		return nil, "", err
	}
	return []byte(trimmed), strings.TrimSpace(b.String()), nil
}

func walkNode(n *node, depth int, b *strings.Builder) error {
	if depth > maxNestingDepth {
		return errors.New("content_json nesting depth exceeded")
	}
	if n.Text != "" {
		b.WriteString(n.Text)
	}
	for i := range n.Content {
		child := &n.Content[i]
		if err := walkNode(child, depth+1, b); err != nil {
			return err
		}
		if isBlockNode(child.Type) && b.Len() > 0 {
			b.WriteByte('\n')
		}
	}
	return nil
}

func isBlockNode(t string) bool {
	switch t {
	case "paragraph", "heading", "blockquote", "codeBlock", "listItem", "horizontalRule":
		return true
	default:
		return false
	}
}
