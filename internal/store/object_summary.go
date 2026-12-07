package store

import (
	"database/sql"
	"errors"
	"fmt"
)

type DeleteImpact struct{ Meters, Readings, Packages, Payments, Mail, Money, Configs int }

func (d DeleteImpact) Token() string {
	return fmt.Sprintf("%d/%d/%d/%d/%d/%d/%d", d.Meters, d.Readings, d.Packages, d.Payments, d.Mail, d.Money, d.Configs)
}

var ErrImpactChanged = errors.New("состав объекта изменился")

func (s *Store) ObjectImpact(id int64) (DeleteImpact, error) { return objectImpact(s.db, id) }
func objectImpact(q interface{ QueryRow(string, ...any) *sql.Row }, id int64) (DeleteImpact, error) {
	var d DeleteImpact
	err := q.QueryRow(`SELECT (SELECT COUNT(*) FROM meters WHERE object_id=?1),
	(SELECT COUNT(*) FROM readings JOIN meters ON meters.id=meter_id WHERE object_id=?1),
	(SELECT COUNT(*) FROM billing_packages WHERE object_id=?1),
	(SELECT COUNT(*) FROM billing_payments WHERE object_id=?1),
	(SELECT COUNT(*) FROM billing_mail_status WHERE object_id=?1),
	(SELECT COUNT(*) FROM money WHERE object_id=?1),
	(SELECT COUNT(*) FROM billing_configs WHERE object_id=?1)`, id).Scan(&d.Meters, &d.Readings, &d.Packages, &d.Payments, &d.Mail, &d.Money, &d.Configs)
	return d, err
}

type ObjectSummary struct {
	Active, Filled int
	Last           string
}

func (s *Store) ObjectSummaries(month string) (map[int64]ObjectSummary, error) {
	rows, err := s.db.Query(`SELECT m.object_id,SUM(m.archived=0), SUM(m.archived=0 AND current.meter_id IS NOT NULL),
	COALESCE(MAX((SELECT period FROM readings WHERE meter_id=m.id ORDER BY period DESC LIMIT 1)),'')
	FROM meters m LEFT JOIN readings current ON current.meter_id=m.id AND current.period=? GROUP BY m.object_id`, month)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[int64]ObjectSummary{}
	for rows.Next() {
		var id int64
		var item ObjectSummary
		if err := rows.Scan(&id, &item.Active, &item.Filled, &item.Last); err != nil {
			return nil, err
		}
		result[id] = item
	}
	return result, rows.Err()
}
