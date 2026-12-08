package store

// ResetDatabase clears application data but keeps the backup identity and
// monotonically increasing IDs (old links must never address new objects).
func (s *Store) ResetDatabase() error {
	s.billingMu.Lock()
	defer s.billingMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		"DELETE FROM billing_payments", "DELETE FROM billing_packages",
		"DELETE FROM billing_mail_status", "DELETE FROM billing_configs",
		"DELETE FROM billing_signature", "DELETE FROM money",
		"DELETE FROM readings", "DELETE FROM meters", "DELETE FROM objects",
		"DELETE FROM settings WHERE key <> 'backup_owner'",
		"INSERT INTO settings(key,value) VALUES ('skip_startup_seed','1')",
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteObjectReadings(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM objects WHERE id=?)", id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	if _, err := tx.Exec("DELETE FROM readings WHERE meter_id IN (SELECT id FROM meters WHERE object_id=?)", id); err != nil {
		return err
	}
	return tx.Commit()
}
