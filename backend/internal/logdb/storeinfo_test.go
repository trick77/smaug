package logdb

import (
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// metricsPage is from VictoriaLogs v1.56.0 with -retentionPeriod=30d and -retention.maxDiskSpaceUsageBytes=1GiB, after
// 50 and then 300,000 lines, the latter not yet on disk. Cut to what is read and some neighbours.
const metricsPage = `vl_rows_ingested_total{type="jsonline"} 300050
vl_max_disk_space_usage_bytes{path="/data"} 1073741824
vl_free_disk_space_bytes{path="/data"} 16248197120
vl_total_disk_space_bytes{path="/data"} 16666243072
vl_storage_rows{type="storage/inmemory"} 300000
vl_storage_rows{type="storage/small"} 50
vl_storage_rows{type="storage/big"} 0
vl_storage_parts{type="storage/small"} 1
vl_pending_rows{type="storage"} 0
vl_data_size_bytes{type="indexdb"} 16575
vl_data_size_bytes{type="storage"} 5241826
vl_compressed_data_size_bytes{type="storage/inmemory"} 5241399
vl_compressed_data_size_bytes{type="storage/small"} 427
vl_storage_log_min_timestamp_seconds 9.223372036e+09
vm_app_version{version="victoria-logs-20261211-030038-tags-v1.56.0-0-g99ed97d1bf", short_version="v1.56.0"} 1
vm_app_start_timestamp 1798369818
flag{name="futureRetention", value="2d", is_set="false"} 1
flag{name="retention.maxDiskSpaceUsageBytes", value="1GiB", is_set="true"} 1
flag{name="retention.maxDiskUsagePercent", value="0", is_set="false"} 1
flag{name="retentionPeriod", value="30d", is_set="true"} 1
`

// metricsServer answers GET /metrics with status and page.
func metricsServer(t *testing.T, status int, page string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.String() != "/metrics" {
			t.Errorf("request = %s %s, want GET /metrics", r.Method, r.URL)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, page)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL)
}

func TestStoreInfo(t *testing.T) {
	for name, tc := range map[string]struct {
		page string
		want StoreInfo
	}{
		"real": {metricsPage, StoreInfo{Version: "v1.56.0", Bytes: 5258401, Lines: 300050,
			Retention: 30 * 24 * time.Hour, MaxBytes: 1 << 30}},
		"empty":    {"", StoreInfo{}},
		"others":   {"# HELP x y\n\nvl_storage_rows_total 7\nup 1\n", StoreInfo{}},
		"no limit": {`vl_data_size_bytes{type="storage"} 1.5e+09`, StoreInfo{Bytes: 1500000000}},
		"odd label": {`vl_max_disk_space_usage_bytes{path="/a \"} 5"} 6` + "\n" + `vm_app_version{version="x"} 1`,
			StoreInfo{MaxBytes: 6}},
	} {
		if got, err := metricsServer(t, http.StatusOK, tc.page).StoreInfo(t.Context()); err != nil || got != tc.want {
			t.Errorf("%s: StoreInfo = %+v, %v, want %+v", name, got, err, tc.want)
		}
	}
}

func TestStoreInfo_fails(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		page   string
	}{
		"status":    {http.StatusServiceUnavailable, metricsPage},
		"redirect":  {http.StatusFound, metricsPage},
		"no number": {http.StatusOK, `vl_storage_rows{type="storage/big"} x`},
		"no value":  {http.StatusOK, "vl_storage_rows"},
		"NaN":       {http.StatusOK, "vl_storage_rows NaN"},
		"negative":  {http.StatusOK, "vl_storage_rows -1"},
		"too long":  {http.StatusOK, strings.Repeat("\n", maxMetrics+1)},
	} {
		if got, err := metricsServer(t, tc.status, tc.page).StoreInfo(t.Context()); err == nil || got != (StoreInfo{}) {
			t.Errorf("%s: StoreInfo = %+v, %v, want an error", name, got, err)
		}
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	if _, err := New(srv.URL).StoreInfo(t.Context()); err == nil {
		t.Error("unreachable: no error")
	}
}

func TestParseRetention(t *testing.T) {
	const day = 24 * time.Hour
	for s, want := range map[string]time.Duration{
		"30d": 30 * day, "7d": 7 * day, "4w": 28 * day, "36h": 36 * time.Hour, "1M": 31 * day, "1y": 365 * day,
		"1.5y": 365 * day * 3 / 2, "1w3d": 10 * day, "1d12h": 36 * time.Hour, "6": 186 * day, "1000y": math.MaxInt64,
		"": 0, "x": 0, "30": 930 * day, "30m": 0, "1..5d": 0, "30d ": 0, "NaN": 0, "-1d": 0,
	} {
		if got := parseRetention(s); got != want {
			t.Errorf("parseRetention(%q) = %v, want %v", s, got, want)
		}
	}
}
