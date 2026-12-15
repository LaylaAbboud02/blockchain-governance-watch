package chunk

import (
	"fmt"
	"strings"
)

// SourceText returns the stored text a span points into: a block's text, a
// list item, a table header or row (cells joined with " | "), the title or
// a field value.
func SourceText(d Doc, sp Span) (string, error) {
	switch sp.Part {
	case "title":
		return d.Title, nil
	case "field":
		return fieldValue(d.Fields, sp.Field)
	}
	if sp.Block < 0 || sp.Block >= len(d.Blocks) {
		return "", fmt.Errorf("block %d out of range", sp.Block)
	}
	b := d.Blocks[sp.Block]
	switch sp.Part {
	case "text":
		return b.Text, nil
	case "item":
		if sp.Index < 0 || sp.Index >= len(b.Items) {
			return "", fmt.Errorf("item %d out of range", sp.Index)
		}
		return b.Items[sp.Index], nil
	case "header":
		return strings.Join(b.Header, " | "), nil
	case "row":
		if sp.Index < 0 || sp.Index >= len(b.Rows) {
			return "", fmt.Errorf("row %d out of range", sp.Index)
		}
		return strings.Join(b.Rows[sp.Index], " | "), nil
	}
	return "", fmt.Errorf("unknown span part %q", sp.Part)
}

func fieldValue(fields map[string]any, path string) (string, error) {
	name, idx, isIndex := path, 0, false
	if i := strings.IndexByte(path, '['); i > 0 && strings.HasSuffix(path, "]") {
		name, isIndex = path[:i], true
		if _, err := fmt.Sscanf(path[i:], "[%d]", &idx); err != nil {
			return "", fmt.Errorf("bad field path %q", path)
		}
	}
	v, ok := fields[name]
	if !ok {
		return "", fmt.Errorf("no field %q", name)
	}
	if isIndex {
		list, ok := v.([]any)
		if !ok || idx < 0 || idx >= len(list) {
			return "", fmt.Errorf("field path %q out of range", path)
		}
		v = list[idx]
	}
	return scalar(v), nil
}

// Verify checks that every span of c maps its evidence exactly to the
// stored source (faithful source mapping, safeguard 4).
func Verify(d Doc, c Chunk) error {
	for i, sp := range c.Spans {
		src, err := SourceText(d, sp)
		if err != nil {
			return fmt.Errorf("span %d: %w", i, err)
		}
		if sp.Start < 0 || sp.End > len(src) || sp.Start > sp.End || sp.EvStart < 0 || sp.EvEnd > len(c.Evidence) || sp.EvStart > sp.EvEnd {
			return fmt.Errorf("span %d: offsets out of range", i)
		}
		if c.Evidence[sp.EvStart:sp.EvEnd] != src[sp.Start:sp.End] {
			return fmt.Errorf("span %d: evidence %q differs from source %q", i, c.Evidence[sp.EvStart:sp.EvEnd], src[sp.Start:sp.End])
		}
	}
	return nil
}
