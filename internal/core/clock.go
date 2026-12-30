package core

import "time"

// JST is the Japan Standard Time (UTC+9) location used for daily/event boundaries.
var JST = time.FixedZone("JST", 9*60*60)

// Clock abstracts wall-clock time for deterministic testing and differential checks.
type Clock interface {
	NowUTC() time.Time
	NowJST() time.Time
}

// SystemClock implements Clock using time.Now().
type SystemClock struct{}

func (SystemClock) NowUTC() time.Time { return time.Now().UTC() }
func (SystemClock) NowJST() time.Time { return time.Now().In(JST) }

// GameDayStartJST returns the JST 05:00 boundary for the game day containing t.
func GameDayStartJST(t time.Time) time.Time {
	jst := t.In(JST)
	dayStart := time.Date(jst.Year(), jst.Month(), jst.Day(), 5, 0, 0, 0, JST)
	if jst.Before(dayStart) {
		dayStart = dayStart.AddDate(0, 0, -1)
	}
	return dayStart
}
