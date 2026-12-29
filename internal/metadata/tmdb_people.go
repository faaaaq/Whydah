package metadata

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type tmdbCreditsCast struct {
	ID          int     `json:"id"`
	Name        string  `json:"name"`
	Character   string  `json:"character"`
	Order       *int    `json:"order"`
	ProfilePath *string `json:"profile_path"`
}

type tmdbCreditsCrew struct {
	ID          int     `json:"id"`
	Name        string  `json:"name"`
	Job         string  `json:"job"`
	Department  string  `json:"department"`
	ProfilePath *string `json:"profile_path"`
}

type tmdbAggregateCast struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Roles []struct {
		Character string `json:"character"`
	} `json:"roles"`
	Order       *int    `json:"order"`
	ProfilePath *string `json:"profile_path"`
}

type tmdbAggregateCrew struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Jobs []struct {
		Job string `json:"job"`
	} `json:"jobs"`
	Department  string  `json:"department"`
	ProfilePath *string `json:"profile_path"`
}

type tmdbPersonSearch struct {
	ID                 int     `json:"id"`
	Name               string  `json:"name"`
	ProfilePath        *string `json:"profile_path"`
	KnownForDepartment string  `json:"known_for_department"`
	KnownFor           []struct {
		Title *string `json:"title"`
		Name  *string `json:"name"`
	} `json:"known_for"`
	Popularity *float64 `json:"popularity"`
	Adult      bool     `json:"adult"`
}

func (p *TMDBProvider) profileURL(path *string) string {
	if path == nil {
		return ""
	}
	return p.imageBase() + "/w185" + *path
}

func castFromCredits(data struct {
	Cast []tmdbCreditsCast `json:"cast"`
	Crew []tmdbCreditsCrew `json:"crew"`
}, profile func(*string) string) *TitleCredits {
	cast := make([]CastMember, 0, len(data.Cast))
	for index, member := range data.Cast {
		order := index
		if member.Order != nil {
			order = *member.Order
		}
		id := member.ID
		cast = append(cast, CastMember{
			TmdbPersonID: &id,
			Name:         member.Name,
			Character:    member.Character,
			Order:        order,
			ProfileURL:   profile(member.ProfilePath),
		})
	}
	crew := make([]CrewMember, 0, len(data.Crew))
	for _, member := range data.Crew {
		id := member.ID
		crew = append(crew, CrewMember{
			TmdbPersonID: &id,
			Name:         member.Name,
			Job:          member.Job,
			Department:   member.Department,
			ProfileURL:   profile(member.ProfilePath),
		})
	}
	return &TitleCredits{Cast: cast, Crew: crew}
}

func (p *TMDBProvider) GetCredits(ctx context.Context, ids ExternalIds, kind Kind) (*TitleCredits, error) {
	tmdbID, err := p.resolveTmdbID(ctx, ids, kind)
	if err != nil {
		return nil, err
	}
	if tmdbID == 0 {
		return nil, nil
	}
	if kind == KindMovie {
		var data struct {
			Cast []tmdbCreditsCast `json:"cast"`
			Crew []tmdbCreditsCrew `json:"crew"`
		}
		if err := p.get(ctx, "/movie/"+strconv.Itoa(tmdbID)+"/credits", nil, &data); err != nil {
			return nil, err
		}
		return castFromCredits(data, p.profileURL), nil
	}
	var aggregate struct {
		Cast []tmdbAggregateCast `json:"cast"`
		Crew []tmdbAggregateCrew `json:"crew"`
	}
	if err := p.get(ctx, "/tv/"+strconv.Itoa(tmdbID)+"/aggregate_credits", nil, &aggregate); err != nil {
		return nil, err
	}
	if len(aggregate.Cast) == 0 && len(aggregate.Crew) == 0 {
		var fallback struct {
			Cast []tmdbCreditsCast `json:"cast"`
			Crew []tmdbCreditsCrew `json:"crew"`
		}
		if err := p.get(ctx, "/tv/"+strconv.Itoa(tmdbID)+"/credits", nil, &fallback); err != nil {
			return nil, err
		}
		return castFromCredits(fallback, p.profileURL), nil
	}
	cast := make([]CastMember, 0, len(aggregate.Cast))
	for index, member := range aggregate.Cast {
		order := index
		if member.Order != nil {
			order = *member.Order
		}
		characters := make([]string, 0, len(member.Roles))
		for _, role := range member.Roles {
			if role.Character != "" {
				characters = append(characters, role.Character)
			}
		}
		id := member.ID
		cast = append(cast, CastMember{
			TmdbPersonID: &id,
			Name:         member.Name,
			Character:    strings.Join(characters, " / "),
			Order:        order,
			ProfileURL:   p.profileURL(member.ProfilePath),
		})
	}
	crew := make([]CrewMember, 0, len(aggregate.Crew))
	for _, member := range aggregate.Crew {
		jobs := make([]string, 0, len(member.Jobs))
		for _, job := range member.Jobs {
			if job.Job != "" {
				jobs = append(jobs, job.Job)
			}
		}
		id := member.ID
		crew = append(crew, CrewMember{
			TmdbPersonID: &id,
			Name:         member.Name,
			Job:          strings.Join(jobs, " / "),
			Department:   member.Department,
			ProfileURL:   p.profileURL(member.ProfilePath),
		})
	}
	return &TitleCredits{Cast: cast, Crew: crew}, nil
}

