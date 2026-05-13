package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"model-test-platform/server/internal/config"
	"model-test-platform/server/internal/platform/database"
	"model-test-platform/server/internal/platform/logger"

	"gorm.io/gorm"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type migration struct {
	Version string
	Name    string
	Up      func(context.Context, *gorm.DB) error
	Down    func(context.Context, *gorm.DB) error
}

var migrations = []migration{
	{
		Version: "000001",
		Name:    "domain_schema",
		Up: func(ctx context.Context, db *gorm.DB) error {
			return execSQLFile(ctx, db, "migrations/000001_domain_schema.up.sql")
		},
		Down: func(ctx context.Context, db *gorm.DB) error {
			return execSQLFile(ctx, db, "migrations/000001_domain_schema.down.sql")
		},
	},
	{
		Version: "000002",
		Name:    "call_profiles",
		Up: func(ctx context.Context, db *gorm.DB) error {
			return migrateCallProfilesUp(ctx, db)
		},
		Down: func(ctx context.Context, db *gorm.DB) error {
			return execSQLFile(ctx, db, "migrations/000002_call_profiles.down.sql")
		},
	},
	{
		Version: "000003",
		Name:    "suite_target_candidates",
		Up: func(ctx context.Context, db *gorm.DB) error {
			return execSQLFile(ctx, db, "migrations/000003_suite_target_candidates.up.sql")
		},
		Down: func(ctx context.Context, db *gorm.DB) error {
			return execSQLFile(ctx, db, "migrations/000003_suite_target_candidates.down.sql")
		},
	},
	{
		Version: "000004",
		Name:    "suite_case_version_binding",
		Up: func(ctx context.Context, db *gorm.DB) error {
			return migrateSuiteCaseVersionBindingUp(ctx, db)
		},
		Down: func(ctx context.Context, db *gorm.DB) error {
			return execSQLFile(ctx, db, "migrations/000004_suite_case_version_binding.down.sql")
		},
	},
}

func migrateCallProfilesUp(ctx context.Context, db *gorm.DB) error {
	if err := execSQLFile(ctx, db, "migrations/000002_call_profiles.up.sql", "ALTER TABLE"); err != nil {
		return err
	}
	columnAdds := map[string][]string{
		"jobs": {
			"target_candidate_id BIGINT UNSIGNED NULL",
			"adapter_id VARCHAR(96) NOT NULL DEFAULT ''",
			"endpoint_family VARCHAR(128) NOT NULL DEFAULT ''",
			"invocation_mode VARCHAR(32) NOT NULL DEFAULT ''",
			"profile_source VARCHAR(64) NOT NULL DEFAULT ''",
			"profile_snapshot JSON NULL",
		},
		"attempts": {
			"endpoint_family VARCHAR(128) NOT NULL DEFAULT ''",
			"invocation_mode VARCHAR(32) NOT NULL DEFAULT ''",
			"profile_source VARCHAR(64) NOT NULL DEFAULT ''",
			"profile_snapshot JSON NULL",
		},
		"async_tasks": {
			"endpoint_family VARCHAR(128) NOT NULL DEFAULT ''",
			"invocation_mode VARCHAR(32) NOT NULL DEFAULT ''",
			"profile_source VARCHAR(64) NOT NULL DEFAULT ''",
			"profile_snapshot JSON NULL",
		},
		"results": {
			"target_candidate_id BIGINT UNSIGNED NULL",
			"adapter_id VARCHAR(96) NOT NULL DEFAULT ''",
			"endpoint_family VARCHAR(128) NOT NULL DEFAULT ''",
			"invocation_mode VARCHAR(32) NOT NULL DEFAULT ''",
			"profile_source VARCHAR(64) NOT NULL DEFAULT ''",
			"profile_snapshot JSON NULL",
		},
	}
	for table, specs := range columnAdds {
		for _, spec := range specs {
			column := strings.Fields(spec)[0]
			if db.Migrator().HasColumn(table, column) {
				continue
			}
			if err := db.WithContext(ctx).Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", table, spec)).Error; err != nil {
				return fmt.Errorf("add %s.%s: %w", table, column, err)
			}
		}
	}
	indexAdds := map[string]map[string]string{
		"jobs": {
			"idx_jobs_target_candidate_id": "target_candidate_id",
			"idx_jobs_adapter_id":          "adapter_id",
			"idx_jobs_endpoint_family":     "endpoint_family",
			"idx_jobs_invocation_mode":     "invocation_mode",
			"idx_jobs_profile_source":      "profile_source",
		},
		"attempts": {
			"idx_attempts_endpoint_family": "endpoint_family",
			"idx_attempts_invocation_mode": "invocation_mode",
			"idx_attempts_profile_source":  "profile_source",
		},
		"async_tasks": {
			"idx_async_tasks_endpoint_family": "endpoint_family",
			"idx_async_tasks_invocation_mode": "invocation_mode",
			"idx_async_tasks_profile_source":  "profile_source",
		},
		"results": {
			"idx_results_target_candidate_id": "target_candidate_id",
			"idx_results_adapter_id":          "adapter_id",
			"idx_results_endpoint_family":     "endpoint_family",
			"idx_results_invocation_mode":     "invocation_mode",
			"idx_results_profile_source":      "profile_source",
		},
	}
	for table, indexes := range indexAdds {
		for indexName, column := range indexes {
			if db.Migrator().HasIndex(table, indexName) {
				continue
			}
			if err := db.WithContext(ctx).Exec(fmt.Sprintf("CREATE INDEX %s ON %s (%s)", indexName, table, column)).Error; err != nil {
				return fmt.Errorf("create index %s: %w", indexName, err)
			}
		}
	}
	return nil
}

