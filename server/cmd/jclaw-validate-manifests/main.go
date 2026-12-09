package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/authz"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/manifest"
)

func main() {
	dir := firstNonEmpty(os.Getenv("JCLAW_MANIFEST_DIR"), filepath.Join("config", "manifests"))
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		log.Fatalf("scan manifests: %v", err)
	}
	if len(files) == 0 {
		log.Fatalf("no manifest files found in %s", dir)
	}

	catalog := map[string]struct{}{}
	for _, permission := range authz.Permissions() {
		catalog[permission.Key] = struct{}{}
	}

	var problems []string
	for _, file := range files {
		m, err := manifest.LoadFromFile(file)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		local := map[string]struct{}{}
		for _, permission := range m.Permissions {
			key := strings.TrimSpace(permission.Key)
			if key == "" {
				problems = append(problems, fmt.Sprintf("%s: manifest permission key is required", file))
				continue
			}
			local[key] = struct{}{}
		}
		for _, issue := range validateMenuPermissions(file, m.Menus, local, catalog) {
			problems = append(problems, issue)
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Fprintln(os.Stderr, problem)
		}
		os.Exit(1)
	}
	fmt.Printf("validated %d manifest files in %s\n", len(files), dir)
}

func validateMenuPermissions(file string, menus []manifest.MenuItem, local map[string]struct{}, catalog map[string]struct{}) []string {
	var problems []string
	for _, item := range menus {
		permission := strings.TrimSpace(item.Permission)
		if permission != "" {
			if _, ok := local[permission]; !ok {
				if _, ok := catalog[permission]; !ok {
					problems = append(problems, fmt.Sprintf("%s: menu %q references unknown permission %q", file, item.Key, permission))
				}
			}
		}
		problems = append(problems, validateMenuPermissions(file, item.Children, local, catalog)...)
	}
	return problems
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
