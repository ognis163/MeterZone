package web

import (
	"regexp"
	"time"
)

// Recognize current and older MeterZone filenames, preserving custom names.
var backupFilename = regexp.MustCompile(`^meterzone-([0-9]{8}-[0-9]{6})(?:-[0-9]+(?:-[a-f0-9]{32}-[a-f0-9]{64})?)?\.db$`)

func backupTimestamp(name string) time.Time {
	match := backupFilename.FindStringSubmatch(name)
	if match == nil {
		return time.Time{}
	}
	stamp, _ := time.Parse("20060102-150405", match[1])
	return stamp
}

func backupExportName(name string) string {
	if stamp := backupTimestamp(name); !stamp.IsZero() {
		return stamp.Format("MeterZone-2006-01-02_15-04-05.db")
	}
	return name
}
