package music

import (
	"context"
	"errors"
)

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// PriorityAudioSource mirrors PriorityAudioSource.
type PriorityAudioSource struct {
	Primary  AudioSource
	Fallback AudioSource
}

// NewPriorityAudioSource creates a priority source chain.
func NewPriorityAudioSource(primary, fallback AudioSource) *PriorityAudioSource {
	return &PriorityAudioSource{Primary: primary, Fallback: fallback}
}

func (p *PriorityAudioSource) Name() string { return "Automatic source chain" }

func (p *PriorityAudioSource) Available(ctx context.Context) (bool, error) {
	if ok, _ := p.Primary.Available(ctx); ok {
		return true, nil
	}
	if p.Fallback != nil {
		return p.Fallback.Available(ctx)
	}
	return false, nil
}

func (p *PriorityAudioSource) Owns(id string) bool {
	return p.Primary.Owns(id) || (p.Fallback != nil && p.Fallback.Owns(id))
}

func (p *PriorityAudioSource) Search(ctx context.Context, query string, limit int) ([]AudioCandidate, error) {
	var primaryErr error
	candidates, err := p.Primary.Search(ctx, query, limit)
	if err == nil && len(candidates) > 0 {
		return candidates, nil
	}
	if err != nil {
		primaryErr = err
	}
	if p.Fallback == nil {
		if primaryErr != nil {
			return nil, primaryErr
		}
		return []AudioCandidate{}, nil
	}
	fallbackResult, fallbackErr := p.Fallback.Search(ctx, query, limit)
	if fallbackErr != nil {
		if primaryErr != nil {
			return nil, errors.New(p.Primary.Name() + " search: " + errorText(primaryErr) + "; " + p.Fallback.Name() + " search: " + errorText(fallbackErr))
		}
		return nil, fallbackErr
	}
	return fallbackResult, nil
}

func (p *PriorityAudioSource) sourceOwns(id string) AudioSource {
	if p.Primary.Owns(id) {
		return p.Primary
	}
	if p.Fallback != nil && p.Fallback.Owns(id) {
		return p.Fallback
	}
	if p.Fallback != nil {
		return p.Fallback
	}
	return p.Primary
}

func (p *PriorityAudioSource) Download(ctx context.Context, id, directory, format string) (AudioFile, error) {
	return p.sourceOwns(id).Download(ctx, id, directory, format)
}

func (p *PriorityAudioSource) Inspect(ctx context.Context, rawURL string) (AudioInspection, error) {
	source := p.sourceOwns(rawURL)
	return source.Inspect(ctx, rawURL)
}
