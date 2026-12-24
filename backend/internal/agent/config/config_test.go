package config

import (
	"maps"
	"reflect"
	"strings"
	"testing"
)

func load(over map[string]string) (Config, error) {
	m := map[string]string{"AGENT_HUB_URL": "https://logs.example.com/", "AGENT_TOKEN": "agt_topsecret"}
	maps.Copy(m, over)
	return Load(func(k string) string { return m[k] })
}

func TestLoad(t *testing.T) {
	cfg, err := load(nil)
	want := Config{HubURL: "https://logs.example.com", Token: "agt_topsecret", Sockets: []string{DefaultSocket},
		HostnameFile: DefaultHostnameFile}
	if err != nil || !reflect.DeepEqual(cfg, want) {
		t.Errorf("Load = %+v, %v, want %+v", cfg, err, want)
	}
	cfg, err = load(map[string]string{"AGENT_SOCKETS": "/a.sock,/b.sock"})
	if err != nil || !reflect.DeepEqual(cfg.Sockets, []string{"/a.sock", "/b.sock"}) {
		t.Errorf("two sockets = %q, %v", cfg.Sockets, err)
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
