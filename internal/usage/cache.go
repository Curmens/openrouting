package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"openrouting/internal/config"
)

const cacheVersion = 1

// Cache stores usage records by log file path, including logs that have been deleted.
type Cache struct {
	Version int                   `json:"version"`
	Files   map[string]*FileEntry `json:"files"`
	path    string
}

// FileEntry holds a log's metadata and records from its last successful scan.
type FileEntry struct {
	Size          int64
	ModTime       int64 // UnixNano
	Account, Tool string
	Records       []Record
}

// CachePath returns the default usage cache path.
func CachePath() string { return filepath.Join(config.Home(), "usage-cache.json") }

// OpenCache reads the cache at path, or returns an empty cache if it cannot be loaded.
func OpenCache(path string) *Cache {
	var c Cache
	if data, err := os.ReadFile(path); err != nil || json.Unmarshal(data, &c) != nil || c.Version != cacheVersion {
		c = Cache{Version: cacheVersion}
	}
	if c.Files == nil {
		c.Files = make(map[string]*FileEntry)
	}
	c.path = path
	return &c
}

// Refresh scans new or changed log files, keeping entries for missing or unreadable logs.
func (c *Cache) Refresh(sources []Source) (scanned int, err error) {
	if c.Files == nil {
		c.Files = make(map[string]*FileEntry)
	}
	for _, source := range sources {
		var scan func(string, *time.Location) ([]Record, error)
		switch source.Tool {
		case "claude":
			scan = ScanClaude
		case "codex":
			scan = ScanCodex
		default:
			continue
		}
		for _, path := range source.Files() {
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			size, modTime := info.Size(), info.ModTime().UnixNano()
			if entry := c.Files[path]; entry != nil && entry.Size == size && entry.ModTime == modTime {
				continue
			}
			records, err := scan(path, time.Local)
			if err != nil {
				continue
			}
			c.Files[path] = &FileEntry{Size: size, ModTime: modTime, Account: source.Account, Tool: source.Tool, Records: records}
			scanned++
		}
	}
	return scanned, nil
}

// Save writes the cache to a private temporary file and renames it over the cache path.
func (c *Cache) Save() error {
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".usage-cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(c); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), c.path)
}

// Records returns usage in file path order, dated in loc and deduplicated across files.
func (c *Cache) Records(loc *time.Location) []Record {
	paths := make([]string, 0, len(c.Files))
	for path := range c.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	var records []Record
	seen := make(map[string]string)
	for _, path := range paths {
		entry := c.Files[path]
		if entry == nil {
			continue
		}
		for _, r := range entry.Records {
			if r.Key != "" {
				if first, ok := seen[r.Key]; ok && first != path {
					continue
				}
				seen[r.Key] = path
			}
			r.Account, r.Tool = entry.Account, entry.Tool
			r.Date = time.Unix(r.Unix, 0).In(loc).Format("2006-01-02")
			records = append(records, r)
		}
	}
	return records
}
