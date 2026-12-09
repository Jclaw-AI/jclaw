package resource

func withheldResourceCounts(matched []ResourceRecord, readable []ResourceRecord, principal resourcePrincipal) (int, map[string]int) {
	byType := map[string]int{}
	if len(matched) == len(readable) {
		return 0, byType
	}
	readableIDs := make(map[string]struct{}, len(readable))
	for _, record := range readable {
		readableIDs[record.ID] = struct{}{}
	}
	total := 0
	for _, record := range matched {
		if _, ok := readableIDs[record.ID]; ok {
			continue
		}
		if !principal.ownerInCompany(record.Owner) {
			continue
		}
		byType[firstString(record.Type, "other")]++
		total++
	}
	return total, byType
}
