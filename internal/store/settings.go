package store

import (
	"context"
	"fmt"
)

// Settings returns the settings kept, by key. The store does not check
// them: config.Config.WithSettings does.
func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("read settings: %w", err)
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetSetting keeps the value of a setting, in place of the one before.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.q().ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, value, s.unix())
	if err != nil {
		return fmt.Errorf("set setting %s: %w", key, err)
	}
	return nil
}

// UnsetSetting forgets a setting: the environment gives it again. One not
// kept is not an error.
func (s *Store) UnsetSetting(ctx context.Context, key string) error {
	if _, err := s.q().ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, key); err != nil {
		return fmt.Errorf("unset setting %s: %w", key, err)
	}
	return nil
}
