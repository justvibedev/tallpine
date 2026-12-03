package sqlite

import (
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"tallpine.eu/tallpine/backend/internal/domain"
)

// TestMigrateAllowsEveryShippedHarness guards against the collapsed-migration
// silent-no-op concern: a hand-written replace() that fails to widen the
// sessions.harness CHECK (because the target substring drifted) leaves the
// schema accepting only the original harnesses while migrate() still reports
// success. This test opens a fresh DB, runs the migrations, and asserts the
// live sessions schema admits every harness the domain ships, building the
// expected set from the domain constants so it can't silently drift.
func TestMigrateAllowsEveryShippedHarness(t *testing.T) {
	db := openMigratedTestDB(t)

	var schema string
	if err := db.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='table' AND name='sessions'",
	).Scan(&schema); err != nil {
		t.Fatalf("read sessions schema: %v", err)
	}
	harnesses := domain.AllHarnesses

	for _, h := range harnesses {
		if !strings.Contains(schema, "'"+string(h)+"'") {
			t.Errorf("sessions.harness CHECK is missing harness %q — the migration that widens it silently no-opped; schema:\n%s", h, schema)
		}
	}
}

func TestCodewhaleHarnessMigrationDownRestoresConstraint(t *testing.T) {
	db := openMigratedTestDB(t)
	if _, err := db.Exec(`
INSERT INTO projects (id, path, registered_at, config)
VALUES ('codewhale-project', '/repo/codewhale', ?, '{}');
INSERT INTO sessions (id, project_id, num, harness, activity_last_at, created_at, updated_at)
VALUES ('codewhale-project-1', 'codewhale-project', 1, 'codewhale', ?, ?, ?);
`, time.Unix(100, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC()); err != nil {
		t.Fatalf("insert codewhale session: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM change_log WHERE session_id = 'codewhale-project-1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM sessions WHERE id = 'codewhale-project-1'`); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(db, "migrations", 192); err != nil {
		t.Fatalf("down migration 193: %v", err)
	}
	if _, err := db.Exec(`
INSERT INTO sessions (id, project_id, num, harness, activity_last_at, created_at, updated_at)
VALUES ('codewhale-project-2', 'codewhale-project', 2, 'codewhale', ?, ?, ?)
`, time.Unix(102, 0).UTC(), time.Unix(102, 0).UTC(), time.Unix(102, 0).UTC()); err == nil {
		t.Fatal("codewhale harness remained allowed after migration down")
	}
}

func TestMigrateRepairsSkippedMuseHarnessConstraint(t *testing.T) {
	db := openMigratedDatabaseCopy(t, 43)

	for version := 44; version <= 53; version++ {
		if _, err := db.Exec(
			`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, version,
		); err != nil {
			t.Fatalf("seed migration %d: %v", version, err)
		}
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate skipped muse harness schema: %v", err)
	}
	var schema string
	if err := db.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='table' AND name='sessions'",
	).Scan(&schema); err != nil {
		t.Fatalf("read sessions schema: %v", err)
	}
	if !strings.Contains(schema, "'muse'") {
		t.Fatalf("sessions.harness CHECK is missing muse after repair:\n%s", schema)
	}
	if _, err := db.Exec(`
INSERT INTO projects (id, path, registered_at, config)
VALUES ('tallpine', '/repo/tallpine', ?, '{}');
INSERT INTO sessions (id, project_id, num, harness, activity_last_at, created_at, updated_at)
VALUES ('tallpine-1', 'tallpine', 1, 'muse', ?, ?, ?);
`, time.Unix(100, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC()); err != nil {
		t.Fatalf("insert muse session after repair: %v", err)
	}
}

func TestMigrateRepairsSkippedMuseHarnessConstraintWithLegacyQM(t *testing.T) {
	db := openMigratedDatabaseCopy(t, 43)

	if _, err := db.Exec(`PRAGMA writable_schema = ON`); err != nil {
		t.Fatalf("enable writable_schema: %v", err)
	}
	if _, err := db.Exec(
		`UPDATE sqlite_master
SET sql = replace(sql, ?, ?)
WHERE type = 'table' AND name = 'sessions'`,
		`CHECK (harness IN ('', 'claude-code', 'codex', 'aider', 'opencode', 'grok', 'droid', 'amp', 'agy', 'crush', 'cursor', 'qwen', 'copilot', 'goose', 'auggie', 'continue', 'devin', 'cline', 'kimi', 'kiro', 'kilocode', 'vibe', 'pi', 'autohand', 'fake'))`,
		`CHECK (harness IN ('', 'claude-code', 'codex', 'aider', 'opencode', 'grok', 'droid', 'amp', 'agy', 'crush', 'cursor', 'qwen', 'copilot', 'goose', 'auggie', 'continue', 'devin', 'cline', 'kimi', 'kiro', 'kilocode', 'vibe', 'pi', 'autohand', 'qm', 'fake'))`,
	); err != nil {
		t.Fatalf("seed legacy qm harness constraint: %v", err)
	}
	if _, err := db.Exec(`PRAGMA writable_schema = RESET`); err != nil {
		t.Fatalf("reparse legacy qm harness constraint: %v", err)
	}
	for version := 44; version <= 53; version++ {
		if _, err := db.Exec(
			`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, version,
		); err != nil {
			t.Fatalf("seed migration %d: %v", version, err)
		}
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate skipped muse harness schema with legacy qm: %v", err)
	}
	var schema string
	if err := db.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='table' AND name='sessions'",
	).Scan(&schema); err != nil {
		t.Fatalf("read sessions schema: %v", err)
	}
	for _, harness := range []string{"'muse'", "'qm'", "'kimchi'"} {
		if !strings.Contains(schema, harness) {
			t.Fatalf("sessions.harness CHECK is missing %s after repair:\n%s", harness, schema)
		}
	}
}

// TestMigration0054AddsKimchiToLegacyQMConstraint seeds a QM-variant constraint
// (the legacy constraint that includes 'qm' alongside 'muse') and runs only
// migration 0054, asserting that the QM replace pair inserted 'kimchi' into
// the constraint. Without the QM pair, the replace() source string omits 'qm'
// and no-ops, leaving Kimchi inserts to fail with a CHECK violation.
func TestMigration0054AddsKimchiToLegacyQMConstraint(t *testing.T) {
	db := openMigratedDatabaseCopy(t, 53)

	// Simulate a legacy QM-variant database: swap the constraint from the
	// post-0053 state (muse, no qm) to the QM variant (muse, qm, no kimchi).
	if _, err := db.Exec(`PRAGMA writable_schema = ON`); err != nil {
		t.Fatalf("enable writable_schema: %v", err)
	}
	if _, err := db.Exec(
		`UPDATE sqlite_master
SET sql = replace(sql, ?, ?)
WHERE type = 'table' AND name = 'sessions'`,
		sessionsHarnessCheckWithMuse,
		sessionsHarnessCheckWithMuseQM,
	); err != nil {
		t.Fatalf("seed legacy qm harness constraint: %v", err)
	}
	if _, err := db.Exec(`PRAGMA writable_schema = RESET`); err != nil {
		t.Fatalf("reparse legacy qm harness constraint: %v", err)
	}

	// Run only migration 0054 (versions 1–53 are already applied).
	upTo(t, db, 54)

	var schema string
	if err := db.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='table' AND name='sessions'",
	).Scan(&schema); err != nil {
		t.Fatalf("read sessions schema: %v", err)
	}
	for _, harness := range []string{"'muse'", "'qm'", "'kimchi'"} {
		if !strings.Contains(schema, harness) {
			t.Fatalf("sessions.harness CHECK is missing %s after migration 0054:\n%s", harness, schema)
		}
	}
}

