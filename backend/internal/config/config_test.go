package config

import (
	"maps"
	"reflect"
	"strings"
	"testing"
)

const adminToken = "0123456789abcdef0123456789abcdef"

func load(over map[string]string) (Config, error) {
	m := map[string]string{"BACKEND_ADMIN_TOKEN": adminToken}
	maps.Copy(m, over)
	return Load(func(k string) string { return m[k] })
}

func TestLoad_defaults(t *testing.T) {
	cfg, err := load(nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{Addr: ":8080", DataDir: "data", LogDBURL: "http://127.0.0.1:9428", AdminToken: adminToken}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("Load = %+v, want %+v", cfg, want)
	}
}

func TestLoad_oidc(t *testing.T) {
	cfg, err := load(map[string]string{
		"BACKEND_PUBLIC_URL": "https://logs.example.com/", "BACKEND_LOGDB_URL": "http://victorialogs:9428/",
		"BACKEND_OIDC_ISSUER": "https://id.example.com/", "BACKEND_OIDC_CLIENT_ID": "c", "BACKEND_OIDC_CLIENT_SECRET": "s",
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.OIDC.Issuer != "https://id.example.com/" {
		t.Errorf("issuer %q was not kept byte for byte", cfg.OIDC.Issuer)
	}
	if got := cfg.RedirectURL(); got != "https://logs.example.com/auth/callback" {
		t.Errorf("RedirectURL = %q", got)
	}
	if cfg.LogDBURL != "http://victorialogs:9428" {
		t.Errorf("LogDBURL = %q, want no trailing slash", cfg.LogDBURL)
	}
}

func TestLoad_faults(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"no token":        {map[string]string{"BACKEND_ADMIN_TOKEN": ""}, "BACKEND_ADMIN_TOKEN is required"},
		"short token":     {map[string]string{"BACKEND_ADMIN_TOKEN": "hunter2"}, "at least 32 bytes"},
		"long token":      {map[string]string{"BACKEND_ADMIN_TOKEN": strings.Repeat("x", 2049)}, "longer than 2048"},
		"logdb with path": {map[string]string{"BACKEND_LOGDB_URL": "http://v:9428/select"}, "without a path"},
		"oidc client id":  {map[string]string{"BACKEND_OIDC_ISSUER": "https://i"}, "BACKEND_OIDC_CLIENT_ID is required"},
		"oidc secret":     {map[string]string{"BACKEND_OIDC_ISSUER": "https://i"}, "BACKEND_OIDC_CLIENT_SECRET is required"},
		"oidc public url": {map[string]string{"BACKEND_OIDC_ISSUER": "https://i"}, "BACKEND_PUBLIC_URL is required"},
		// The one that would put every log line on the internet.
		"auth off in public": {map[string]string{"BACKEND_AUTH_DISABLED": "true",
			"BACKEND_PUBLIC_URL": "https://logs.example.com"}, "refused with BACKEND_PUBLIC_URL"},
		// A malformed public URL is still one: it must not open the door.
		"auth off, bad public url": {map[string]string{"BACKEND_AUTH_DISABLED": "true",
			"BACKEND_PUBLIC_URL": "logs.example.com"}, "refused with BACKEND_PUBLIC_URL"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(tc.env)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Error("the fault quotes the token")
			}
		})
	}
}

func TestLoad_notifyURLs(t *testing.T) {
	const mail, topic = "smtp://user:s3cret@mail.example.com:587/?from=logs@example.com&to=a@example.com,b@example.com", "ntfy://ntfy.example.com/s3cret"
	for name, tc := range map[string]struct {
		urls, on, off, fault string
	}{
		"none":         {urls: " \t"},
		"two":          {urls: mail + "  " + topic, on: "channel 1 (smtp), channel 2 (ntfy)"},
		"one off":      {urls: "!" + mail + "\n" + topic, on: "channel 1 (ntfy)", off: "smtp"},
		"all off":      {urls: "!" + mail + " !s3cret", off: "smtp, no scheme"},
		"a lone !":     {urls: "! " + mail, fault: `a lone "!"`},
		"not a URL":    {urls: topic + " s3cret", fault: "channel 2 (no scheme): "},
		"unsupported":  {urls: "carrier://s3cret@pigeon", fault: "channel 1 (carrier): unsupported service"},
		"bad for smtp": {urls: "smtp://user:s3cret@mail.example.com:587/?to=s3cret", fault: "channel 1 (smtp): invalid URL"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, auth := range []string{"", "true"} {
				cfg, err := load(map[string]string{"BACKEND_NOTIFY_URLS": tc.urls, "BACKEND_AUTH_DISABLED": auth})
				if tc.fault != "" {
					if err == nil || !strings.Contains(err.Error(), "BACKEND_NOTIFY_URLS: "+tc.fault) || strings.Contains(err.Error(), "s3cret") {
						t.Errorf("err = %v, want one containing %q and no secret", err, tc.fault)
					}
					continue
				}
				if on := strings.Join(cfg.Channels.Labels(), ", "); err != nil || on != tc.on || (cfg.Channels == nil) != (tc.on == "") {
					t.Errorf("channels %q, %v, want %q", on, err, tc.on)
				}
				if off := strings.Join(cfg.ChannelsOff, ", "); off != tc.off {
					t.Errorf("off %q, want %q", off, tc.off)
				}
			}
		})
	}
}

// The list is shown in the browser: it holds nothing of a URL but its scheme.
func TestLoad_channelList(t *testing.T) {
	cfg, err := load(map[string]string{"BACKEND_NOTIFY_URLS": "ntfy://ntfy.example.com/s3cret !ntfy://ntfy.example.com/b " +
		"!s3cret smtp://user:s3cret@mail.example.com:587/?from=a@example.com&to=b@example.com"})
	want := []Channel{{"ntfy", "ntfy", true}, {"ntfy", "ntfy 2", false}, {"no scheme", "no scheme", false}, {"smtp", "smtp", true}}
	if err != nil || !reflect.DeepEqual(cfg.ChannelList, want) {
		t.Errorf("list = %+v (%v), want %+v", cfg.ChannelList, err, want)
	}
}

func TestLoad_authDisabledIgnoresCredentials(t *testing.T) {
	cfg, err := load(map[string]string{"BACKEND_AUTH_DISABLED": "true", "BACKEND_OIDC_ISSUER": "https://i"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.AuthDisabled || cfg.AdminToken != "" || cfg.OIDC.Enabled() {
		t.Errorf("Load = %+v, want sign-in off and no credential", cfg)
	}
}
