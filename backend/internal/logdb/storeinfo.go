package logdb

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// maxMetrics limits the /metrics page read; v1.56.0 writes 28 KiB.
const maxMetrics = 8 << 20

// StoreInfo is what the log store says about itself.
type StoreInfo struct {
	Version string // e.g. "v1.56.0"; "" when the store names none
	// Bytes is its data, compressed, the index included. Measured on v1.56.0: 5,144,874 where the files had 5,145,732;
	// what was inserted in the last seconds counts too, though still in memory.
	Bytes     int64
	Lines     int64         // lines stored, the same number as `* | stats count()` gives, without its scan
	Retention time.Duration // 0 when unknown
	// MaxBytes is the disk usage above which the store drops its oldest days, 0 = no limit. In bytes whichever flag set
	// it, -retention.maxDiskSpaceUsageBytes or -retention.maxDiskUsagePercent.
	MaxBytes int64
}

// StoreInfo reads the store's /metrics page. A metric that is not there leaves its field zero.
func (c *Client) StoreInfo(ctx context.Context) (StoreInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/metrics", nil)
	if err != nil {
		return StoreInfo{}, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return StoreInfo{}, fmt.Errorf("log store: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return StoreInfo{}, fmt.Errorf("log store: metrics answered status %d", resp.StatusCode)
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, maxMetrics+1))
	if err != nil {
		return StoreInfo{}, fmt.Errorf("log store: read metrics: %w", err)
	}
	if len(page) > maxMetrics {
		return StoreInfo{}, fmt.Errorf("log store: metrics longer than %d bytes", maxMetrics)
	}
	return parseMetrics(string(page))
}

// parseMetrics reads a page in Prometheus' text format. Measured on v1.56.0:
//   - vl_storage_rows is split by where the lines are: in memory, small and big parts.
//   - vl_max_disk_space_usage_bytes is missing without a limit.
//   - The retention stands only in the flag's metric, as typed ("30d"; "7d" when not set).
func parseMetrics(page string) (StoreInfo, error) {
	var info StoreInfo
	for line := range strings.Lines(page) {
		line = strings.TrimSpace(line)
		name := line
		if i := strings.IndexAny(line, "{ "); i >= 0 {
			name = line[:i]
		}
		var sum *int64
		switch name {
		case "vm_app_version":
			info.Version = label(line, "short_version")
			continue
		case "flag":
			if label(line, "name") == "retentionPeriod" {
				info.Retention = parseRetention(label(line, "value"))
			}
			continue
		case "vl_data_size_bytes":
			sum = &info.Bytes
		case "vl_storage_rows":
			sum = &info.Lines
		case "vl_max_disk_space_usage_bytes":
			sum = &info.MaxBytes
		default:
			continue
		}
		// A float: the format allows 1e+09 for a whole number.
		v, err := strconv.ParseFloat(line[strings.LastIndexByte(line, ' ')+1:], 64)
		if err != nil || !(v >= 0 && v < math.MaxInt64) { // NaN is neither
			return StoreInfo{}, fmt.Errorf("log store: read metrics: %s has no usable value", name)
		}
		*sum += int64(v)
	}
	return info, nil
}

var labelRE = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"`)

// label is the value of a metric line's label, its escapes left as they are; "" without the label.
func label(line, name string) string {
	for _, m := range labelRE.FindAllStringSubmatch(line, -1) {
		if m[1] == name {
			return m[2]
		}
	}
	return ""
}

var (
	retentionRE     = regexp.MustCompile(`^(?:[0-9.]+[shdwMy])+$`)
	retentionPartRE = regexp.MustCompile(`([0-9.]+)([shdwMy])`)
)

// retentionUnits are the suffixes of -retentionPeriod. A month has 31 days, a year 365 (measured on v1.56.0 by which
// lines it refuses).
var retentionUnits = map[string]time.Duration{
	"s": time.Second, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour,
	"M": 31 * 24 * time.Hour, "y": 365 * 24 * time.Hour,
}

// parseRetention reads a -retentionPeriod: "30d", "1.5y", "1w3d", without a suffix months. 0 for anything else.
func parseRetention(s string) time.Duration {
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		s += "M"
	}
	if !retentionRE.MatchString(s) {
		return 0
	}
	var sum float64
	for _, part := range retentionPartRE.FindAllStringSubmatch(s, -1) {
		n, err := strconv.ParseFloat(part[1], 64)
		if err != nil {
			return 0
		}
		sum += n * float64(retentionUnits[part[2]])
	}
	if sum >= math.MaxInt64 { // 292 years
		return math.MaxInt64
	}
	return time.Duration(sum)
}