func (p *TMDBProvider) toPersonSearch(person tmdbPersonSearch) PersonSearchResult {
	knownFor := make([]string, 0, len(person.KnownFor))
	seen := map[string]bool{}
	for _, credit := range person.KnownFor {
		var title string
		if credit.Title != nil {
			title = *credit.Title
		} else if credit.Name != nil {
			title = *credit.Name
		}
		if title == "" || seen[title] {
			continue
		}
		seen[title] = true
		knownFor = append(knownFor, title)
	}
	return PersonSearchResult{
		Provider:           p.ID(),
		TmdbID:             person.ID,
		Name:               person.Name,
		ProfileURL:         p.profileURL(person.ProfilePath),
		KnownForDepartment: person.KnownForDepartment,
		KnownFor:           knownFor,
		Popularity:         person.Popularity,
	}
}

func (p *TMDBProvider) SearchPeople(ctx context.Context, query string, page int) ([]PersonSearchResult, error) {
	if page <= 0 {
		page = 1
	}
	var data struct {
		Results []tmdbPersonSearch `json:"results"`
	}
	params := url.Values{}
	params.Set("query", query)
	params.Set("page", strconv.Itoa(page))
	params.Set("include_adult", "false")
	if err := p.get(ctx, "/search/person", params, &data); err != nil {
		return nil, err
	}
	out := make([]PersonSearchResult, 0, len(data.Results))
	for _, person := range data.Results {
		out = append(out, p.toPersonSearch(person))
	}
	return out, nil
}

func (p *TMDBProvider) PopularPeople(ctx context.Context, page int) ([]PersonSearchResult, error) {
	if page <= 0 {
		page = 1
	}
	var data struct {
		Results []tmdbPersonSearch `json:"results"`
	}
	params := url.Values{}
	params.Set("page", strconv.Itoa(page))
	if err := p.get(ctx, "/person/popular", params, &data); err != nil {
		return nil, err
	}
	out := make([]PersonSearchResult, 0, len(data.Results))
	for _, person := range data.Results {
		if person.Adult {
			continue
		}
		out = append(out, p.toPersonSearch(person))
	}
	return out, nil
}

