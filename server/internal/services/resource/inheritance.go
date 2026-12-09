package resource

import (
	"context"
	"strings"
)

const visibilityInherit = "inherit"

func isInheritVisibility(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), visibilityInherit)
}

type effectiveScope struct {
	Visibility string
	ACL        map[string]any
}

type aclResolver struct {
	folders map[string]FolderRecord
	memo    map[string]effectiveScope
}

func newACLResolver(folders []FolderRecord) *aclResolver {
	index := make(map[string]FolderRecord, len(folders))
	for _, f := range folders {
		index[strings.TrimSpace(f.ID)] = f
	}
	return &aclResolver{folders: index, memo: map[string]effectiveScope{}}
}

func (s *Service) newResolver(ctx context.Context) *aclResolver {
	folders, err := s.listFolders(ctx)
	if err != nil {
		folders = nil
	}
	return newACLResolver(folders)
}

func (rr *aclResolver) folderScope(id string) effectiveScope {
	id = strings.TrimSpace(id)
	if id == "" {
		return effectiveScope{Visibility: "private"}
	}
	if cached, ok := rr.memo[id]; ok {
		return cached
	}

	rr.memo[id] = effectiveScope{Visibility: "private"}
	folder, ok := rr.folders[id]
	if !ok {
		return effectiveScope{Visibility: "private"}
	}
	var scope effectiveScope
	if isInheritVisibility(folder.Visibility) {
		scope = rr.folderScope(folder.ParentID)
	} else {
		scope = effectiveScope{Visibility: normalizeVisibility(folder.Visibility), ACL: folder.ACL}
	}
	rr.memo[id] = scope
	return scope
}

func (rr *aclResolver) resolveResource(record ResourceRecord) ResourceRecord {
	if !isInheritVisibility(record.Visibility) {
		return record
	}
	scope := rr.folderScope(record.FolderID)
	record.Visibility = scope.Visibility
	record.ACL = scope.ACL
	return record
}

func (rr *aclResolver) resolveFolder(folder FolderRecord) FolderRecord {
	if !isInheritVisibility(folder.Visibility) {
		return folder
	}
	scope := rr.folderScope(folder.ParentID)
	folder.Visibility = scope.Visibility
	folder.ACL = scope.ACL
	return folder
}

func (rr *aclResolver) canReadResolved(record ResourceRecord, principal resourcePrincipal) bool {
	return canReadResource(rr.resolveResource(record), principal)
}

func (rr *aclResolver) canEditResolved(record ResourceRecord, principal resourcePrincipal) bool {
	return canEditResource(rr.resolveResource(record), principal)
}

func (rr *aclResolver) canReadFolderResolved(folder FolderRecord, principal resourcePrincipal) bool {
	return canReadResource(folderAsResource(rr.resolveFolder(folder)), principal)
}

func (rr *aclResolver) canEditFolderResolved(folder FolderRecord, principal resourcePrincipal) bool {
	return canEditResource(folderAsResource(rr.resolveFolder(folder)), principal)
}

func (rr *aclResolver) readableResourcesResolved(records []ResourceRecord, principal resourcePrincipal) []ResourceRecord {
	out := make([]ResourceRecord, 0, len(records))
	for _, record := range records {
		if rr.canReadResolved(record, principal) {
			out = append(out, record)
		}
	}
	return out
}
