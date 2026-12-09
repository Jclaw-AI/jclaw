package migrations

import (
	"embed"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed sql/*.sql
var migrationFS embed.FS

var migrationNamePattern = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

type Migration struct {
	Version int
	Name    string
	Path    string
	SQL     string
}

func List() ([]Migration, error) {
	entries, err := migrationFS.ReadDir("sql")
	if err != nil {
		return nil, err
	}
	out := make([]Migration, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		filename := entry.Name()
		match := migrationNamePattern.FindStringSubmatch(filename)
		if match == nil {
			return nil, fmt.Errorf("invalid migration filename %q", filename)
		}
		version, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, fmt.Errorf("invalid migration version %q: %w", filename, err)
		}
		body, err := migrationFS.ReadFile(path.Join("sql", filename))
		if err != nil {
			return nil, err
		}
		out = append(out, Migration{
			Version: version,
			Name:    strings.TrimSpace(match[2]),
			Path:    path.Join("sql", filename),
			SQL:     strings.TrimSpace(string(body)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Version < out[j].Version
	})
	if err := Validate(out); err != nil {
		return nil, err
	}
	return out, nil
}

func Validate(items []Migration) error {
	seen := map[int]string{}
	last := 0
	for _, item := range items {
		if item.Version <= 0 {
			return fmt.Errorf("migration %q has invalid version %d", item.Path, item.Version)
		}
		if item.Name == "" {
			return fmt.Errorf("migration %q has empty name", item.Path)
		}
		if item.SQL == "" {
			return fmt.Errorf("migration %q has empty SQL", item.Path)
		}
		if previous, ok := seen[item.Version]; ok {
			return fmt.Errorf("duplicate migration version %04d: %s and %s", item.Version, previous, item.Path)
		}
		if item.Version <= last {
			return fmt.Errorf("migration version %04d is out of order", item.Version)
		}
		seen[item.Version] = item.Path
		last = item.Version
	}
	return nil
}

func Plan(applied map[int]bool, items []Migration) []Migration {
	pending := make([]Migration, 0, len(items))
	for _, item := range items {
		if applied[item.Version] {
			continue
		}
		pending = append(pending, item)
	}
	return pending
}
