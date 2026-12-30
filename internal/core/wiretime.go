package core

import "time"

// JSTWireTimeFromMs converts Unix milliseconds to a JST wall-clock time tagged as UTC.
func JSTWireTimeFromMs(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	jst := time.UnixMilli(ms).In(JST)
	return time.Date(
		jst.Year(), jst.Month(), jst.Day(),
		jst.Hour(), jst.Minute(), jst.Second(), jst.Nanosecond(),
		time.UTC,
	)
}

// JSTWireTimePtr converts an optional Unix-millisecond timestamp to a JST wire time.
func JSTWireTimePtr(ms *int64) time.Time {
	if ms == nil {
		return time.Time{}
	}
	return JSTWireTimeFromMs(*ms)
}

// MasterJSTInstant interprets a MasterMemory JST wall-clock value as its real UTC instant.
func MasterJSTInstant(value time.Time) time.Time {
	if value.IsZero() {
		return time.Time{}
	}
	return time.Date(
		value.Year(), value.Month(), value.Day(),
		value.Hour(), value.Minute(), value.Second(), value.Nanosecond(),
		JST,
	).UTC()
}

// SameJSTDay reports whether two Unix-millisecond timestamps fall on the same JST calendar day.
func SameJSTDay(firstMs, secondMs int64) bool {
	first := time.UnixMilli(firstMs).In(JST)
	second := time.UnixMilli(secondMs).In(JST)
	return first.Year() == second.Year() &&
		first.Month() == second.Month() &&
		first.Day() == second.Day()
}

// ActivePeriodKeyJST returns the JST calendar-date key for a Unix-millisecond timestamp.
func ActivePeriodKeyJST(nowMs int64) string {
	return time.UnixMilli(nowMs).In(JST).Format("2006-01-02")
}