func (p *TMDBProvider) GetPerson(ctx context.Context, tmdbID int) (*PersonDetails, error) {
	var person struct {
		ID                 int      `json:"id"`
		Name               string   `json:"name"`
		Biography          string   `json:"biography"`
		Birthday           *string  `json:"birthday"`
		Deathday           *string  `json:"deathday"`
		PlaceOfBirth       *string  `json:"place_of_birth"`
		KnownForDepartment string   `json:"known_for_department"`
		ProfilePath        *string  `json:"profile_path"`
		Popularity         *float64 `json:"popularity"`
		CombinedCredits    *struct {
			Cast []struct {
				ID           int     `json:"id"`
				MediaType    string  `json:"media_type"`
				Title        *string `json:"title"`
				Name         *string `json:"name"`
				ReleaseDate  *string `json:"release_date"`
				FirstAirDate *string `json:"first_air_date"`
				Character    string  `json:"character"`
				VoteCount    *int    `json:"vote_count"`
				PosterPath   *string `json:"poster_path"`
				GenreIDs     []int   `json:"genre_ids"`
			} `json:"cast"`
		} `json:"combined_credits"`
	}
	params := url.Values{}
	params.Set("append_to_response", "combined_credits")
	if err := p.get(ctx, "/person/"+strconv.Itoa(tmdbID), params, &person); err != nil {
		return nil, err
	}
	if person.ID == 0 && person.Name == "" {
		return nil, nil
	}
	today := time.Now().UTC().Format("2006-01-02")
	byKey := map[string]*PersonCredit{}
	order := []string{}
	if person.CombinedCredits != nil {
		for _, credit := range person.CombinedCredits.Cast {
			if credit.MediaType != "movie" && credit.MediaType != "tv" {
				continue
			}
			if credit.MediaType == "tv" {
				skip := false
				for _, genre := range credit.GenreIDs {
					if genre == 10767 || genre == 10763 {
						skip = true
						break
					}
				}
				if skip {
					continue
				}
			}
			mediaType := "series"
			if credit.MediaType == "movie" {
				mediaType = "movie"
			}
			var title string
			if credit.Title != nil {
				title = *credit.Title
			} else if credit.Name != nil {
				title = *credit.Name
			}
			if title == "" {
				continue
			}
			key := mediaType + ":" + strconv.Itoa(credit.ID)
			if existing, ok := byKey[key]; ok {
				if credit.Character != "" {
					already := false
					for _, part := range strings.Split(existing.Character, " / ") {
						if part == credit.Character {
							already = true
							break
						}
					}
					if !already {
						if existing.Character == "" {
							existing.Character = credit.Character
						} else {
							existing.Character = existing.Character + " / " + credit.Character
						}
					}
				}
				maxVotes := intValuePtr(existing.VoteCount)
				if other := intValuePtr(credit.VoteCount); other > maxVotes {
					maxVotes = other
				}
				existing.VoteCount = &maxVotes
				continue
			}
			var date string
			if credit.ReleaseDate != nil {
				date = *credit.ReleaseDate
			} else if credit.FirstAirDate != nil {
				date = *credit.FirstAirDate
			}
			view := &PersonCredit{
				TmdbID:      credit.ID,
				MediaType:   mediaType,
				Title:       title,
				Year:        yearOf(date),
				Character:   credit.Character,
				VoteCount:   credit.VoteCount,
				ReleaseDate: date,
			}
			if credit.PosterPath != nil {
				view.Poster = p.imageBase() + "/w342" + *credit.PosterPath
			}
			byKey[key] = view
			order = append(order, key)
		}
	}
	all := make([]PersonCredit, 0, len(order))
	for _, key := range order {
		all = append(all, *byKey[key])
	}
	movies := make([]PersonCredit, 0, len(all))
	shows := make([]PersonCredit, 0, len(all))
	for _, credit := range all {
		if credit.MediaType == "movie" {
			movies = append(movies, credit)
		} else {
			shows = append(shows, credit)
		}
	}
	sortCredits(movies, today)
	sortCredits(shows, today)
	details := &PersonDetails{
		Provider:           p.ID(),
		TmdbID:             person.ID,
		Name:               person.Name,
		Biography:          person.Biography,
		KnownForDepartment: person.KnownForDepartment,
		ProfileURL:         p.profileURL(person.ProfilePath),
		Popularity:         person.Popularity,
		Movies:             movies,
		Shows:              shows,
	}
	if person.Birthday != nil {
		details.Birthday = *person.Birthday
	}
	if person.Deathday != nil {
		details.Deathday = *person.Deathday
	}
	if person.PlaceOfBirth != nil {
		details.PlaceOfBirth = *person.PlaceOfBirth
	}
	return details, nil
}

func intValuePtr(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func sortCredits(items []PersonCredit, today string) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		aReleased := a.ReleaseDate != "" && a.ReleaseDate <= today
		bReleased := b.ReleaseDate != "" && b.ReleaseDate <= today
		if aReleased != bReleased {
			return aReleased
		}
		av, bv := intValuePtr(a.VoteCount), intValuePtr(b.VoteCount)
		if av != bv {
			return av > bv
		}
		return a.ReleaseDate > b.ReleaseDate
	})
}

func (p *TMDBProvider) toSearch(raw json.RawMessage, kind Kind) (SearchResult, error) {
	var r struct {
		ID            int      `json:"id"`
		Title         *string  `json:"title"`
		Name          *string  `json:"name"`
		OriginalTitle *string  `json:"original_title"`
		OriginalName  *string  `json:"original_name"`
		ReleaseDate   *string  `json:"release_date"`
		FirstAirDate  *string  `json:"first_air_date"`
		Overview      string   `json:"overview"`
		PosterPath    *string  `json:"poster_path"`
		Popularity    *float64 `json:"popularity"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return SearchResult{}, err
	}
	isMovie := r.Title != nil
	var title string
	if isMovie {
		title = *r.Title
	} else if r.Name != nil {
		title = *r.Name
	}
	var date string
	if isMovie && r.ReleaseDate != nil {
		date = *r.ReleaseDate
	} else if !isMovie && r.FirstAirDate != nil {
		date = *r.FirstAirDate
	}
	var originalTitle string
	if isMovie && r.OriginalTitle != nil {
		originalTitle = *r.OriginalTitle
	} else if !isMovie && r.OriginalName != nil {
		originalTitle = *r.OriginalName
	}
	result := SearchResult{
		Provider:      p.ID(),
		IDs:           ExternalIds{Tmdb: r.ID},
		Title:         title,
		OriginalTitle: originalTitle,
		Year:          yearOf(date),
		Overview:      r.Overview,
		Kind:          kind,
		Popularity:    r.Popularity,
	}
	if r.PosterPath != nil {
		result.Poster = p.imageBase() + "/w342" + *r.PosterPath
	}
	return result, nil
}
