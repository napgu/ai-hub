package store

import (
	"errors"
	"testing"
	"time"
)

func TestInformationScheduleTime(t *testing.T) {
	// The first run is strictly after the update. Beijing's 04:00 is the
	// preceding UTC day at 20:00, including across leap days.
	at := time.Date(2028, 2, 29, 20, 0, 0, 0, time.UTC)
	for _, test := range []struct{ now, want time.Time }{
		{at.Add(-time.Nanosecond), at},
		{at, at.AddDate(0, 0, 1)},
		{at.Add(5 * time.Hour), at.AddDate(0, 0, 1)},
	} {
		got, err := nextInformationRun(test.now, "04:00")
		if err != nil || !got.Equal(test.want) || got.Location() != time.UTC {
			t.Fatalf("next run after %s = %v, %v, want %s", test.now, got, err, test.want)
		}
	}
	for _, invalid := range []string{"", "4:00", "24:00", "23:60", "00:00:00", " 04:00"} {
		if _, err := nextInformationRun(at, invalid); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid clock %q accepted: %v", invalid, err)
		}
	}
}

func TestInformationScheduleValidation(t *testing.T) {
	valid := func() InformationSettings {
		return InformationSettings{Revision: 1, RunTime: "23:59", Policies: []InformationPolicy{
			{InformationRuntime, 1, true}, {InformationConsumption, 60, true},
			{InformationSummaries, 180, false}, {InformationFinance, 36500, true},
		}}
	}
	if err := ValidateInformationSettings(valid()); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*InformationSettings){
		func(s *InformationSettings) { s.Revision = 0 },
		func(s *InformationSettings) { s.RunTime = "4:00" },
		func(s *InformationSettings) { s.Policies = s.Policies[:3] },
		func(s *InformationSettings) { s.Policies[0].Category = InformationAll },
		func(s *InformationSettings) { s.Policies[0].Category = InformationFinance },
		func(s *InformationSettings) { s.Policies[0].RetentionDays = 0 },
		func(s *InformationSettings) { s.Policies[2].RetentionDays = 36501 },
	} {
		settings := valid()
		mutate(&settings)
		if err := ValidateInformationSettings(settings); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid settings %+v accepted: %v", settings, err)
		}
	}
}
