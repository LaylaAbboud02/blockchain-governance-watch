// Package document defines a cleaned document: a title, ordered content
// blocks and site-specific fields. It validates documents (T4-4, T4-5) and
// computes the content hash used for change detection (DED-1, D-22).
package document

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// BlockType identifies the kind of a content block.
type BlockType string

// Block types. Tables are the extra content type required by T4-8 (D-11).
const (
	BlockHeading   BlockType = "heading"
	BlockParagraph BlockType = "paragraph"
	BlockList      BlockType = "list"
	BlockTable     BlockType = "table"
	BlockCode      BlockType = "code"
	BlockQuote     BlockType = "quote"
)

// Block is one structural element of a page. Which fields are set depends on Type:
//
//	heading:   Level (1-6), Text
//	paragraph: Text
//	list:      Ordered, Items
//	table:     Header (optional), Rows
//	code:      Text (whitespace preserved)
//	quote:     Text
type Block struct {
	Type    BlockType  `json:"type"`
	Level   int        `json:"level,omitempty"`
	Text    string     `json:"text,omitempty"`
	Ordered bool       `json:"ordered,omitempty"`
	Items   []string   `json:"items,omitempty"`
	Header  []string   `json:"header,omitempty"`
	Rows    [][]string `json:"rows,omitempty"`
}

// Document is the cleaned content of one page. Fields holds site-specific
// values extracted with selectors (T4-7); values must be strings, string
// slices, integers or booleans.
type Document struct {
	Title  string         `json:"title"`
	Blocks []Block        `json:"blocks"`
	Fields map[string]any `json:"fields"`
}

// MaxTitleLength bounds the title so a broken selector cannot store a whole page as the title.
const MaxTitleLength = 500

// Validate checks the document against the schema and returns every problem
// found, so the logged rejection reason is complete.
func (d Document) Validate() error {
	var errs []error
	title := strings.TrimSpace(d.Title)
	switch {
	case title == "":
		errs = append(errs, errors.New("title is empty"))
	case len(title) > MaxTitleLength:
		errs = append(errs, fmt.Errorf("title is longer than %d bytes", MaxTitleLength))
	}

	if len(d.Blocks) == 0 {
		errs = append(errs, errors.New("document has no content blocks"))
	}
	for i, b := range d.Blocks {
		if err := b.validate(); err != nil {
			errs = append(errs, fmt.Errorf("block %d (%s): %w", i, b.Type, err))
		}
	}

	for key, value := range d.Fields {
		if strings.TrimSpace(key) == "" {
			errs = append(errs, errors.New("field with empty name"))
			continue
		}
		switch value.(type) {
		case string, []string, int, int64, bool:
		default:
			errs = append(errs, fmt.Errorf("field %q has unsupported type %T", key, value))
		}
	}
	return errors.Join(errs...)
}

func (b Block) validate() error {
	switch b.Type {
	case BlockHeading:
		if b.Level < 1 || b.Level > 6 {
			return fmt.Errorf("heading level %d is outside 1-6", b.Level)
		}
		return requireText(b.Text)
	case BlockParagraph, BlockQuote:
		return requireText(b.Text)
	case BlockCode:
		if strings.TrimSpace(b.Text) == "" {
			return errors.New("code is empty")
		}
		return nil
	case BlockList:
		if len(b.Items) == 0 {
			return errors.New("list has no items")
		}
		return nil
	case BlockTable:
		if len(b.Rows) == 0 && len(b.Header) == 0 {
			return errors.New("table has no rows")
		}
		return nil
	default:
		return fmt.Errorf("unknown block type %q", b.Type)
	}
}

func requireText(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("text is empty")
	}
	return nil
}

// Hash returns the hex SHA-256 of the document's canonical JSON encoding.
// It covers only the cleaned content (title, blocks, fields), not raw HTML,
// so markup or asset changes that do not change the content keep the hash.
// encoding/json sorts map keys, so the encoding is deterministic.
func (d Document) Hash() (string, error) {
	canonical, err := d.CanonicalJSON()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// CanonicalJSON returns the deterministic JSON encoding used for hashing.
// A nil Fields map is encoded as {} so it hashes the same as an empty map.
func (d Document) CanonicalJSON() ([]byte, error) {
	if d.Fields == nil {
		d.Fields = map[string]any{}
	}
	data, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encoding document: %w", err)
	}
	return data, nil
}
