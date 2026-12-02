package server

import (
	"fmt"
	"time"
	_ "time/tzdata" // Make IANA time zones available in minimal container images.
)

func trackerDateTimeLocation(zone string) (*time.Location, error) {
	if zone == "" {
		return nil, nil
	}
	loc, err := time.LoadLocation(zone)
	if err != nil || zone == "Local" {
		return nil, fmt.Errorf("use an IANA time zone such as Europe/Moscow")
	}
	return loc, nil
}

func trackerCalendarDate(value, zone string) (string, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		// Tracker also uses offsets without a colon, for example +0000.
		parsed, err = time.Parse("2006-01-02T15:04:05-0700", value)
		if err != nil {
			return "", err
		}
	}
	loc, err := trackerDateTimeLocation(zone)
	if err != nil {
		return "", err
	}
	if loc != nil {
		parsed = parsed.In(loc)
	}
	return parsed.Format(time.DateOnly), nil
}
