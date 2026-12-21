package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
)

// ErrInvalidFallbackModel marks a malformed backup model for the same Bot.
// Catalog membership is checked by the API; runtime admission by the engine.
var ErrInvalidFallbackModel = errors.New("invalid fallback model")

func normalizeEmployeeFallback(emp *core.Employee) error {
	emp.FallbackProviderID = strings.TrimSpace(emp.FallbackProviderID)
	emp.FallbackModelID = strings.TrimSpace(emp.FallbackModelID)
	switch p, m := emp.FallbackProviderID, emp.FallbackModelID; {
	case p == "" && m == "":
		emp.FallbackThinkingLevel = ""
		emp.FallbackFastMode = false
		return nil
	case p == "" || m == "":
		return fmt.Errorf("%w: set both fallback_provider_id and fallback_model_id, or neither", ErrInvalidFallbackModel)
	case p == emp.ProviderID && m == emp.ModelID:
		return fmt.Errorf("%w: the fallback model must differ from the primary model", ErrInvalidFallbackModel)
	}
	return nil
}

const fallbackModelMigration = "employee_fallback_model_v1"

// migrateFallbackModels converts the retired "fallback Bot" setting once: the
// former target Bot's current model (and Fast flag) becomes this Bot's own
// fallback model. The legacy column is kept for downgrade safety, but cleared.
func (s *Store) migrateFallbackModels() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS data_migrations (name TEXT PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		return err
	}
	var done bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM data_migrations WHERE name=?)`, fallbackModelMigration).Scan(&done); err != nil || done {
		return err
	}
	rows, err := tx.Query(`SELECT e.id, e.provider_id, e.model_id, e.fallback_provider_id, t.provider_id, t.model_id, t.service_tier
		FROM employees e JOIN employees t ON t.id = e.fallback_employee_id
		WHERE e.fallback_employee_id IS NOT NULL AND e.fallback_employee_id <> ''`)
	if err != nil {
		return err
	}
	type conversion struct {
		id, provider, model string
		fast                bool
	}
	var updates []conversion
	for rows.Next() {
		var id, provider, model, existing, targetProvider, targetModel, tier string
		if err = rows.Scan(&id, &provider, &model, &existing, &targetProvider, &targetModel, &tier); err != nil {
			rows.Close()
			return err
		}
		candidate := core.Employee{ProviderID: targetProvider, ModelID: targetModel}
		if existing == "" && candidate.HasConfiguredModel() && (targetProvider != provider || targetModel != model) {
			updates = append(updates, conversion{id, targetProvider, targetModel, tier == "fast"})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, u := range updates {
		if _, err = tx.Exec(`UPDATE employees SET fallback_provider_id=?, fallback_model_id=?, fallback_thinking_level='', fallback_fast_mode=? WHERE id=?`, u.provider, u.model, u.fast, u.id); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`UPDATE employees SET fallback_employee_id=NULL WHERE fallback_employee_id IS NOT NULL`); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO data_migrations(name, applied_at) VALUES(?, ?)`, fallbackModelMigration, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}
