package config

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// load reads the configuration on a host without a journal.
func load(over map[string]string) (Config, error) {
	return loadOn(func(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist }, over)
}

func loadOn(stat func(string) (fs.FileInfo, error), over map[string]string) (Config, error) {
	m := map[string]string{"AGENT_HUB_URL": "https://logs.example.com/", "AGENT_TOKEN": "agt_topsecret"}
	maps.Copy(m, over)
	return LoadWith(func(k string) string { return m[k] }, stat)
}

func TestLoad_journalDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// at is a host whose default directory is path.
	at := func(path string) func(string) (fs.FileInfo, error) {
		return func(name string) (fs.FileInfo, error) {
			if name == DefaultJournalDir {
				name = path
			}
			return os.Stat(name)
		}
	}
	none := filepath.Join(dir, "none")
	denied := func(string) (fs.FileInfo, error) { return nil, fs.ErrPermission }
	for name, tc := range map[string]struct {
		stat        func(string) (fs.FileInfo, error)
		value       string
		want, fault string
	}{
		"default there":      {at(dir), "", DefaultJournalDir, ""},
		"default missing":    {at(none), "", "", ""},
		"default a file":     {at(file), "", "", ""},
		"default unreadable": {denied, "", DefaultJournalDir, ""},
		"set":                {at(none), dir, dir, ""},
		"set, unreadable":    {denied, "/x", "/x", ""},
		"set, missing":       {at(dir), none, "", "does not exist"},
		"set, a file":        {at(dir), file, "", "not a directory"},
		"set, default path":  {at(none), DefaultJournalDir, "", "does not exist"},
		"set, relative":      {at(dir), "journal", "", "not an absolute path"},
	} {
		cfg, err := loadOn(tc.stat, map[string]string{"AGENT_JOURNAL_DIR": tc.value})
		if cfg.JournalDir != tc.want {
			t.Errorf("%s: JournalDir = %q, want %q", name, cfg.JournalDir, tc.want)
		}
		if tc.fault == "" && err != nil || tc.fault != "" && (err == nil || !strings.Contains(err.Error(), tc.fault)) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.fault)
		}
	}
}

func TestLoad(t *testing.T) {
	cfg, err := load(nil)
	want := Config{HubURL: "https://logs.example.com", Token: "agt_topsecret", Sockets: []string{DefaultSocket},
		HostnameFile: DefaultHostnameFile, Backfill: 24 * time.Hour, Buffer: 64 << 20, BatchAge: 5 * time.Second}
	if err != nil || !reflect.DeepEqual(cfg, want) {
		t.Errorf("Load = %+v, %v, want %+v", cfg, err, want)
	}
	cfg, err = load(map[string]string{"AGENT_BACKFILL": "0s", "AGENT_BUFFER_MIB": "8"})
	if err != nil || cfg.Backfill != 0 || cfg.Buffer != 8<<20 {
		t.Errorf("smallest values = %s, %d, %v", cfg.Backfill, cfg.Buffer, err)
	}
	cfg, err = load(map[string]string{"AGENT_SOCKETS": "/a.sock,/b.sock"})
	if err != nil || !reflect.DeepEqual(cfg.Sockets, []string{"/a.sock", "/b.sock"}) {
		t.Errorf("two sockets = %q, %v", cfg.Sockets, err)
	}
	for value, want := range map[string]time.Duration{"1s": time.Second, "2s": 2 * time.Second, "1m": time.Minute} {
		cfg, err = load(map[string]string{"AGENT_BATCH_AGE": value})
		if err != nil || cfg.BatchAge != want {
			t.Errorf("batch age %s = %s, %v", value, cfg.BatchAge, err)
		}
	}
}

func TestLoad_faults(t *testing.T) {
	for name, tc := range map[string]struct{ key, value, want string }{
		"no hub":          {"AGENT_HUB_URL", "", "AGENT_HUB_URL is required"},
		"hub scheme":      {"AGENT_HUB_URL", "logs.example.com", "AGENT_HUB_URL"},
		"hub path":        {"AGENT_HUB_URL", "https://logs.example.com/x", "without a path"},
		"no token":        {"AGENT_TOKEN", "", "AGENT_TOKEN"},
		"foreign token":   {"AGENT_TOKEN", "hunter2", "must start with agt_"},
		"relative socket": {"AGENT_SOCKETS", "docker.sock", "not an absolute path"},
		"socket twice":    {"AGENT_SOCKETS", "/a.sock,/a.sock", "listed twice"},
		"backfill":        {"AGENT_BACKFILL", "-1h", "negative"},
		"small buffer":    {"AGENT_BUFFER_MIB", "7", "not between 8 and"},
		"huge buffer":     {"AGENT_BUFFER_MIB", "99999999999999", "not between 8 and"},
		"short batch age": {"AGENT_BATCH_AGE", "500ms", "not between 1s and"},
		"long batch age":  {"AGENT_BATCH_AGE", "2m", "not between 1s and"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(map[string]string{tc.key: tc.value})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Error("the fault quotes the token")
			}
		})
	}
}
