package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Backup — файл резервной копии базы.
type Backup struct {
	Name string
	Path string
	Size int64
	Time time.Time
}

// DefaultBackupDir возвращает каталог копий рядом с базой.
func DefaultBackupDir(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), "backups")
}

func supportedVersion(version int) error {
	if version > schemaVersion {
		return fmt.Errorf("версия базы %d новее поддерживаемой %d", version, schemaVersion)
	}
	return nil
}

// Only files produced with a content digest are eligible for automatic deletion.
var managedBackupName = regexp.MustCompile(`^meterzone-[0-9]{8}-[0-9]{6}-[0-9]+-([a-f0-9]{32})-([a-f0-9]{64})[.]db$`)

func backupDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (s *Store) backupBeforeUpgrade() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if err := supportedVersion(version); err != nil {
		return err
	}
	if version == schemaVersion {
		return nil
	}
	var existing bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='objects')`).Scan(&existing); err != nil {
		return err
	}
	if existing {
		if _, err := s.Backup(filepath.Join(filepath.Dir(s.path), "before-upgrade")); err != nil {
			return fmt.Errorf("копия до миграции: %w", err)
		}
	}
	return nil
}

// Backup делает согласованную копию базы через VACUUM INTO.
func (s *Store) Backup(dir string) (Backup, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	if dir == "" {
		dir = DefaultBackupDir(s.path)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Backup{}, fmt.Errorf("каталог копий: %w", err)
	}
	part, err := os.CreateTemp(dir, "meterzone-"+time.Now().In(s.loc).Format("20060102-150405")+"-*.part")
	if err != nil {
		return Backup{}, err
	}
	tmp := part.Name()
	defer os.Remove(tmp)
	if err := part.Close(); err != nil {
		return Backup{}, err
	}
	if _, err := s.db.Exec(`VACUUM INTO ?`, tmp); err != nil {
		return Backup{}, fmt.Errorf("резервная копия: %w", err)
	}
	// The snapshot taken before the first migration has no installation ID yet.
	base := strings.TrimSuffix(tmp, ".part")
	if s.backupOwner != "" {
		digest, err := backupDigest(tmp)
		if err != nil {
			return Backup{}, err
		}
		base += "-" + s.backupOwner + "-" + digest
	}
	dst := base + ".db"
	if err := os.Rename(tmp, dst); err != nil {
		return Backup{}, err
	}
	name := filepath.Base(dst)
	info, err := os.Stat(dst)
	if err != nil {
		return Backup{}, err
	}
	return Backup{Name: name, Path: dst, Size: info.Size(), Time: info.ModTime()}, nil
}

// ListBackups возвращает копии, сначала новые.
func (s *Store) ListBackups(dir string) ([]Backup, error) {
	if dir == "" {
		dir = DefaultBackupDir(s.path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Backup
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".db") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Backup{
			Name: e.Name(),
			Path: filepath.Join(dir, e.Name()),
			Size: info.Size(),
			Time: info.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// Managed copies are scoped to this installation. Other and legacy files remain
// available for manual restoration, but never affect scheduling or retention.
func (s *Store) managedBackups(dir string) ([]Backup, error) {
	all, err := s.ListBackups(dir)
	if err != nil {
		return nil, err
	}
	var managed []Backup
	for _, b := range all {
		match := managedBackupName.FindStringSubmatch(b.Name)
		if match != nil && match[1] == s.backupOwner {
			managed = append(managed, b)
		}
	}
	return managed, nil
}

// PruneBackups удаляет старые копии, оставляя keep самых новых.
func (s *Store) PruneBackups(dir string, keep int) ([]string, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	if keep < 1 {
		keep = 1
	}
	list, err := s.managedBackups(dir)
	if err != nil {
		return nil, err
	}
	if len(list) <= keep {
		return nil, nil
	}
	var removed []string
	active, err := os.Stat(s.path)
	if err != nil {
		return nil, err
	}
	for _, b := range list {
		info, err := os.Lstat(b.Path)
		if err != nil {
			return removed, err
		}
		if !info.Mode().IsRegular() || os.SameFile(info, active) {
			continue
		}
		digest, err := backupDigest(b.Path)
		if err != nil {
			return removed, err
		}
		if strings.HasSuffix(b.Name, "-"+digest+".db") {
			if keep > 0 {
				keep--
				continue
			}
			if err := os.Remove(b.Path); err != nil {
				return removed, err
			}
			removed = append(removed, b.Name)
		}
	}
	return removed, nil
}

// BackupDue проверяет, что с момента последней копии прошло больше interval.
func (s *Store) BackupDue(dir string, interval time.Duration) bool {
	list, err := s.managedBackups(dir)
	if err != nil || len(list) == 0 {
		return true
	}
	return time.Since(list[0].Time) > interval
}

// ValidateDBFile проверяет, что файл является корректной базой SQLite.
func ValidateDBFile(path string) error {
	db, err := sql.Open("sqlite", path+"?mode=ro&_pragma=busy_timeout(2000)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var res string
	if err := db.QueryRow("PRAGMA quick_check(1)").Scan(&res); err != nil {
		return fmt.Errorf("файл не является базой SQLite: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(res), "ok") {
		return fmt.Errorf("база повреждена: %s", res)
	}
	return nil
}

// BackupDueMonth проверяет, что в этом календарном месяце копии ещё не было.
func (s *Store) BackupDueMonth(dir string) bool {
	list, err := s.managedBackups(dir)
	if err != nil || len(list) == 0 {
		return true
	}
	last := list[0].Time.In(s.loc)
	now := time.Now().In(s.loc)
	return last.Year() != now.Year() || last.Month() != now.Month()
}
