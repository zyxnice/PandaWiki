package utils

import "time"

// Now is the clock behind the hourly statistics windows. Tests replace it
// with a fixed time to exercise hour boundaries deterministically.
var Now = time.Now

func GetTimeHourOffset(hours int64) time.Time {
	return Now().Truncate(time.Hour).Add(time.Duration(hours) * time.Hour)
}
