package indexers

import "testing"

func TestToParsedRelease(t *testing.T) {
	seeders := 42
	leechers := 7
	result := Result{
		Title:       "Severance.S02E03.1080p.WEB-DL.DDP5.1.H.264-NTb",
		Size:        1234,
		PublishDate: 99,
		DownloadURL: "https://example.test/a.torrent",
		MagnetURL:   "magnet:?xt=urn:btih:x",
		InfoHash:    "abcd",
		Categories:  []int{5070, 5000},
		IndexerID:   "idx",
		IndexerName: "Indexer",
		Flags:       []string{"freeleech"},
		Seeders:     &seeders,
		Leechers:    &leechers,
		Freeleech:   true,
		Attributes:  map[string]string{"custom": "value"},
	}
	parsed := ToParsedRelease(result, nil)
	if parsed.CleanTitle != "Severance" || parsed.MediaType != "anime" || parsed.SizeBytes != 1234 ||
		parsed.PublishDate == nil || *parsed.PublishDate != 99 ||
		parsed.DownloadURL == nil || *parsed.DownloadURL != result.DownloadURL ||
		parsed.MagnetURL == nil || *parsed.MagnetURL != result.MagnetURL ||
		parsed.InfoHash == nil || *parsed.InfoHash != "abcd" ||
		parsed.IndexerID == nil || *parsed.IndexerID != "idx" ||
		parsed.IndexerName == nil || *parsed.IndexerName != "Indexer" ||
		len(parsed.IndexerFlags) != 1 || len(parsed.Categories) != 2 || !parsed.Freeleech {
		t.Fatalf("parsed = %+v", parsed)
	}
	if parsed.Attributes["seeders"] != "42" || parsed.Attributes["peers"] != "7" || parsed.Attributes["custom"] != "value" {
		t.Fatalf("attributes = %+v", parsed.Attributes)
	}
}
