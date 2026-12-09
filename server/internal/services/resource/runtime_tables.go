package resource

import (
	"context"
	"fmt"
	"time"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/database"
)

var resourceRuntimeTables = []struct {
	migration string
	tables    []string
}{
	{"0041", []string{"resource_table_rows"}},
	{"0042", []string{"dataset_api_tokens"}},
}

func (s *Service) requireRuntimeTables(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for _, group := range resourceRuntimeTables {
		if err := database.RequireTables(ctx, s.db, group.migration, group.tables...); err != nil {
			return fmt.Errorf("jclaw-resource schema check: %w", err)
		}
	}
	return nil
}