// TestMigrateRepairsKimchiConstraintWithPrimeAgentAndLegacyQM reproduces the
// shared dev profile: the Kimchi migration is recorded as applied, while a
// later checkout widened the physical constraint for Prime Agent and legacy QM
// without retaining Kimchi. Startup must converge the known constraint without
// dropping either existing harness or rejecting existing Prime Agent rows.
func TestMigrateRepairsKimchiConstraintWithPrimeAgentAndLegacyQM(t *testing.T) {
	db := openMigratedDatabaseCopy(t, 80)

	const primeAgentQMConstraint = `CHECK (harness IN ('', 'claude-code', 'codex', 'aider', 'opencode', 'grok', 'droid', 'amp', 'agy', 'crush', 'cursor', 'qwen', 'copilot', 'goose', 'auggie', 'continue', 'devin', 'cline', 'kimi', 'muse', 'kiro', 'kilocode', 'vibe', 'pi', 'autohand', 'qm', 'prime-agent', 'fake'))`
	if _, err := db.Exec(`PRAGMA writable_schema = ON`); err != nil {
		t.Fatalf("enable writable_schema: %v", err)
	}
	if _, err := db.Exec(
		`UPDATE sqlite_master
SET sql = replace(sql, ?, ?)
WHERE type = 'table' AND name = 'sessions'`,
		sessionsHarnessCheckWithMuseKimchi,
		primeAgentQMConstraint,
	); err != nil {
		t.Fatalf("seed prime-agent qm harness constraint: %v", err)
	}
	if _, err := db.Exec(`PRAGMA writable_schema = RESET`); err != nil {
		t.Fatalf("reparse prime-agent qm harness constraint: %v", err)
	}

	if _, err := db.Exec(`
INSERT INTO projects (id, path, registered_at, config)
VALUES ('tallpine', '/repo/tallpine', ?, '{}');
INSERT INTO sessions (id, project_id, num, harness, activity_last_at, created_at, updated_at)
VALUES ('tallpine-1', 'tallpine', 1, 'prime-agent', ?, ?, ?);
`, time.Unix(100, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC()); err != nil {
		t.Fatalf("seed prime-agent session: %v", err)
	}
	for _, version := range []int{81, 82, 83} {
		if _, err := db.Exec(
			`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, version,
		); err != nil {
			t.Fatalf("seed migration %d: %v", version, err)
		}
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate prime-agent qm profile: %v", err)
	}
	var schema string
	if err := db.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='table' AND name='sessions'",
	).Scan(&schema); err != nil {
		t.Fatalf("read sessions schema: %v", err)
	}
	for _, harness := range []string{"'muse'", "'qm'", "'kimchi'", "'prime-agent'"} {
		if !strings.Contains(schema, harness) {
			t.Fatalf("sessions.harness CHECK is missing %s after repair:\n%s", harness, schema)
		}
	}
	var primeAgentSessions int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE harness = 'prime-agent'`).Scan(&primeAgentSessions); err != nil {
		t.Fatalf("count prime-agent sessions: %v", err)
	}
	if primeAgentSessions != 1 {
		t.Fatalf("prime-agent session count = %d, want 1", primeAgentSessions)
	}
}

// TestMigrateRepairsOMPHarnessConstraint reproduces a dev profile that has the
// OMP migration recorded but still carries the pre-OMP physical CHECK
// constraint. Startup must repair the schema so new OMP sessions can be
// inserted without losing existing harness variants.
func TestMigrateRepairsOMPHarnessConstraint(t *testing.T) {
	db := openMigratedDatabaseCopy(t, 94)
	if _, err := db.Exec(
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`,
		95,
	); err != nil {
		t.Fatalf("seed migration 95: %v", err)
	}

	if err := migrate(db); err != nil {
		t.Fatalf("migrate pre-omp profile: %v", err)
	}
	var schema string
	if err := db.QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='table' AND name='sessions'",
	).Scan(&schema); err != nil {
		t.Fatalf("read sessions schema: %v", err)
	}
	for _, harness := range []string{"'omp'", "'gemini'"} {
		if !strings.Contains(schema, harness) {
			t.Fatalf("sessions.harness CHECK is missing %s after repair:\n%s", harness, schema)
		}
	}
	if _, err := db.Exec(`
INSERT INTO projects (id, path, registered_at, config)
VALUES ('tallpine', '/repo/tallpine', ?, '{}');
INSERT INTO sessions (id, project_id, num, harness, activity_last_at, created_at, updated_at)
VALUES ('tallpine-1', 'tallpine', 1, 'omp', ?, ?, ?);
`, time.Unix(100, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC()); err != nil {
		t.Fatalf("insert omp session after repair: %v", err)
	}
	if _, err := db.Exec(`
INSERT INTO sessions (id, project_id, num, harness, activity_last_at, created_at, updated_at)
VALUES ('tallpine-2', 'tallpine', 2, 'gemini', ?, ?, ?);
`, time.Unix(102, 0).UTC(), time.Unix(102, 0).UTC(), time.Unix(102, 0).UTC()); err != nil {
		t.Fatalf("insert gemini session after legacy harness repair: %v", err)
	}
}

// TestMigrateAllowsOpenHandsHarness checks both paths to an OpenHands-capable
// schema: running migration 192, and startup repair of a profile that has 192
// recorded but still carries the pre-OpenHands physical CHECK constraint.
func TestMigrateAllowsOpenHandsHarness(t *testing.T) {
	for _, tc := range []struct {
		name        string
		recorded192 bool
	}{
		{name: "migration", recorded192: false},
		{name: "repair", recorded192: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openMigratedDatabaseCopy(t, 191)
			if tc.recorded192 {
				if _, err := db.Exec(
					`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`,
					192,
				); err != nil {
					t.Fatalf("seed migration 192: %v", err)
				}
			}
			if err := migrate(db); err != nil {
				t.Fatalf("migrate pre-openhands profile: %v", err)
			}
			var schema string
			if err := db.QueryRow(
				"SELECT sql FROM sqlite_master WHERE type='table' AND name='sessions'",
			).Scan(&schema); err != nil {
				t.Fatalf("read sessions schema: %v", err)
			}
			for _, harness := range []string{"'omp'", "'unreal-agent'", "'openhands'"} {
				if !strings.Contains(schema, harness) {
					t.Fatalf("sessions.harness CHECK is missing %s:\n%s", harness, schema)
				}
			}
			if _, err := db.Exec(`
INSERT INTO projects (id, path, registered_at, config)
VALUES ('tallpine', '/repo/tallpine', ?, '{}');
INSERT INTO sessions (id, project_id, num, harness, activity_last_at, created_at, updated_at)
VALUES ('tallpine-1', 'tallpine', 1, 'openhands', ?, ?, ?);
`, time.Unix(100, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC(), time.Unix(101, 0).UTC()); err != nil {
				t.Fatalf("insert openhands session: %v", err)
			}
		})
	}
}
