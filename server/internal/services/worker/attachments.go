package worker

import "strings"

func normalizeAttachments(value any) []map[string]any {
	out := []map[string]any{}
	var list []any
	switch typed := value.(type) {
	case []any:
		list = typed
	case []map[string]any:
		list = make([]any, 0, len(typed))
		for _, item := range typed {
			list = append(list, item)
		}
	case []map[string]string:
		list = make([]any, 0, len(typed))
		for _, item := range typed {
			row := map[string]any{}
			for key, value := range item {
				row[key] = value
			}
			list = append(list, row)
		}
	default:
		return out
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fileID := strings.TrimSpace(firstString(stringFromAny(m["file_id"]), stringFromAny(m["id"])))
		if fileID == "" {
			continue
		}
		out = append(out, map[string]any{
			"file_id": fileID,
			"name":    stringFromAny(m["name"]),
			"mime":    stringFromAny(m["mime"]),
			"url":     firstString(stringFromAny(m["url"]), "/api/resources/files/"+fileID),
		})
		if len(out) >= 12 {
			break
		}
	}
	return out
}
