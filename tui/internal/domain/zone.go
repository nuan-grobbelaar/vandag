package domain

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LocalZone is the machine's time zone as an IANA name: $TZ, else the zone
// /etc/localtime points into, else "UTC".
func LocalZone() string { return ZoneName(os.Getenv("TZ"), "/etc/localtime") }

// ValidZone says whether name is an IANA zone name a space may use:
// LoadLocation accepts "" and "Local" (the machine's zone, which is not a name
// that means the same thing anywhere else), so they are refused here.
func ValidZone(name string) bool {
	if name == "" || name == "Local" || strings.HasPrefix(name, "/") {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// ZoneName is LocalZone with its inputs given: tz is $TZ and localtime the
// path of /etc/localtime.
func ZoneName(tz, localtime string) string {
	if tz = strings.TrimPrefix(tz, ":"); ValidZone(tz) {
		return tz
	}
	if target, err := filepath.EvalSymlinks(localtime); err == nil {
		if i := strings.LastIndex(target, "zoneinfo/"); i >= 0 && ValidZone(target[i+len("zoneinfo/"):]) {
			return target[i+len("zoneinfo/"):]
		}
	}
	return "UTC"
}

// WithZone returns h with a usable time zone: its own when that is a valid
// IANA name, otherwise fallback (the machine's zone), and whether the
// fallback was used. A space whose record has no time zone set is the
// common case: the web app then uses the device's zone, and the TUI and MCP
// server must do the same, or every time they show and write is off by the
// machine's UTC offset.
func WithZone(h Household, fallback string) (Household, bool) {
	if ValidZone(h.Timezone) {
		return h, false
	}
	h.Timezone = fallback
	return h, true
}
