package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/faaaaq/whydah/internal/httpclient"
)

const tvMazeBase = "https://api.tvmaze.com"

// SeriesAirTime is a TVMaze air time and timezone.
type SeriesAirTime struct {
	Time     string  `json:"time"`
	Timezone string  `json:"timezone"`
	ShowName *string `json:"showName,omitempty"`
}

var airTimePattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// IsValidTimeZone mirrors isValidTimeZone.
func IsValidTimeZone(timeZone string) bool {
	if timeZone == "" {
		return false
	}
	_, err := time.LoadLocation(timeZone)
	return err == nil
}

// ParseTvMazeAirTime mirrors parseTvMazeAirTime.
func ParseTvMazeAirTime(payload any) *SeriesAirTime {
	if payload == nil {
		return nil
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	var show struct {
		Name     string `json:"name"`
		Schedule *struct {
			Time *string `json:"time"`
		} `json:"schedule"`
		Network *struct {
			Country *struct {
				Timezone *string `json:"timezone"`
			} `json:"country"`
		} `json:"network"`
		WebChannel *struct {
			Country *struct {
				Timezone *string `json:"timezone"`
			} `json:"country"`
		} `json:"webChannel"`
	}
	if err := json.Unmarshal(encoded, &show); err != nil {
		return nil
	}
	if show.Schedule == nil || show.Schedule.Time == nil {
		return nil
	}
	timeValue := strings.TrimSpace(*show.Schedule.Time)
	if timeValue == "" || !airTimePattern.MatchString(timeValue) {
		return nil
	}
	var timezone *string
	if show.Network != nil && show.Network.Country != nil && show.Network.Country.Timezone != nil {
		timezone = show.Network.Country.Timezone
	} else if show.WebChannel != nil && show.WebChannel.Country != nil && show.WebChannel.Country.Timezone != nil {
		timezone = show.WebChannel.Country.Timezone
	}
	if timezone == nil || *timezone == "" || !IsValidTimeZone(*timezone) {
		return nil
	}
	result := &SeriesAirTime{Time: timeValue, Timezone: *timezone}
	if show.Name != "" {
		name := show.Name
		result.ShowName = &name
	}
	return result
}

// FetchSeriesAirTime looks up a show's broadcast time on TVMaze.
func FetchSeriesAirTime(ctx context.Context, ids ExternalIds) (*SeriesAirTime, error) {
	urls := []string{}
	if ids.Tvdb != 0 {
		urls = append(urls, tvMazeBase+"/lookup/shows?thetvdb="+url.QueryEscape(strconv.Itoa(ids.Tvdb)))
	}
	if ids.Imdb != "" {
		urls = append(urls, tvMazeBase+"/lookup/shows?imdb="+url.QueryEscape(ids.Imdb))
	}
	for _, rawURL := range urls {
		response, err := httpclient.Request(ctx, rawURL, httpclient.Options{
			Timeout: 15 * time.Second, Retries: intPtr(1),
			Headers: map[string]string{"accept": "application/json"},
		})
		if err != nil {
			var httpErr *httpclient.Error
			if errors.As(err, &httpErr) && httpErr.StatusCode == 404 {
				continue
			}
			return nil, err
		}
		if airTime := ParseTvMazeAirTime(response.Data); airTime != nil {
			return airTime, nil
		}
	}
	return nil, nil
}
