package metadata

import "testing"

func TestParseTvMazeAirTime(t *testing.T) {
	payload := map[string]any{
		"name":     "Example Show",
		"schedule": map[string]any{"time": "21:30"},
		"network":  map[string]any{"country": map[string]any{"timezone": "America/New_York"}},
	}
	airTime := ParseTvMazeAirTime(payload)
	if airTime == nil || airTime.Time != "21:30" || airTime.Timezone != "America/New_York" || airTime.ShowName == nil || *airTime.ShowName != "Example Show" {
		t.Fatalf("airTime = %+v", airTime)
	}
	if ParseTvMazeAirTime(map[string]any{"schedule": map[string]any{"time": "25:00"}}) != nil {
		t.Fatal("invalid time accepted")
	}
	if ParseTvMazeAirTime(map[string]any{"schedule": map[string]any{"time": "21:30"}, "network": map[string]any{"country": map[string]any{"timezone": "Not/AZone"}}}) != nil {
		t.Fatal("invalid timezone accepted")
	}
	if !IsValidTimeZone("UTC") || IsValidTimeZone("Not/AZone") {
		t.Fatal("timezone validation")
	}
}