func migrateSuiteCaseVersionBindingUp(ctx context.Context, db *gorm.DB) error {
	if db.Migrator().HasColumn("suite_cases", "version_binding") {
		return db.WithContext(ctx).Exec(`
			UPDATE suite_cases sc
			JOIN test_cases tc ON tc.id = sc.test_case_id
			SET sc.version_binding = 'follow_latest',
			    sc.test_case_version_id = tc.current_version_id
			WHERE tc.current_version_id IS NOT NULL
			  AND (sc.version_binding = 'follow_latest' OR sc.version_binding = '' OR sc.version_binding IS NULL)
		`).Error
	}
	return execSQLFile(ctx, db, "migrations/000004_suite_case_version_binding.up.sql")
}

func main() {
	direction := flag.String("direction", "up", "migration direction: up, down, status")
	steps := flag.Int("steps", 0, "number of migrations to apply or rollback; 0 means all")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}
	log, err := logger.New(cfg.Logging)
	if err != nil {
		panic(err)
	}
	defer func() { _ = log.Sync() }()

	db, err := database.Open(cfg.Database)
	if err != nil {
		log.Error("failed to open database", logger.Error(err))
		os.Exit(1)
	}
	defer func() {
		if err := database.Close(db); err != nil {
			log.Warn("failed to close database", logger.Error(err))
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := ensureMigrationTable(ctx, db); err != nil {
		log.Error("failed to initialize migration table", logger.Error(err))
		os.Exit(1)
	}

	switch *direction {
	case "up":
		err = migrateUp(ctx, db, *steps, log)
	case "down":
		err = migrateDown(ctx, db, *steps, log)
	case "status":
		err = printStatus(ctx, db)
	default:
		err = fmt.Errorf("unsupported migration direction %q", *direction)
	}
	if err != nil {
		log.Error("migration command failed", logger.Error(err))
		os.Exit(1)
	}
}

func ensureMigrationTable(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version VARCHAR(64) PRIMARY KEY,
			name VARCHAR(255) NOT NULL,
			applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	`).Error
}

func migrateUp(ctx context.Context, db *gorm.DB, steps int, log *logger.Logger) error {
	applied, err := appliedVersions(ctx, db)
	if err != nil {
		return err
	}
	count := 0
	for _, m := range migrations {
		if applied[m.Version] {
			continue
		}
		if steps > 0 && count >= steps {
			break
		}
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := m.Up(ctx, tx); err != nil {
				return err
			}
			return tx.Exec(`INSERT INTO schema_migrations (version, name) VALUES (?, ?)`, m.Version, m.Name).Error
		}); err != nil {
			return fmt.Errorf("apply migration %s %s: %w", m.Version, m.Name, err)
		}
		log.Info("migration applied", logger.String("version", m.Version), logger.String("name", m.Name))
		count++
	}
	return nil
}

func migrateDown(ctx context.Context, db *gorm.DB, steps int, log *logger.Logger) error {
	applied, err := appliedVersions(ctx, db)
	if err != nil {
		return err
	}
	count := 0
	for i := len(migrations) - 1; i >= 0; i-- {
		m := migrations[i]
		if !applied[m.Version] {
			continue
		}
		if steps > 0 && count >= steps {
			break
		}
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := m.Down(ctx, tx); err != nil {
				return err
			}
			if tableExists := tx.Migrator().HasTable("schema_migrations"); tableExists {
				return tx.Exec(`DELETE FROM schema_migrations WHERE version = ?`, m.Version).Error
			}
			return nil
		}); err != nil {
			return fmt.Errorf("rollback migration %s %s: %w", m.Version, m.Name, err)
		}
		log.Info("migration rolled back", logger.String("version", m.Version), logger.String("name", m.Name))
		count++
	}
	return nil
}

func appliedVersions(ctx context.Context, db *gorm.DB) (map[string]bool, error) {
	type row struct {
		Version string
	}
	var rows []row
	if err := db.WithContext(ctx).Raw(`SELECT version FROM schema_migrations`).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	applied := make(map[string]bool, len(rows))
	for _, row := range rows {
		applied[row.Version] = true
	}
	return applied, nil
}

func printStatus(ctx context.Context, db *gorm.DB) error {
	applied, err := appliedVersions(ctx, db)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	for _, m := range migrations {
		state := "pending"
		if applied[m.Version] {
			state = "applied"
		}
		fmt.Printf("%s %s %s\n", m.Version, m.Name, state)
	}
	return nil
}

func execSQLFile(ctx context.Context, db *gorm.DB, path string, skipPrefixes ...string) error {
	body, err := migrationFiles.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read embedded migration %s: %w", path, err)
	}
	for _, statement := range splitSQLStatements(string(body)) {
		if strings.TrimSpace(statement) == "" {
			continue
		}
		if shouldSkipStatement(statement, skipPrefixes) {
			continue
		}
		if err := db.WithContext(ctx).Exec(statement).Error; err != nil {
			return fmt.Errorf("execute %s statement %q: %w", path, summarizeSQL(statement), err)
		}
	}
	return nil
}

func shouldSkipStatement(statement string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return false
	}
	normalized := strings.ToUpper(strings.TrimSpace(statement))
	for _, prefix := range prefixes {
		if strings.HasPrefix(normalized, strings.ToUpper(prefix)) {
			return true
		}
	}
	return false
}

func splitSQLStatements(sqlText string) []string {
	statements := make([]string, 0)
	var current strings.Builder
	inSingleQuote := false
	inDoubleQuote := false
	escaped := false

	for _, r := range sqlText {
		current.WriteRune(r)
		switch {
		case escaped:
			escaped = false
		case r == '\\' && (inSingleQuote || inDoubleQuote):
			escaped = true
		case r == '\'' && !inDoubleQuote:
			inSingleQuote = !inSingleQuote
		case r == '"' && !inSingleQuote:
			inDoubleQuote = !inDoubleQuote
		case r == ';' && !inSingleQuote && !inDoubleQuote:
			statements = append(statements, current.String())
			current.Reset()
		}
	}
	if tail := strings.TrimSpace(current.String()); tail != "" {
		statements = append(statements, tail)
	}
	return statements
}

func summarizeSQL(statement string) string {
	compact := strings.Join(strings.Fields(statement), " ")
	if len(compact) > 160 {
		return compact[:160] + "..."
	}
	return compact
}
