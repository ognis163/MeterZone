package store

import (
	"database/sql"
	"errors"
	"fmt"
	"indextro/internal/model"
	"indextro/internal/report"
	"os"
	"strings"
	"time"
)

// ReadingInput — значение для пакетного сохранения.
type ReadingInput struct {
	MeterID  int64
	Value    float64
	Expected *string
	Delete   bool
	Note     string
}

var ErrStaleReading = errors.New("показание уже изменилось. Обновите страницу и проверьте новое значение")
var ErrReadingRange = errors.New("значение выходит за пределы соседних показаний")

func (s *Store) SaveReadings(inputs []ReadingInput, period string) error {
	_, err := s.ApplyReadings(inputs, period)
	return err
}

// ApplyReadings проверяет исходную версию и соседние значения в транзакции записи.
func (s *Store) ApplyReadings(inputs []ReadingInput, period string) (string, error) {
	p, err := model.ParsePeriod(period)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	revision := time.Now().UTC().Format(time.RFC3339Nano)
	for _, in := range inputs {
		if in.Expected != nil {
			var actual string
			err = tx.QueryRow(`SELECT updated_at FROM readings WHERE meter_id=? AND period=?`, in.MeterID, period).Scan(&actual)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return "", err
			}
			if *in.Expected != actual {
				return "", ErrStaleReading
			}
		}
		if in.Delete {
			if _, err = tx.Exec(`DELETE FROM readings WHERE meter_id=? AND period=?`, in.MeterID, period); err != nil {
				return "", err
			}
			continue
		}
		m, err := scanMeter(tx.QueryRow(meterSelect+" WHERE id=?", in.MeterID))
		if err != nil {
			return "", err
		}
		var before, after sql.NullFloat64
		var beforeMonth, afterMonth sql.NullString
		err = tx.QueryRow(`SELECT (SELECT value FROM readings WHERE meter_id=?1 AND period<?2 ORDER BY period DESC LIMIT 1),
		(SELECT max(period) FROM readings WHERE meter_id=?1 AND period<?2),
		(SELECT value FROM readings WHERE meter_id=?1 AND period>?2 ORDER BY period LIMIT 1),
		(SELECT min(period) FROM readings WHERE meter_id=?1 AND period>?2)`, in.MeterID, period).Scan(&before, &beforeMonth, &after, &afterMonth)
		if err != nil {
			return "", err
		}
		series := map[string]float64{}
		if before.Valid {
			series[beforeMonth.String] = before.Float64
		}
		base, _, hasBase := report.PrevReadingBase(m, series, p)
		if hasBase && in.Value < base {
			return "", fmt.Errorf("%w: меньше предыдущего", ErrReadingRange)
		}
		if after.Valid && in.Value > after.Float64 && !(period < m.ReplacedAt && afterMonth.String >= m.ReplacedAt) {
			return "", fmt.Errorf("%w: больше следующего", ErrReadingRange)
		}
		_, err = tx.Exec(`INSERT INTO readings(meter_id,period,value,note,updated_at) VALUES(?,?,?,?,?) ON CONFLICT(meter_id,period) DO UPDATE SET value=excluded.value,note=excluded.note,updated_at=excluded.updated_at`, in.MeterID, period, in.Value, in.Note, revision)
		if err != nil {
			return "", err
		}
	}
	return revision, tx.Commit()
}

// DeleteMonth удаляет все показания объекта за месяц.
func (s *Store) DeleteMonth(objectID int64, period string) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM readings WHERE period = ? AND meter_id IN
		(SELECT id FROM meters WHERE object_id = ?)`, period, objectID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Stats — сводка по базе для страницы настроек.
type Stats struct {
	Objects  int
	Meters   int
	Readings int
	Money    int
	DBBytes  int64
	Oldest   string
	Newest   string
}

// Stats собирает краткую статистику.
func (s *Store) Stats() Stats {
	var st Stats
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM objects WHERE archived = 0`).Scan(&st.Objects)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM meters WHERE archived = 0`).Scan(&st.Meters)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM readings`).Scan(&st.Readings)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM money`).Scan(&st.Money)
	for _, suffix := range []string{"", "-wal"} {
		if info, err := os.Stat(s.path + suffix); err == nil {
			st.DBBytes += info.Size()
		}
	}
	_ = s.db.QueryRow(`SELECT COALESCE(MIN(period), ''), COALESCE(MAX(period), '') FROM readings`).
		Scan(&st.Oldest, &st.Newest)
	return st
}

// ExportRows возвращает плоскую выгрузку показаний.
type ExportRow struct {
	Object   string
	Address  string
	Owner    string
	Meter    string
	Serial   string
	Resource string
	Period   string
	Value    float64
	IsSub    bool
	Previous *float64
}

// AllReadingsForExport возвращает все показания с расшифровкой.
func (s *Store) AllReadingsForExport() ([]ExportRow, error) {
	return s.exportReadings(0)
}

// ReadingsForObjectExport возвращает показания одного объекта.
func (s *Store) ReadingsForObjectExport(objectID int64) ([]ExportRow, error) {
	return s.exportReadings(objectID)
}

// ReadingsExportPeriod возвращает показания объекта за период: так журнал
// выгружает только выбранные месяцы. Нулевой объект — все объекты.
func (s *Store) ReadingsExportPeriod(objectID int64, from, to string) ([]ExportRow, error) {
	return s.exportReadingsPeriod(objectID, from, to)
}

func (s *Store) exportReadings(objectID int64) ([]ExportRow, error) {
	return s.exportReadingsPeriod(objectID, "", "")
}

func (s *Store) exportReadingsPeriod(objectID int64, from, to string) ([]ExportRow, error) {
	query := `SELECT o.name, o.address, o.owner, m.label, m.serial, m.resource,
		r.period, r.value, m.parent_id <> 0, CASE WHEN m.previous_serial<>'' AND m.serial<>'' AND lower(m.previous_serial)<>lower(m.serial) AND m.replaced_at<>'' AND r.period>=m.replaced_at THEN
		COALESCE((SELECT value FROM readings earlier WHERE earlier.meter_id=m.id AND earlier.period<r.period AND earlier.period>=m.replaced_at ORDER BY earlier.period DESC LIMIT 1),m.start_value)
		ELSE COALESCE((SELECT value FROM readings earlier WHERE earlier.meter_id=m.id AND earlier.period<r.period ORDER BY earlier.period DESC LIMIT 1),
		CASE WHEN m.start_value>0 OR m.replaces_id IS NOT NULL THEN m.start_value END) END
		FROM readings r
		JOIN meters m ON m.id = r.meter_id
		JOIN objects o ON o.id = m.object_id`
	args := []any{}
	where := []string{}
	if objectID != 0 {
		where = append(where, `o.id = ?`)
		args = append(args, objectID)
	}
	if from != "" {
		where = append(where, `r.period >= ?`)
		args = append(args, from)
	}
	if to != "" {
		where = append(where, `r.period <= ?`)
		args = append(args, to)
	}
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, ` AND `)
	}
	query += ` ORDER BY o.name, m.resource, m.id, r.period`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExportRow
	for rows.Next() {
		var e ExportRow
		if err := rows.Scan(&e.Object, &e.Address, &e.Owner, &e.Meter, &e.Serial,
			&e.Resource, &e.Period, &e.Value, &e.IsSub, &e.Previous); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
