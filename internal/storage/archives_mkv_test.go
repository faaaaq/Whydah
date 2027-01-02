package storage

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFakeSevenZipProcess(t *testing.T) {
	if os.Getenv("WHYDAH_TEST_FAKE_7Z") != "1" {
		return
	}
	args := os.Args
	mode := ""
	archive := ""
	for i, arg := range args {
		if arg == "l" || arg == "x" {
			mode = arg
			if i+1 < len(args) {
				archive = args[len(args)-1]
			}
			break
		}
	}
	switch mode {
	case "l":
		fmt.Println("Path = " + archive)
		if os.Getenv("FAKE_LIST") == "unsafe" {
			fmt.Println("Path = ../escape.mkv")
		} else {
			fmt.Println("Path = video.mkv")
		}
	case "x":
		out := "."
		for _, arg := range args {
			if strings.HasPrefix(arg, "-o") {
				out = arg[2:]
				break
			}
		}
		_ = os.MkdirAll(out, 0o755)
		_ = os.WriteFile(filepath.Join(out, "video.mkv"), []byte("video"), 0o644)
	}
	os.Exit(0)
}

func TestUnpackArchives(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "release.rar")
	if err := os.WriteFile(archive, []byte("not a real archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	command := []string{os.Args[0], "-test.run=TestFakeSevenZipProcess"}
	t.Setenv("WHYDAH_TEST_FAKE_7Z", "1")
	t.Setenv("FAKE_LIST", "safe")
	result := UnpackArchives(dir, nil, UnpackOptions{Command: command})
	if len(result.Extracted) != 1 || result.Extracted[0] != archive || len(result.Failed) != 0 || len(result.Skipped) != 0 {
		t.Fatalf("result = %+v", result)
	}
	data, err := os.ReadFile(filepath.Join(dir, "video.mkv"))
	if err != nil || string(data) != "video" {
		t.Fatalf("extracted file = %q err=%v", string(data), err)
	}
	unsafeDir := t.TempDir()
	unsafeArchive := filepath.Join(unsafeDir, "release.zip")
	if err := os.WriteFile(unsafeArchive, []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LIST", "unsafe")
	result = UnpackArchives(unsafeDir, nil, UnpackOptions{Command: command})
	if len(result.Extracted) != 0 || len(result.Skipped) != 1 || !strings.Contains(result.Skipped[0].Reason, "path traversal") {
		t.Fatalf("unsafe = %+v", result)
	}
}

func TestArchiveVolumeDetection(t *testing.T) {
	if !isFirstVolume("release.rar") || !isFirstVolume("release.part1.rar") {
		t.Fatal("expected first volumes")
	}
	if isFirstVolume("release.r00") || isFirstVolume("release.part2.rar") || isFirstVolume("movie.7z.002") || isFirstVolume("release.txt") || isFirstVolume("movie.7z.001") {
		t.Fatal("unexpected first volume")
	}
}

func TestMkvParsingAndArgs(t *testing.T) {
	identification := `{"container":{"type":"Matroska","properties":{"title":"Some.Release.2024.1080p.WEB-DL-GROUP"}},"tracks":[{"id":0,"type":"video","properties":{"number":1}},{"id":1,"type":"audio","properties":{"number":2,"track_name":"English DTS-HD MA 5.1"}},{"id":2,"type":"subtitle","properties":{"number":3,"track_name":"English SDH"}}],"global_tags":[{"num_entries":1}]}`
	info := ParseMkvIdentification(identification)
	if info == nil || info.SegmentTitle == nil || *info.SegmentTitle != "Some.Release.2024.1080p.WEB-DL-GROUP" || len(info.TrackNames) != 2 {
		t.Fatalf("info = %+v", info)
	}
	if info.TrackNames[0].Position != 2 || info.TrackNames[0].Name != "English DTS-HD MA 5.1" {
		t.Fatalf("track = %+v", info.TrackNames[0])
	}
	if ParseMkvIdentification("not json") != nil || ParseMkvIdentification(`{"tracks":[]}`) != nil {
		t.Fatal("expected nil for invalid identification")
	}
	empty := ParseMkvIdentification(`{"container":{"properties":{"title":"   "}},"tracks":[{"id":0,"type":"audio","properties":{"track_name":"  "}}]}`)
	if empty == nil || empty.SegmentTitle != nil || len(empty.TrackNames) != 0 || len(BuildMkvPurgeArgs(*empty, MkvCleanOptions{})) != 0 {
		t.Fatalf("empty = %+v", empty)
	}
	tagsXML := `<Tags><Tag><Targets><TargetTypeValue>50</TargetTypeValue></Targets><Simple><Name>TITLE</Name><String>Tagged Global Title</String></Simple><Simple><Name>ENCODER</Name><String>Test Encoder</String></Simple></Tag><Tag><Targets><TrackUID>42</TrackUID></Targets><Simple><Name>TITLE</Name><String>Track &amp; Tag Title</String></Simple></Tag></Tags>`
	titles := ParseMkvTagsXml(tagsXML)
	if len(titles) != 2 || titles[0] != "Tagged Global Title" || titles[1] != "Track & Tag Title" {
		t.Fatalf("titles = %v", titles)
	}
	probe := `{"format":{"format_name":"matroska,webm","tags":{"title":"Legacy Release Title"}},"streams":[{"index":0,"codec_type":"video","tags":{}},{"index":1,"codec_type":"audio","tags":{"title":"English DTS-HDMA core 5.1"}},{"index":2,"codec_type":"subtitle","tags":{"title":"English SDH"}}]}`
	ffInfo := ParseFfprobeIdentification(probe)
	if ffInfo == nil || ffInfo.SegmentTitle == nil || *ffInfo.SegmentTitle != "Legacy Release Title" || len(ffInfo.TrackNames) != 2 || ffInfo.TrackNames[0].Position != 2 {
		t.Fatalf("ffprobe = %+v", ffInfo)
	}
	if ParseFfprobeIdentification(`{"format":{"format_name":"mov,mp4,m4a"}}`) != nil {
		t.Fatal("non-matroska accepted")
	}
	info.TagTitles = []string{"Tagged Global Title"}
	args := BuildMkvPurgeArgs(*info, MkvCleanOptions{})
	want := []string{"--edit", "info", "--delete", "title", "--tags", "all:"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("args = %v", args)
	}
	args = BuildMkvPurgeArgs(*info, MkvCleanOptions{TrackNames: true})
	want = []string{"--edit", "info", "--delete", "title", "--tags", "all:", "--edit", "track:@2", "--delete", "name", "--edit", "track:@3", "--delete", "name"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("track args = %v", args)
	}
	if !IsMkvPath("/movies/Film.MKV") || IsMkvPath("/movies/Film.mp4") || IsMkvPath("/movies/Film.mkv.part") {
		t.Fatal("mkv path detection")
	}
}

var _ = exec.Command
