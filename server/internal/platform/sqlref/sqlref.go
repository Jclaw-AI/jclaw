package sqlref

const canonicalUUIDPattern = `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`

func UUIDOrNull(param string) string {
	return "(CASE WHEN " + param + "::text ~ '" + canonicalUUIDPattern + "' THEN " + param + "::text::uuid END)"
}

func IDOrLegacy(idCol, legacyCol, param string) string {
	return "(" + idCol + " = " + UUIDOrNull(param) + " OR " + legacyCol + " = " + param + "::text)"
}

func UUIDEq(col, param string) string {
	return "(" + col + " = " + UUIDOrNull(param) + ")"
}

func UUIDNe(col, param string) string {
	return "(" + param + "::text IS NOT NULL AND " + col + " IS DISTINCT FROM " + UUIDOrNull(param) + ")"
}

func UUIDInCSV(col, csvParam string) string {
	return "(" + col + " = ANY(ARRAY(SELECT x::uuid FROM unnest(string_to_array(" + csvParam + "::text, ',')) AS x WHERE x ~ '" + canonicalUUIDPattern + "')))"
}

func UUIDInList(col string, params []string) string {
	out := "(" + col + " IN ("
	for i, p := range params {
		if i > 0 {
			out += ", "
		}
		out += UUIDOrNull(p)
	}
	return out + "))"
}

func UUIDEqOnce(col, expr string) string {
	return "(" + col + " = (SELECT CASE WHEN sqlref_v ~ '" + canonicalUUIDPattern + "' THEN sqlref_v::uuid END FROM (SELECT (" + expr + ")::text AS sqlref_v) AS sqlref_s))"
}
