package traymenu

import "time"

// ticker emits roughly twice a second, often enough for a readable progress label.
func ticker() <-chan time.Time {
	return time.NewTicker(500 * time.Millisecond).C
}
